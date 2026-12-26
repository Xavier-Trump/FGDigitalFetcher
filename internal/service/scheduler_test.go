package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/config"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/middleware"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

// schedTestURL 是调度器测试用的占位 URL。
// 假 executor 不经过 extractor 路由，任何 URL 都能被「抓取」，故无需依赖真实站点。
const schedTestURL = "https://example.com/hangqing/lajiao/"

// --- 共享测试辅助（httpapi_test.go 同包复用） ---

// newTestStore 打开一个临时文件 SQLite，每个测试独立隔离。
// 不用 :memory:——modernc 驱动下内存库在连接切换时会丢数据。
func newTestStore(t *testing.T) store.Store {
	t.Helper()
	s, err := store.NewSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// newTestScheduler 组装一个 Scheduler，注入假 executor。
// limiter interval 为 0（无延迟），PollInterval 调小便于快速测试。
func newTestScheduler(t *testing.T, st store.Store, exec executor, maxConc int) *Scheduler {
	t.Helper()
	limiter := middleware.NewRateLimiter(0, task.SiteKey)
	cfg := config.SchedulerConfig{
		PollInterval:   15 * time.Millisecond,
		MaxConcurrency: maxConc,
		ResultTTL:      time.Hour,
		SiteInterval:   0,
	}
	return NewScheduler(st, exec, limiter, cfg)
}

// fakeExecutor 是可控的假 executor：实现 service.executor 接口。
// 用 mutex 保护的 map 计数每 URL 调用次数、记录并发峰值。
// gate 非 nil 时 Execute 会阻塞直到 gate 被关闭（用于观察 running 中间态与并发上限）。
type fakeExecutor struct {
	mu     sync.Mutex
	counts map[string]int
	active int
	peak   int
	gate   chan struct{}
	fn     func(ctx context.Context, url string, fields []string) (*model.ScrapeResult, error)
}

// newFakeExecutor 创建一个假 executor，fn 为空时返回空结果。
func newFakeExecutor() *fakeExecutor {
	return &fakeExecutor{counts: make(map[string]int)}
}

// Execute 实现 executor 接口。
func (e *fakeExecutor) Execute(ctx context.Context, url string, fields []string) (*model.ScrapeResult, error) {
	e.mu.Lock()
	e.counts[url]++
	e.active++
	if e.active > e.peak {
		e.peak = e.active
	}
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		e.active--
		e.mu.Unlock()
	}()

	if e.gate != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-e.gate:
		}
	}

	if e.fn != nil {
		return e.fn(ctx, url, fields)
	}
	return &model.ScrapeResult{URL: url, Fields: map[string]model.FieldResult{}}, nil
}

func (e *fakeExecutor) callCount(url string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.counts[url]
}

func (e *fakeExecutor) activeCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.active
}

func (e *fakeExecutor) peakConcurrency() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.peak
}

// cleanResult 构造一个覆盖测试任务所需字段的成功结果。
func cleanResult(url string) *model.ScrapeResult {
	return &model.ScrapeResult{
		URL: url,
		Fields: map[string]model.FieldResult{
			"title":     {Name: "title", Value: "行情", Type: "string"},
			"category":  {Name: "category", Value: "辣椒", Type: "string"},
			"avg_price": {Name: "avg_price", Value: 3.5, Type: "number"},
		},
		Metadata:  model.ResultMeta{FetcherType: "http"},
		Timestamp: time.Now(),
	}
}

// waitTaskStatus 轮询任务状态直到命中目标状态或超时，避免固定 sleep 的 flaky。
func waitTaskStatus(t *testing.T, st store.Store, id int64, want model.TaskStatus, timeout time.Duration) *model.Task {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(timeout)
	var last *model.Task
	for time.Now().Before(deadline) {
		tk, err := st.GetTask(ctx, id)
		if err != nil {
			t.Fatalf("GetTask(%d): %v", id, err)
		}
		last = tk
		if tk != nil && tk.Status == want {
			return tk
		}
		time.Sleep(10 * time.Millisecond)
	}
	if last == nil {
		t.Fatalf("task %d: timed out after %v waiting for %q (task not found)", id, timeout, want)
	}
	t.Fatalf("task %d: timed out after %v waiting for %q (last status %q, error %q)", id, timeout, want, last.Status, last.ErrorMsg)
	return nil
}

// waitTaskTerminal 轮询任务直到进入终态（done 或 failed）或超时。
func waitTaskTerminal(t *testing.T, st store.Store, id int64, timeout time.Duration) *model.Task {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(timeout)
	var last *model.Task
	for time.Now().Before(deadline) {
		tk, err := st.GetTask(ctx, id)
		if err != nil {
			t.Fatalf("GetTask(%d): %v", id, err)
		}
		last = tk
		if tk != nil && (tk.Status == model.TaskDone || tk.Status == model.TaskFailed) {
			return tk
		}
		time.Sleep(10 * time.Millisecond)
	}
	if last == nil {
		t.Fatalf("task %d: timed out after %v waiting for terminal status (task not found)", id, timeout)
	}
	t.Fatalf("task %d: timed out after %v waiting for terminal status (last %q, error %q)", id, timeout, last.Status, last.ErrorMsg)
	return nil
}

// --- 调度器用例 ---

// TestSchedulerRunSuccess 验证成功路径：executor 返回干净 result → 任务 done，
// 结果字段确实被提取、结果 ID 回写成功、结果可入库查回。
func TestSchedulerRunSuccess(t *testing.T) {
	st := newTestStore(t)
	exec := newFakeExecutor()
	exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
		return cleanResult(url), nil
	}
	sched := newTestScheduler(t, st, exec, 4)

	id, err := st.EnqueueTask(context.Background(), &model.Task{URL: schedTestURL, Fields: []string{"category", "avg_price"}})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = sched.Run(runCtx) }()

	tk := waitTaskStatus(t, st, id, model.TaskDone, 10*time.Second)
	cancel()

	if tk.Status != model.TaskDone {
		t.Fatalf("status = %q, want done", tk.Status)
	}
	if tk.ResultID == 0 {
		t.Error("ResultID = 0, want non-zero (结果 ID 回写成功)")
	}

	res, err := st.GetResultByURL(context.Background(), schedTestURL)
	if err != nil {
		t.Fatalf("GetResultByURL: %v", err)
	}
	if res == nil {
		t.Fatal("expected non-nil result after done task")
	}
	if len(res.Fields) == 0 {
		t.Errorf("expected extracted fields, got empty result")
	}
}

// TestSchedulerExecuteError 验证 executor 返回 error 时任务 failed 且 error_msg 含错误内容。
func TestSchedulerExecuteError(t *testing.T) {
	st := newTestStore(t)
	exec := newFakeExecutor()
	exec.fn = func(_ context.Context, _ string, _ []string) (*model.ScrapeResult, error) {
		return nil, errors.New("boom: network down")
	}
	sched := newTestScheduler(t, st, exec, 4)

	id, err := st.EnqueueTask(context.Background(), &model.Task{URL: schedTestURL, Fields: []string{"title"}})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = sched.Run(runCtx) }()

	tk := waitTaskStatus(t, st, id, model.TaskFailed, 10*time.Second)
	cancel()

	if tk.Status != model.TaskFailed {
		t.Fatalf("status = %q, want failed", tk.Status)
	}
	if !strings.Contains(tk.ErrorMsg, "boom: network down") {
		t.Errorf("error_msg = %q, want to contain %q", tk.ErrorMsg, "boom: network down")
	}
}

// TestSchedulerResultErrors 验证 executor 返回带 Errors 的 result（无 error）→ 任务 failed 且不入库。
func TestSchedulerResultErrors(t *testing.T) {
	st := newTestStore(t)
	exec := newFakeExecutor()
	exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
		return &model.ScrapeResult{
			URL:    url,
			Fields: map[string]model.FieldResult{},
			Errors: []model.FieldError{{Field: "", Code: "content_invalid", Message: "被反爬拦截"}},
		}, nil
	}
	sched := newTestScheduler(t, st, exec, 4)

	id, err := st.EnqueueTask(context.Background(), &model.Task{URL: schedTestURL, Fields: []string{"title"}})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = sched.Run(runCtx) }()

	tk := waitTaskStatus(t, st, id, model.TaskFailed, 10*time.Second)
	cancel()

	if tk.Status != model.TaskFailed {
		t.Fatalf("status = %q, want failed", tk.Status)
	}
	if !strings.Contains(tk.ErrorMsg, "被反爬拦截") {
		t.Errorf("error_msg = %q, want to contain %q", tk.ErrorMsg, "被反爬拦截")
	}

	res, err := st.GetResultByURL(context.Background(), schedTestURL)
	if err != nil {
		t.Fatalf("GetResultByURL: %v", err)
	}
	if res != nil {
		t.Error("expected nil result (带 Errors 的失败结果不应入库)")
	}
}

func TestSchedulerExecutionFailuresDoNotPersist(t *testing.T) {
	for _, tc := range []struct {
		name    string
		result  func(string) *model.ScrapeResult
		wantErr string
	}{
		{
			name:    "nil result",
			result:  func(string) *model.ScrapeResult { return nil },
			wantErr: "missing scrape result",
		},
		{
			name: "empty fields",
			result: func(url string) *model.ScrapeResult {
				return &model.ScrapeResult{URL: url, Fields: map[string]model.FieldResult{}}
			},
			wantErr: "empty scrape result",
		},
		{
			name: "save result failure",
			result: func(url string) *model.ScrapeResult {
				result := cleanResult(url)
				category := result.Fields["category"]
				category.Value = make(chan struct{})
				result.Fields["category"] = category
				return result
			},
			wantErr: "marshal fields",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			st := newTestStore(t)
			exec := newFakeExecutor()
			exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
				return tc.result(url), nil
			}
			sched := newTestScheduler(t, st, exec, 1)
			id, err := st.EnqueueTask(ctx, &model.Task{
				URL:    schedTestURL,
				Fields: []string{"category"},
			})
			if err != nil {
				t.Fatalf("EnqueueTask: %v", err)
			}

			sched.execute(ctx, &model.Task{ID: id, URL: schedTestURL, Fields: []string{"category"}})

			got, err := st.GetTask(ctx, id)
			if err != nil {
				t.Fatalf("GetTask: %v", err)
			}
			if got.Status != model.TaskFailed {
				t.Errorf("status = %q, want failed", got.Status)
			}
			if !strings.Contains(got.ErrorMsg, tc.wantErr) {
				t.Errorf("error_msg = %q, want to contain %q", got.ErrorMsg, tc.wantErr)
			}
			if got.ResultID != 0 {
				t.Errorf("result ID = %d, want 0", got.ResultID)
			}
			saved, err := st.GetResultByURL(ctx, schedTestURL)
			if err != nil {
				t.Fatalf("GetResultByURL: %v", err)
			}
			if saved != nil {
				t.Errorf("persisted result = %+v, want none", saved)
			}
		})
	}
}

// TestSchedulerDedup 验证 TTL 内已抓取过的 URL 直接 done 且不调用 executor。
func TestSchedulerDedup(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	// 预置结果，模拟 TTL 内已抓取
	if err := st.SaveResult(ctx, cleanResult(schedTestURL)); err != nil {
		t.Fatalf("SaveResult: %v", err)
	}

	exec := newFakeExecutor()
	exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
		return cleanResult(url), nil
	}
	sched := newTestScheduler(t, st, exec, 4)

	id, err := st.EnqueueTask(ctx, &model.Task{URL: schedTestURL, Fields: []string{"title"}})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = sched.Run(runCtx) }()

	tk := waitTaskStatus(t, st, id, model.TaskDone, 10*time.Second)
	cancel()

	if tk.Status != model.TaskDone {
		t.Fatalf("status = %q, want done", tk.Status)
	}
	if n := exec.callCount(schedTestURL); n != 0 {
		t.Errorf("executor called %d times for %q, want 0 (去重应跳过执行)", n, schedTestURL)
	}
	wantID, err := st.GetResultIDByURL(ctx, schedTestURL)
	if err != nil || wantID == 0 || tk.ResultID != wantID {
		t.Fatalf("cached result ID = %d, want %d (err=%v)", tk.ResultID, wantID, err)
	}
}

func TestSchedulerResultCoverage(t *testing.T) {
	for _, tc := range []struct {
		name        string
		field       string
		cachedError bool
		want        model.TaskStatus
	}{
		{"missing cached field", "avg_price", false, model.TaskDone},
		{"previous extraction failed", "category", true, model.TaskDone},
		{"missing after fetch", "unsupported", false, model.TaskFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			st := newTestStore(t)
			cached := cleanResult(schedTestURL)
			delete(cached.Fields, "avg_price")
			if tc.cachedError {
				cached.Errors = []model.FieldError{{Message: "previous error"}}
			}
			if err := st.SaveResult(ctx, cached); err != nil {
				t.Fatal(err)
			}
			exec := newFakeExecutor()
			exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
				return cleanResult(url), nil
			}
			sched := newTestScheduler(t, st, exec, 1)
			task := &model.Task{URL: schedTestURL, Fields: []string{"category", tc.field}}
			id, err := st.EnqueueTask(ctx, task)
			if err != nil {
				t.Fatal(err)
			}
			task.ID = id
			sched.execute(ctx, task)
			got, err := st.GetTask(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if exec.callCount(task.URL) != 1 || got.Status != tc.want {
				t.Fatalf("calls = %d, status = %s, want 1 and %s", exec.callCount(task.URL), got.Status, tc.want)
			}
			if tc.want == model.TaskFailed {
				if got.ResultID != 0 || !strings.Contains(got.ErrorMsg, tc.field) {
					t.Errorf("unexpected failed task: %+v", got)
				}
				return
			}
			saved, err := st.GetResult(ctx, got.ResultID)
			if err != nil || saved == nil || saved.Fields[tc.field].Value == nil || len(saved.Errors) > 0 {
				t.Fatalf("missing refreshed result: %+v, err=%v", saved, err)
			}
		})
	}
}

func TestSchedulerConcurrentSameURL(t *testing.T) {
	ctx := t.Context()
	st := newTestStore(t)
	exec := newFakeExecutor()
	exec.gate = make(chan struct{})
	exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
		return cleanResult(url), nil
	}
	sched := newTestScheduler(t, st, exec, 2)
	var ids []int64
	for range 2 {
		id, err := st.EnqueueTask(ctx, &model.Task{URL: schedTestURL, Fields: []string{"category"}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	// 阻塞第一个任务，确保同轮取出的第二个任务不能提前判定为缓存未命中。
	sem := make(chan struct{}, 2)
	sched.poll(ctx, sem)
	waitTaskStatus(t, st, ids[1], model.TaskPending, time.Second)
	close(exec.gate)
	first := waitTaskStatus(t, st, ids[0], model.TaskDone, time.Second)
	deadline := time.Now().Add(time.Second)
	for sched.ActiveCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("completed task did not release URL")
		}
		time.Sleep(time.Millisecond)
	}
	sched.poll(ctx, sem)
	second := waitTaskStatus(t, st, ids[1], model.TaskDone, time.Second)
	if first.ResultID == 0 || second.ResultID != first.ResultID || exec.callCount(schedTestURL) != 1 {
		t.Fatalf("IDs %d/%d, executions %d", first.ResultID, second.ResultID, exec.callCount(schedTestURL))
	}
}

// TestSchedulerRecoverStaleRunning 验证 Run 启动时把残留 running 任务重置回 pending 并最终执行。
func TestSchedulerRecoverStaleRunning(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	id, err := st.EnqueueTask(ctx, &model.Task{URL: schedTestURL, Fields: []string{"title"}})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}
	// 预置为 running，模拟上次进程中断残留
	if err := st.UpdateTaskStatus(ctx, id, model.TaskRunning, 0, ""); err != nil {
		t.Fatalf("UpdateTaskStatus running: %v", err)
	}

	exec := newFakeExecutor()
	exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
		return cleanResult(url), nil
	}
	sched := newTestScheduler(t, st, exec, 4)

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = sched.Run(runCtx) }()

	tk := waitTaskStatus(t, st, id, model.TaskDone, 10*time.Second)
	cancel()

	if tk.Status != model.TaskDone {
		t.Fatalf("status = %q, want done (stale running 应被重置并重新执行)", tk.Status)
	}
	if n := exec.callCount(schedTestURL); n != 1 {
		t.Errorf("executor called %d times, want 1", n)
	}
}

// TestSchedulerPendingToRunning 验证任务经历 pending→running 中间态，再最终 done。
func TestSchedulerPendingToRunning(t *testing.T) {
	st := newTestStore(t)
	exec := newFakeExecutor()
	exec.gate = make(chan struct{}) // 阻塞 Execute，让任务停在 running
	exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
		return cleanResult(url), nil
	}
	sched := newTestScheduler(t, st, exec, 4)

	id, err := st.EnqueueTask(context.Background(), &model.Task{URL: schedTestURL, Fields: []string{"title"}})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = sched.Run(runCtx) }()

	// 观察到 running 中间态
	if tk := waitTaskStatus(t, st, id, model.TaskRunning, 10*time.Second); tk.Status != model.TaskRunning {
		t.Fatalf("status = %q, want running", tk.Status)
	}

	// 释放 gate，让任务继续执行到 done
	close(exec.gate)
	tk := waitTaskStatus(t, st, id, model.TaskDone, 10*time.Second)
	cancel()

	if tk.Status != model.TaskDone {
		t.Fatalf("status = %q, want done", tk.Status)
	}
}

// TestSchedulerConcurrencyLimit 验证 MaxConcurrency=2 时并发峰值 <= 2 且 4 个任务最终都 done。
func TestSchedulerConcurrencyLimit(t *testing.T) {
	st := newTestStore(t)
	exec := newFakeExecutor()
	exec.gate = make(chan struct{}) // 阻塞 Execute，让并发任务同时停在 running
	exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
		return cleanResult(url), nil
	}
	sched := newTestScheduler(t, st, exec, 2) // MaxConcurrency = 2

	ctx := context.Background()
	var ids []int64
	for i := 0; i < 4; i++ {
		u := fmt.Sprintf("https://example.com/item/%d", i)
		id, err := st.EnqueueTask(ctx, &model.Task{URL: u, Fields: []string{"title"}})
		if err != nil {
			t.Fatalf("EnqueueTask(%d): %v", i, err)
		}
		ids = append(ids, id)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = sched.Run(runCtx) }()

	// 等至少 2 个 goroutine 进入 Execute（说明 sem 已占满）
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && exec.activeCount() < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	if exec.activeCount() < 2 {
		t.Fatal("timed out waiting for 2 concurrent executes")
	}
	if p := exec.peakConcurrency(); p > 2 {
		t.Errorf("peak concurrency = %d, want <= 2", p)
	}

	// 释放全部阻塞的 Execute
	close(exec.gate)
	for _, id := range ids {
		waitTaskStatus(t, st, id, model.TaskDone, 10*time.Second)
	}
	cancel()

	if p := exec.peakConcurrency(); p > 2 {
		t.Errorf("peak concurrency = %d, want <= 2", p)
	}
}
