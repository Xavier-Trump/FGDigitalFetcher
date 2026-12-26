package service

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

//go:embed dashboard.html
var dashboardHTML []byte

// API 是爬虫服务对外暴露的 HTTP 接口（原「API 层」的自建实现）。
type API struct {
	store store.Store
	sched *Scheduler
}

// NewAPI 创建一个 API 实例。
func NewAPI(st store.Store, sched *Scheduler) *API {
	return &API{store: st, sched: sched}
}

// Routes 返回挂载所有端点的路由。
func (a *API) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/crawl", a.handleCrawl)
	mux.HandleFunc("POST /api/tasks", a.handleSubmitTask)
	mux.HandleFunc("POST /api/tasks/{id}/retry", a.handleRetryTask)
	mux.HandleFunc("GET /api/tasks", a.handleListTasks)
	mux.HandleFunc("GET /api/tasks/{id}", a.handleGetTask)
	mux.HandleFunc("GET /api/results", a.handleListResults)
	mux.HandleFunc("GET /api/history", a.handleListHistory)
	mux.HandleFunc("GET /api/schedules", a.handleListSchedules)
	mux.HandleFunc("POST /api/schedules", a.handleCreateSchedule)
	mux.HandleFunc("PATCH /api/schedules/{id}", a.handleUpdateSchedule)
	mux.HandleFunc("DELETE /api/schedules/{id}", a.handleDeleteSchedule)
	mux.HandleFunc("GET /api/status", a.handleStatus)
	mux.HandleFunc("GET /api/sites", a.handleListSites)
	mux.HandleFunc("GET /{$}", a.handleDashboard)
	return mux
}

// handleDashboard 返回数据看板页面（根路径）。
func (a *API) handleDashboard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(dashboardHTML)
}

// handleListSites 返回所有站点的品种与省份列表，供前端站点 tabs 与选择器使用。
func (a *API) handleListSites(w http.ResponseWriter, r *http.Request) {
	type siteInfo struct {
		Site       string   `json:"site"`
		Categories []string `json:"categories"`
		Provinces  []string `json:"provinces"`
	}
	var out []siteInfo
	for _, ext := range extractor.All() {
		name, ok := ext.(extractor.SiteNamer)
		if !ok {
			continue
		}
		info := siteInfo{Site: name.Name()}
		if cb, ok := ext.(extractor.CategoryURLBuilder); ok {
			info.Categories = cb.AllCategories()
		}
		if pb, ok := ext.(extractor.ProvinceURLBuilder); ok {
			info.Provinces = pb.Provinces()
		}
		out = append(out, info)
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(out), "sites": out})
}

// handleCrawl 提交语义化抓取请求，展开成多个任务入队。
func (a *API) handleCrawl(w http.ResponseWriter, r *http.Request) {
	var req model.CrawlRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}

	urls := task.Expand(req)
	if len(urls) == 0 {
		writeError(w, http.StatusBadRequest, "no urls matched the request")
		return
	}

	tasks := make([]*model.Task, 0, len(urls))
	for _, u := range urls {
		fields := req.Fields
		if len(fields) == 0 {
			fields = task.DefaultFields(u)
		}
		if err := req.Traversal.Validate(u, fields); err != nil {
			writeError(w, http.StatusBadRequest, "invalid traversal: "+err.Error())
			return
		}
		tasks = append(tasks, &model.Task{
			URL:       u,
			Fields:    fields,
			Traversal: req.Traversal,
		})
	}

	ids := make([]int64, 0, len(tasks))
	for _, t := range tasks {
		id, err := a.store.EnqueueTask(r.Context(), t)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "enqueue: "+err.Error())
			return
		}
		ids = append(ids, id)
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"count":    len(ids),
		"task_ids": ids,
	})
}

// handleSubmitTask 提交单个 URL 任务。
func (a *API) handleSubmitTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		model.Traversal
		URL      string   `json:"url"`
		Fields   []string `json:"fields"`
		Priority int      `json:"priority"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}

	fields := req.Fields
	if len(fields) == 0 {
		fields = task.DefaultFields(req.URL)
	}
	if err := req.Traversal.Validate(req.URL, fields); err != nil {
		writeError(w, http.StatusBadRequest, "invalid traversal: "+err.Error())
		return
	}
	id, err := a.store.EnqueueTask(r.Context(), &model.Task{
		URL:       req.URL,
		Fields:    fields,
		Priority:  req.Priority,
		Traversal: req.Traversal,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "enqueue: "+err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task_id": id})
}

func (a *API) handleRetryTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid task id")
		return
	}
	ok, err := a.store.RetryTask(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		t, err := a.store.GetTask(r.Context(), id)
		switch {
		case err != nil:
			writeError(w, http.StatusInternalServerError, err.Error())
		case t == nil:
			writeError(w, http.StatusNotFound, "task not found")
		default:
			writeError(w, http.StatusConflict, "only failed tasks can be retried")
		}
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"task_id": id})
}

// handleListTasks 按状态列出任务，默认 pending。
func (a *API) handleListTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	status := model.TaskStatus(q.Get("status"))
	if status == "" {
		status = model.TaskPending
	}

	limit := 100
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}

	tasks, err := a.store.ListTasks(r.Context(), status, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(tasks), "tasks": tasks})
}

// handleGetTask 查询单个任务。
func (a *API) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid task id")
		return
	}
	t, err := a.store.GetTask(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if t == nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// handleListResults 查询抓取结果：?url= 查单条，否则分页。
func (a *API) handleListResults(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	if u := q.Get("url"); u != "" {
		res, err := a.store.GetResultByURL(r.Context(), u)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if res == nil {
			writeError(w, http.StatusNotFound, "result not found")
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	offset := parseIntDefault(q.Get("offset"), 0)
	limit := parseIntDefault(q.Get("limit"), 20)

	results, err := a.store.ListResults(r.Context(), offset, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(results), "results": results})
}

// handleListHistory 按需筛选并分页返回成功抓取历史。
// from 为闭区间下界，until 为开区间上界，两者均使用 RFC3339。
func (a *API) handleListHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	var from, until time.Time
	var err error
	if raw := q.Get("from"); raw != "" {
		from, err = model.ParseCaptureTime(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid from: "+err.Error())
			return
		}
	}
	if raw := q.Get("until"); raw != "" {
		until, err = model.ParseCaptureTime(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid until: "+err.Error())
			return
		}
	}
	if !from.IsZero() && !until.IsZero() && !from.Before(until) {
		writeError(w, http.StatusBadRequest, "from must be before until")
		return
	}

	offset, ok := parseNonNegativeInt(q.Get("offset"), 0)
	if !ok {
		writeError(w, http.StatusBadRequest, "offset must be a non-negative integer")
		return
	}
	limit, ok := parsePositiveInt(q.Get("limit"), 20)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be a positive integer")
		return
	}

	results, err := a.store.ListHistory(r.Context(), q.Get("url"), from, until, offset, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if results == nil {
		results = []*model.ScrapeResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(results), "results": results})
}

// handleStatus 返回服务运行状态。
func (a *API) handleStatus(w http.ResponseWriter, r *http.Request) {
	at, errMsg := a.sched.LastPoll()
	status := map[string]any{
		"totals":          a.sched.totals(),
		"site_health":     a.sched.siteHealth(),
		"active_tasks":    a.sched.ActiveCount(),
		"last_poll_at":    at,
		"last_poll_error": errMsg,
	}
	if a.sched.cluster != nil {
		status["cluster"] = a.sched.cluster.Status()
	}
	writeJSON(w, http.StatusOK, status)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func parseIntDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return def
	}
	return n
}

func parseNonNegativeInt(s string, def int) (int, bool) {
	if s == "" {
		return def, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func parsePositiveInt(s string, def int) (int, bool) {
	if s == "" {
		return def, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}
