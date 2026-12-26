package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/config"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/middleware"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/orchestrator"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"

	// 触发站点 Extractor 自注册，供 /api/crawl 的 Expand 与 /api/sites 使用
	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/cnhnb"
	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/roujiaosuo"
)

// newTestAPI 组装一个 API（真实 Scheduler：真实 orchestrator + 真实 limiter），但不调用 Run。
func newTestAPI(t *testing.T) (*API, store.Store) {
	t.Helper()
	st := newTestStore(t)
	orch := orchestrator.New(fetcher.NewHTTPFetcher(nil), nil, nil)
	limiter := middleware.NewRateLimiter(0, task.SiteKey)
	cfg := config.SchedulerConfig{
		PollInterval:   15 * time.Millisecond,
		MaxConcurrency: 4,
		ResultTTL:      time.Hour,
		SiteInterval:   0,
	}
	sched := NewScheduler(st, orch, limiter, cfg)
	return NewAPI(st, sched), st
}

// doReq 用 httptest 直接驱动 API 路由，返回 Recorder 供断言。
func doReq(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// assertJSONContentType 校验响应头 Content-Type 含 application/json。
func assertJSONContentType(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
}

// decodeError 解析错误响应体里的 error 字段。
func decodeError(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatalf("decode error body: %v; body=%s", err, rr.Body.String())
	}
	return body.Error
}

// --- HTTP API 用例 ---

// TestAPISubmitTask 验证提交单个任务 202 + Content-Type + 任务确实入队。
func TestAPISubmitTask(t *testing.T) {
	api, st := newTestAPI(t)
	h := api.Routes()

	rr := doReq(t, h, http.MethodPost, "/api/tasks", `{"url":"https://example.com/x","fields":["title"]}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("POST /api/tasks status = %d, want 202; body=%s", rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)

	var submit struct {
		TaskID int64 `json:"task_id"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&submit); err != nil {
		t.Fatalf("decode submit: %v", err)
	}
	if submit.TaskID == 0 {
		t.Fatal("expected non-zero task_id")
	}

	// 回查 store 确认任务确实入队
	tk, err := st.GetTask(context.Background(), submit.TaskID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if tk == nil {
		t.Fatal("expected enqueued task in store")
	}
	if tk.URL != "https://example.com/x" {
		t.Errorf("task url = %q, want %q", tk.URL, "https://example.com/x")
	}
	if tk.Status != model.TaskPending {
		t.Errorf("task status = %q, want pending", tk.Status)
	}
}

// TestAPISubmitTaskMissingURL 验证缺 url 返回 400 且 error 字段为 url is required。
func TestAPISubmitTaskMissingURL(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()

	rr := doReq(t, h, http.MethodPost, "/api/tasks", `{"fields":["title"]}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)
	if msg := decodeError(t, rr); !strings.Contains(msg, "url is required") {
		t.Errorf("error = %q, want to contain %q", msg, "url is required")
	}
}

// TestAPISubmitTaskInvalidJSON 验证 POST /api/tasks 传非法 JSON → 400。
func TestAPISubmitTaskInvalidJSON(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()

	rr := doReq(t, h, http.MethodPost, "/api/tasks", `{"url":`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rr.Code, rr.Body.String())
	}
	if msg := decodeError(t, rr); !strings.Contains(msg, "invalid json") {
		t.Errorf("error = %q, want to contain %q", msg, "invalid json")
	}
}

// TestAPIListTasksDefaultPending 验证 GET /api/tasks 不带 status 参数默认返回 pending。
func TestAPIListTasksDefaultPending(t *testing.T) {
	api, st := newTestAPI(t)
	h := api.Routes()
	ctx := context.Background()

	// 提交一个 pending 任务
	rr := doReq(t, h, http.MethodPost, "/api/tasks", `{"url":"https://example.com/pending"}`)
	var submit struct {
		TaskID int64 `json:"task_id"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&submit); err != nil {
		t.Fatalf("decode submit: %v", err)
	}

	// 造一条 done 任务，不应出现在默认（pending）列表
	doneID, err := st.EnqueueTask(ctx, &model.Task{URL: "https://example.com/done"})
	if err != nil {
		t.Fatalf("EnqueueTask done: %v", err)
	}
	if err := st.UpdateTaskStatus(ctx, doneID, model.TaskDone, 0, ""); err != nil {
		t.Fatalf("UpdateTaskStatus done: %v", err)
	}

	// 不带 status → 默认 pending
	rr2 := doReq(t, h, http.MethodGet, "/api/tasks", "")
	if rr2.Code != http.StatusOK {
		t.Fatalf("GET /api/tasks status = %d, want 200", rr2.Code)
	}
	assertJSONContentType(t, rr2)
	var list struct {
		Count int          `json:"count"`
		Tasks []model.Task `json:"tasks"`
	}
	if err := json.NewDecoder(rr2.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if list.Count != 1 {
		t.Errorf("default list count = %d, want 1 (only pending)", list.Count)
	}
	if len(list.Tasks) != 1 || list.Tasks[0].ID != submit.TaskID || list.Tasks[0].Status != model.TaskPending {
		t.Errorf("default list should contain only pending task %d, got %+v", submit.TaskID, list.Tasks)
	}

	// 显式 status=done → 返回 done 任务
	rr3 := doReq(t, h, http.MethodGet, "/api/tasks?status=done", "")
	if rr3.Code != http.StatusOK {
		t.Fatalf("GET /api/tasks?status=done status = %d, want 200", rr3.Code)
	}
	var doneList struct {
		Count int          `json:"count"`
		Tasks []model.Task `json:"tasks"`
	}
	if err := json.NewDecoder(rr3.Body).Decode(&doneList); err != nil {
		t.Fatalf("decode done list: %v", err)
	}
	if doneList.Count != 1 || len(doneList.Tasks) != 1 || doneList.Tasks[0].ID != doneID {
		t.Errorf("done list should contain only task %d, got %+v", doneID, doneList.Tasks)
	}
}

// TestAPICrawl 验证语义化抓取请求展开成任务并返回 202，count == len(task_ids) 且任务入队。
func TestAPICrawl(t *testing.T) {
	api, st := newTestAPI(t)
	h := api.Routes()

	rr := doReq(t, h, http.MethodPost, "/api/crawl", `{"site":"cnhnb","province":"广西"}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)

	var resp struct {
		Count   int     `json:"count"`
		TaskIDs []int64 `json:"task_ids"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Count < 1 {
		t.Fatalf("count = %d, want >= 1", resp.Count)
	}
	if resp.Count != len(resp.TaskIDs) {
		t.Errorf("count = %d, len(task_ids) = %d, want equal", resp.Count, len(resp.TaskIDs))
	}

	// 回查 store：任务确实入队
	pending, err := st.ListTasks(context.Background(), model.TaskPending, 10000)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(pending) != resp.Count {
		t.Errorf("pending tasks in store = %d, want %d", len(pending), resp.Count)
	}
}

// TestAPICrawlNoURLsMatched 验证未知站点返回 400 且 error 为 no urls matched。
func TestAPICrawlNoURLsMatched(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()

	rr := doReq(t, h, http.MethodPost, "/api/crawl", `{"site":"nope"}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rr.Code, rr.Body.String())
	}
	if msg := decodeError(t, rr); !strings.Contains(msg, "no urls matched") {
		t.Errorf("error = %q, want to contain %q", msg, "no urls matched")
	}
}

// TestAPICrawlInvalidJSON 验证 POST /api/crawl 传非法 JSON → 400。
func TestAPICrawlInvalidJSON(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()

	rr := doReq(t, h, http.MethodPost, "/api/crawl", `{"site":`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rr.Code, rr.Body.String())
	}
	if msg := decodeError(t, rr); !strings.Contains(msg, "invalid json") {
		t.Errorf("error = %q, want to contain %q", msg, "invalid json")
	}
}

// TestAPIGetTask 验证按 ID 查询任务：命中 200、不存在 404。
func TestAPIGetTask(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()

	rr := doReq(t, h, http.MethodPost, "/api/tasks", `{"url":"https://example.com/y"}`)
	var submit struct {
		TaskID int64 `json:"task_id"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&submit); err != nil {
		t.Fatalf("decode submit: %v", err)
	}

	rr2 := doReq(t, h, http.MethodGet, fmt.Sprintf("/api/tasks/%d", submit.TaskID), "")
	if rr2.Code != http.StatusOK {
		t.Fatalf("GET /api/tasks/%d status = %d, want 200", submit.TaskID, rr2.Code)
	}
	assertJSONContentType(t, rr2)
	var tk model.Task
	if err := json.NewDecoder(rr2.Body).Decode(&tk); err != nil {
		t.Fatalf("decode task: %v", err)
	}
	if tk.ID != submit.TaskID {
		t.Errorf("task id = %d, want %d", tk.ID, submit.TaskID)
	}

	rr3 := doReq(t, h, http.MethodGet, "/api/tasks/999999", "")
	if rr3.Code != http.StatusNotFound {
		t.Fatalf("GET /api/tasks/999999 status = %d, want 404", rr3.Code)
	}
}

// TestAPIGetTaskInvalidID 验证非数字 id 返回 400。
func TestAPIGetTaskInvalidID(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()

	rr := doReq(t, h, http.MethodGet, "/api/tasks/abc", "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rr.Code, rr.Body.String())
	}
	if msg := decodeError(t, rr); !strings.Contains(msg, "invalid task id") {
		t.Errorf("error = %q, want to contain %q", msg, "invalid task id")
	}
}

// TestAPIResults 验证结果查询：单条 URL 精确匹配且 fields 非空、无参分页含已存 URL、未知 URL 404。
func TestAPIResults(t *testing.T) {
	api, st := newTestAPI(t)
	h := api.Routes()
	ctx := context.Background()

	urls := []string{
		"https://example.com/res/a",
		"https://example.com/res/b",
		"https://example.com/res/c",
	}
	for _, u := range urls {
		if err := st.SaveResult(ctx, &model.ScrapeResult{
			URL: u,
			Fields: map[string]model.FieldResult{
				"category": {Name: "category", Value: "辣椒", Type: "string"},
			},
		}); err != nil {
			t.Fatalf("SaveResult(%s): %v", u, err)
		}
	}

	// 单条：返回记录的 url == 请求 URL，且 fields 非空
	rr := doReq(t, h, http.MethodGet, "/api/results?url="+url.QueryEscape(urls[0]), "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/results?url status = %d, want 200", rr.Code)
	}
	assertJSONContentType(t, rr)
	var one map[string]any
	if err := json.NewDecoder(rr.Body).Decode(&one); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if one["URL"] != urls[0] {
		t.Errorf("result url = %v, want %q", one["URL"], urls[0])
	}
	if fields, ok := one["Fields"].(map[string]any); !ok || len(fields) == 0 {
		t.Errorf("expected non-empty fields, got %v", one["Fields"])
	}

	// 无参分页：count >= 2 且列表包含已存 URL
	rr2 := doReq(t, h, http.MethodGet, "/api/results", "")
	if rr2.Code != http.StatusOK {
		t.Fatalf("GET /api/results status = %d, want 200", rr2.Code)
	}
	var page struct {
		Count   int              `json:"count"`
		Results []map[string]any `json:"results"`
	}
	if err := json.NewDecoder(rr2.Body).Decode(&page); err != nil {
		t.Fatalf("decode page: %v", err)
	}
	if page.Count < 2 {
		t.Errorf("page count = %d, want >= 2", page.Count)
	}
	got := make(map[string]bool, len(page.Results))
	for _, r := range page.Results {
		if u, ok := r["URL"].(string); ok {
			got[u] = true
		}
	}
	for _, u := range urls {
		if !got[u] {
			t.Errorf("result list missing URL %q", u)
		}
	}

	// 未知 URL → 404
	rr3 := doReq(t, h, http.MethodGet, "/api/results?url="+url.QueryEscape("https://unknown.invalid/x"), "")
	if rr3.Code != http.StatusNotFound {
		t.Fatalf("GET /api/results?url=unknown status = %d, want 404", rr3.Code)
	}
}

// TestAPIResultsPageBeyondTwenty 验证真实结果接口能翻到默认 20 条之后的最后一页。
func TestAPIResultsPageBeyondTwenty(t *testing.T) {
	api, st := newTestAPI(t)
	h := api.Routes()
	ctx := context.Background()

	const total = 25
	for i := 0; i < total; i++ {
		if err := st.SaveResult(ctx, &model.ScrapeResult{
			URL:    fmt.Sprintf("https://example.com/results/page/%02d", i),
			Fields: map[string]model.FieldResult{},
		}); err != nil {
			t.Fatalf("SaveResult(%d): %v", i, err)
		}
	}

	decodePage := func(path string) (int, []model.ScrapeResult) {
		t.Helper()
		rr := doReq(t, h, http.MethodGet, path, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200; body=%s", path, rr.Code, rr.Body.String())
		}
		var page struct {
			Count   int                  `json:"count"`
			Results []model.ScrapeResult `json:"results"`
		}
		if err := json.NewDecoder(rr.Body).Decode(&page); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return page.Count, page.Results
	}

	firstCount, first := decodePage("/api/results")
	if firstCount != 20 || len(first) != 20 {
		t.Fatalf("default page returned count=%d len=%d, want 20", firstCount, len(first))
	}

	lastCount, last := decodePage("/api/results?offset=20&limit=5")
	if lastCount != 5 || len(last) != 5 {
		t.Fatalf("last page returned count=%d len=%d, want 5", lastCount, len(last))
	}

	seen := make(map[string]bool, total)
	for _, result := range append(first, last...) {
		if seen[result.URL] {
			t.Errorf("result %q appeared on both pages", result.URL)
		}
		seen[result.URL] = true
	}
	if len(seen) != total {
		t.Errorf("pages contained %d distinct results, want %d", len(seen), total)
	}
}

// TestAPIStatus 验证状态端点返回 200 且含 active_tasks 字段。
func TestAPIStatus(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()

	rr := doReq(t, h, http.MethodGet, "/api/status", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/status status = %d, want 200", rr.Code)
	}
	assertJSONContentType(t, rr)
	var body map[string]any
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := body["active_tasks"]; !ok {
		t.Fatalf("expected active_tasks field, got %v", body)
	}
}

// TestAPISites 验证站点列表端点返回所有注册站点的品种体系。
func TestAPISites(t *testing.T) {
	api, _ := newTestAPI(t)
	rr := doReq(t, api.Routes(), http.MethodGet, "/api/sites", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)

	var body struct {
		Count int `json:"count"`
		Sites []struct {
			Site       string   `json:"site"`
			Categories []string `json:"categories"`
		} `json:"sites"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Count != len(body.Sites) {
		t.Errorf("count = %d, len(sites) = %d", body.Count, len(body.Sites))
	}
	if body.Count < 2 {
		t.Fatalf("expected at least 2 sites, got %d", body.Count)
	}

	found := map[string][]string{}
	for _, s := range body.Sites {
		found[s.Site] = s.Categories
	}
	if cats := found["cnhnb"]; len(cats) == 0 {
		t.Error("cnhnb 应暴露非空品种列表")
	}
	if cats := found["roujiaosuo"]; len(cats) == 0 {
		t.Error("roujiaosuo 应暴露非空品种列表")
	}
}
