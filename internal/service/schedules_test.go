package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func historyResult(resultURL string, at time.Time) *model.ScrapeResult {
	return &model.ScrapeResult{
		URL: resultURL,
		Fields: map[string]model.FieldResult{
			"category": {Name: "category", Value: "辣椒", Type: "string"},
		},
		Timestamp: at,
	}
}

// TestAPIHistoryFiltersAndPaginates 验证历史接口保留每次成功抓取记录，
// 支持 URL、[from, until) 时间范围和 offset/limit，并沿用结果序列化格式。
func TestAPIHistoryFiltersAndPaginates(t *testing.T) {
	api, st := newTestAPI(t)
	h := api.Routes()
	ctx := context.Background()
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	firstURL := "https://example.com/history/a"
	secondURL := "https://example.com/history/b"
	records := []*model.ScrapeResult{
		historyResult(firstURL, base),
		historyResult(secondURL, base.Add(time.Hour)),
		historyResult(firstURL, base.Add(2*time.Hour)),
		historyResult("https://example.com/history/c", base.Add(3*time.Hour)),
	}
	for _, result := range records {
		if err := st.SaveResult(ctx, result); err != nil {
			t.Fatalf("SaveResult(%s, %s): %v", result.URL, result.Timestamp, err)
		}
	}

	decodeHistory := func(path string) (int, []model.ScrapeResult) {
		t.Helper()
		rr := doReq(t, h, http.MethodGet, path, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200; body=%s", path, rr.Code, rr.Body.String())
		}
		assertJSONContentType(t, rr)
		var body struct {
			Count   int                  `json:"count"`
			Results []model.ScrapeResult `json:"results"`
		}
		if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
			t.Fatalf("decode GET %s: %v", path, err)
		}
		if body.Count != len(body.Results) {
			t.Errorf("GET %s count=%d len(results)=%d, want equal", path, body.Count, len(body.Results))
		}
		return body.Count, body.Results
	}

	count, all := decodeHistory("/api/history")
	if count != len(records) {
		t.Fatalf("history count = %d, want %d", count, len(records))
	}
	for i, want := range []*model.ScrapeResult{records[3], records[2], records[1], records[0]} {
		if all[i].URL != want.URL || !all[i].Timestamp.Equal(want.Timestamp) {
			t.Errorf("history[%d] = (%s, %s), want (%s, %s)", i, all[i].URL, all[i].Timestamp, want.URL, want.Timestamp)
		}
		if len(all[i].Fields) == 0 {
			t.Errorf("history[%d] fields are empty", i)
		}
	}

	query := url.Values{
		"url":    {firstURL},
		"offset": {"0"},
		"limit":  {"10"},
	}
	count, byURL := decodeHistory("/api/history?" + query.Encode())
	if count != 2 || len(byURL) != 2 {
		t.Fatalf("history for one URL returned count=%d len=%d, want 2", count, len(byURL))
	}
	for _, result := range byURL {
		if result.URL != firstURL {
			t.Errorf("filtered history contained URL %q, want %q", result.URL, firstURL)
		}
	}

	query = url.Values{
		"from":  {base.Add(time.Hour).Format(time.RFC3339)},
		"until": {base.Add(3 * time.Hour).Format(time.RFC3339)},
	}
	count, windowed := decodeHistory("/api/history?" + query.Encode())
	if count != 2 || len(windowed) != 2 {
		t.Fatalf("windowed history returned count=%d len=%d, want 2", count, len(windowed))
	}
	if !windowed[0].Timestamp.Equal(base.Add(2*time.Hour)) || !windowed[1].Timestamp.Equal(base.Add(time.Hour)) {
		t.Errorf("windowed timestamps = [%s, %s], want inclusive from and exclusive until",
			windowed[0].Timestamp, windowed[1].Timestamp)
	}

	count, page := decodeHistory("/api/history?offset=1&limit=2")
	if count != 2 || len(page) != 2 {
		t.Fatalf("paged history returned count=%d len=%d, want 2", count, len(page))
	}
	if !page[0].Timestamp.Equal(base.Add(2*time.Hour)) || !page[1].Timestamp.Equal(base.Add(time.Hour)) {
		t.Errorf("paged timestamps = [%s, %s], want [%s, %s]",
			page[0].Timestamp, page[1].Timestamp, base.Add(2*time.Hour), base.Add(time.Hour))
	}
}

// TestAPIHistoryDefaultsAndValidation 验证默认分页、单边时间条件与非法参数。
func TestAPIHistoryDefaultsAndValidation(t *testing.T) {
	api, st := newTestAPI(t)
	h := api.Routes()
	base := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	for i := 0; i < 21; i++ {
		result := historyResult(fmt.Sprintf("https://example.com/history/default/%02d", i), base.Add(time.Duration(i)*time.Minute))
		if err := st.SaveResult(context.Background(), result); err != nil {
			t.Fatalf("SaveResult(%d): %v", i, err)
		}
	}

	rr := doReq(t, h, http.MethodGet, "/api/history", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/history status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	var page struct {
		Count   int                  `json:"count"`
		Results []model.ScrapeResult `json:"results"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&page); err != nil {
		t.Fatalf("decode history page: %v", err)
	}
	if page.Count != 20 || len(page.Results) != 20 {
		t.Fatalf("default history page count=%d len=%d, want 20", page.Count, len(page.Results))
	}

	fromOnly := "/api/history?from=" + url.QueryEscape(base.Add(20*time.Minute).Format(time.RFC3339))
	rr = doReq(t, h, http.MethodGet, fromOnly, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET history with from only status = %d, want 200", rr.Code)
	}

	untilOnly := "/api/history?until=" + url.QueryEscape(base.Add(time.Minute).Format(time.RFC3339))
	rr = doReq(t, h, http.MethodGet, untilOnly, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET history with until only status = %d, want 200", rr.Code)
	}

	invalid := []string{
		"/api/history?from=not-a-time",
		"/api/history?until=not-a-time",
		"/api/history?from=" + url.QueryEscape(base.Add(2*time.Hour).Format(time.RFC3339)) +
			"&until=" + url.QueryEscape(base.Format(time.RFC3339)),
		"/api/history?from=" + url.QueryEscape(base.Format(time.RFC3339)) +
			"&until=" + url.QueryEscape(base.Format(time.RFC3339)),
		"/api/history?offset=-1",
		"/api/history?offset=nope",
		"/api/history?from=9999-01-01T00:00:00Z",
		"/api/history?limit=0",
		"/api/history?limit=-1",
		"/api/history?limit=nope",
	}
	for _, path := range invalid {
		rr := doReq(t, h, http.MethodGet, path, "")
		if rr.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400; body=%s", path, rr.Code, rr.Body.String())
		}
		assertJSONContentType(t, rr)
	}
}

// TestAPIScheduleLifecycle 验证创建、列表、暂停/恢复与删除的完整生命周期，
// 并确认客户端传入的服务端状态不会被采用。
func TestAPIScheduleLifecycle(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()
	before := time.Now().Add(-time.Second)

	body := `{
		"id": 999,
		"paused": true,
		"next_run": "2001-01-01T00:00:00Z",
		"last_run": "2001-01-01T00:00:00Z",
		"site": "cnhnb",
		"category": "辣椒",
		"province": "广西",
		"fields": ["avg_price", "price_list"],
		"every": "2h"
	}`
	rr := doReq(t, h, http.MethodPost, "/api/schedules", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST /api/schedules status = %d, want 201; body=%s", rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)

	var created model.Schedule
	if err := json.NewDecoder(rr.Body).Decode(&created); err != nil {
		t.Fatalf("decode created schedule: %v", err)
	}
	if created.ID <= 0 || created.ID == 999 {
		t.Errorf("created id = %d, want generated positive id", created.ID)
	}
	if created.Site != "cnhnb" || created.Category != "辣椒" || created.Province != "广西" {
		t.Errorf("created crawl request = %+v", created.CrawlRequest)
	}
	if len(created.Fields) != 2 || created.Fields[0] != "avg_price" || created.Fields[1] != "price_list" {
		t.Errorf("created fields = %v, want [avg_price price_list]", created.Fields)
	}
	if created.Every != "2h" || created.DailyAt != "" {
		t.Errorf("created cadence every=%q daily_at=%q, want 2h and empty", created.Every, created.DailyAt)
	}
	if created.Paused {
		t.Error("created schedule adopted client-supplied paused state")
	}
	if created.LastRun != nil {
		t.Errorf("created last_run = %v, want nil", created.LastRun)
	}
	if !created.NextRun.After(before) {
		t.Errorf("created next_run = %s, want a future time after %s", created.NextRun, before)
	}

	rr = doReq(t, h, http.MethodGet, "/api/schedules", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/schedules status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)
	var listed struct {
		Count     int              `json:"count"`
		Schedules []model.Schedule `json:"schedules"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&listed); err != nil {
		t.Fatalf("decode schedule list: %v", err)
	}
	if listed.Count != 1 || len(listed.Schedules) != 1 || listed.Schedules[0].ID != created.ID {
		t.Fatalf("schedule list = %+v, want only id %d", listed, created.ID)
	}

	path := fmt.Sprintf("/api/schedules/%d", created.ID)
	rr = doReq(t, h, http.MethodPatch, path, `{"paused":true,"next_run":"2001-01-01T00:00:00Z"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH %s status = %d, want 200; body=%s", path, rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)
	var updated model.Schedule
	if err := json.NewDecoder(rr.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated schedule: %v", err)
	}
	if !updated.Paused || !updated.NextRun.After(before) {
		t.Errorf("updated schedule paused=%v next_run=%s, want paused with server-derived future next_run",
			updated.Paused, updated.NextRun)
	}

	rr = doReq(t, h, http.MethodPatch, path, `{"paused":false}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH unpause status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	if err := json.NewDecoder(rr.Body).Decode(&updated); err != nil {
		t.Fatalf("decode unpaused schedule: %v", err)
	}
	if updated.Paused {
		t.Error("updated schedule remained paused")
	}

	rr = doReq(t, h, http.MethodDelete, path, "")
	if rr.Code != http.StatusNoContent {
		t.Fatalf("DELETE %s status = %d, want 204; body=%s", path, rr.Code, rr.Body.String())
	}
	if rr.Body.Len() != 0 {
		t.Errorf("DELETE response body = %q, want empty", rr.Body.String())
	}

	rr = doReq(t, h, http.MethodGet, "/api/schedules", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/schedules after delete status = %d, want 200", rr.Code)
	}
	if err := json.NewDecoder(rr.Body).Decode(&listed); err != nil {
		t.Fatalf("decode schedule list after delete: %v", err)
	}
	if listed.Count != 0 || len(listed.Schedules) != 0 {
		t.Errorf("schedule list after delete = %+v, want empty", listed)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodDelete, path, ""},
		{http.MethodPatch, path, `{"paused":true}`},
		{http.MethodPatch, "/api/schedules/not-a-number", `{"paused":true}`},
		{http.MethodDelete, "/api/schedules/not-a-number", ""},
		{http.MethodPatch, "/api/schedules/999999", `{"paused":true}`},
		{http.MethodDelete, "/api/schedules/999999", ""},
	} {
		rr := doReq(t, h, tc.method, tc.path, tc.body)
		want := http.StatusNotFound
		if tc.path == "/api/schedules/not-a-number" {
			want = http.StatusBadRequest
		}
		if rr.Code != want {
			t.Errorf("%s %s status = %d, want %d; body=%s", tc.method, tc.path, rr.Code, want, rr.Body.String())
		}
		if rr.Code != http.StatusNoContent {
			assertJSONContentType(t, rr)
		}
	}
}

// TestAPIScheduleCreateDailyAndValidation 验证 daily_at 创建形式及无效请求不会落库。
func TestAPIScheduleCreateDailyAndValidation(t *testing.T) {
	api, st := newTestAPI(t)
	h := api.Routes()
	before := time.Now().Add(-time.Second)

	rr := doReq(t, h, http.MethodPost, "/api/schedules", `{
		"site": "roujiaosuo",
		"category": "猪产品",
		"province": "天津",
		"daily_at": "08:00"
	}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST daily schedule status = %d, want 201; body=%s", rr.Code, rr.Body.String())
	}
	var created model.Schedule
	if err := json.NewDecoder(rr.Body).Decode(&created); err != nil {
		t.Fatalf("decode daily schedule: %v", err)
	}
	if created.Every != "" || created.DailyAt != "08:00" || !created.NextRun.After(before) {
		t.Errorf("daily schedule every=%q daily_at=%q next_run=%s", created.Every, created.DailyAt, created.NextRun)
	}
	if created.NextRun.Minute() != 0 || created.NextRun.Second() != 0 || created.NextRun.Nanosecond() != 0 {
		t.Errorf("daily next_run = %s, want zero minute/second/nanosecond", created.NextRun)
	}

	invalid := []string{
		`{"site":`,
		`{"site":"missing-site","every":"2h"}`,
		`{"site":"cnhnb","province":"广西","every":"bogus"}`,
		`{"site":"cnhnb","province":"广西","daily_at":"25:00"}`,
		`{"site":"cnhnb","province":"广西","every":"2h","daily_at":"08:00"}`,
		`{"site":"cnhnb","province":"广西"}`,
	}
	for _, body := range invalid {
		rr := doReq(t, h, http.MethodPost, "/api/schedules", body)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("POST invalid schedule %s status = %d, want 400; body=%s", body, rr.Code, rr.Body.String())
		}
		assertJSONContentType(t, rr)
	}

	rr = doReq(t, h, http.MethodPatch, fmt.Sprintf("/api/schedules/%d", created.ID), `{}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("PATCH without paused status = %d, want 400; body=%s", rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)

	schedules, err := st.ListSchedules(context.Background())
	if err != nil {
		t.Fatalf("ListSchedules: %v", err)
	}
	if len(schedules) != 1 || schedules[0].ID != created.ID {
		t.Errorf("stored schedules = %+v, want only id %d", schedules, created.ID)
	}
}
