package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/cnhnb"
	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/roujiaosuo"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

func periodicTestRequest(t *testing.T, fields []string) (model.CrawlRequest, string) {
	t.Helper()
	req := model.CrawlRequest{
		Site:     "cnhnb",
		Province: "广西",
		Category: "辣椒",
		Fields:   append([]string(nil), fields...),
	}
	urls := task.Expand(req)
	if len(urls) != 1 {
		t.Fatalf("task.Expand(%+v) returned %d URLs, want 1: %v", req, len(urls), urls)
	}
	return req, urls[0]
}

func startPeriodicScheduler(t *testing.T, sched *Scheduler) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- sched.Run(ctx)
	}()

	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil && !errors.Is(err, context.Canceled) {
					t.Errorf("Scheduler.Run() error = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Error("Scheduler.Run() did not stop after context cancellation")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func awaitPeriodicExecutorStart(t *testing.T, started <-chan int) int {
	t.Helper()
	select {
	case call := <-started:
		return call
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for executor to start")
		return 0
	}
}

func periodicTasksWithStatus(t *testing.T, st store.Store, status model.TaskStatus) []*model.Task {
	t.Helper()
	tasks, err := st.ListTasks(context.Background(), status, 100)
	if err != nil {
		t.Fatalf("ListTasks(%s): %v", status, err)
	}
	return tasks
}

func periodicTaskCount(t *testing.T, st store.Store) int {
	t.Helper()
	total := 0
	for _, status := range []model.TaskStatus{
		model.TaskPending,
		model.TaskRunning,
		model.TaskDone,
		model.TaskFailed,
		model.TaskCancelled,
	} {
		total += len(periodicTasksWithStatus(t, st, status))
	}
	return total
}

// TestSchedulerPeriodicBypassesCacheAndRecordsEachRun verifies that schedule
// runs ignore a fresh cached result, append one history row per run, and keep
// every generated task associated with the same stable result ID.
func TestSchedulerPeriodicBypassesCacheAndRecordsEachRun(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	req, url := periodicTestRequest(t, []string{"category", "avg_price"})
	base := time.Now().UTC().Truncate(time.Second)

	cached := cleanResult(url)
	cached.Fields["category"] = model.FieldResult{
		Name:  "category",
		Value: "cached",
		Type:  "string",
	}
	cached.Timestamp = base.Add(-24 * time.Hour)
	if err := st.SaveResult(ctx, cached); err != nil {
		t.Fatalf("SaveResult(cached): %v", err)
	}
	cachedID, err := st.GetResultIDByURL(ctx, url)
	if err != nil || cachedID == 0 {
		t.Fatalf("GetResultIDByURL(cached) = %d, err=%v", cachedID, err)
	}

	scheduleID, err := st.CreateSchedule(ctx, &model.Schedule{
		CrawlRequest: req,
		Every:        "1h",
		NextRun:      base.Add(-2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}

	exec := newFakeExecutor()
	started := make(chan int, 4)
	release := make(chan struct{})
	exec.fn = func(execCtx context.Context, gotURL string, _ []string) (*model.ScrapeResult, error) {
		call := exec.callCount(gotURL)
		select {
		case started <- call:
		case <-execCtx.Done():
			return nil, execCtx.Err()
		}
		select {
		case <-release:
		case <-execCtx.Done():
			return nil, execCtx.Err()
		}

		result := cleanResult(gotURL)
		result.Fields["category"] = model.FieldResult{
			Name:  "category",
			Value: fmt.Sprintf("run-%d", call),
			Type:  "string",
		}
		result.Timestamp = base.Add(time.Duration(call) * time.Minute)
		return result, nil
	}
	sched := newTestScheduler(t, st, exec, 1)
	stopScheduler := startPeriodicScheduler(t, sched)

	if call := awaitPeriodicExecutorStart(t, started); call != 1 {
		t.Fatalf("first executor call = %d, want 1 (fresh cache must not suppress periodic run)", call)
	}
	running := periodicTasksWithStatus(t, st, model.TaskRunning)
	if len(running) != 1 {
		t.Fatalf("running tasks after first schedule dispatch = %d, want 1", len(running))
	}
	firstTask := running[0]
	if firstTask.ScheduleID != scheduleID {
		t.Errorf("first task schedule_id = %d, want %d", firstTask.ScheduleID, scheduleID)
	}
	release <- struct{}{}
	firstDone := waitTaskStatus(t, st, firstTask.ID, model.TaskDone, 10*time.Second)
	if firstDone.ResultID != cachedID {
		t.Errorf("first task result_id = %d, want stable cached result id %d", firstDone.ResultID, cachedID)
	}

	history, err := st.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory after first run: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("history rows after first run = %d, want 2 (cached baseline + one periodic run)", len(history))
	}
	if got := history[0].Fields["category"].Value; got != "run-1" {
		t.Errorf("newest history value after first run = %v, want run-1", got)
	}

	if err := st.DispatchDue(ctx, base.Add(3*time.Hour)); err != nil {
		t.Fatalf("DispatchDue(second slot): %v", err)
	}
	if call := awaitPeriodicExecutorStart(t, started); call != 2 {
		t.Fatalf("second executor call = %d, want 2", call)
	}
	running = periodicTasksWithStatus(t, st, model.TaskRunning)
	if len(running) != 1 {
		t.Fatalf("running tasks after second schedule dispatch = %d, want 1", len(running))
	}
	secondTask := running[0]
	if secondTask.ID == firstTask.ID {
		t.Fatalf("second schedule run reused task id %d", secondTask.ID)
	}
	if secondTask.ScheduleID != scheduleID {
		t.Errorf("second task schedule_id = %d, want %d", secondTask.ScheduleID, scheduleID)
	}
	release <- struct{}{}
	secondDone := waitTaskStatus(t, st, secondTask.ID, model.TaskDone, 10*time.Second)
	if secondDone.ResultID != cachedID {
		t.Errorf("second task result_id = %d, want stable result id %d", secondDone.ResultID, cachedID)
	}

	stopScheduler()
	if n := exec.callCount(url); n != 2 {
		t.Errorf("executor calls = %d, want 2", n)
	}
	if n := periodicTaskCount(t, st); n != 2 {
		t.Errorf("total tasks = %d, want 2", n)
	}
	history, err = st.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory after second run: %v", err)
	}
	if len(history) != 3 {
		t.Fatalf("history rows after second run = %d, want 3 (cached baseline + two periodic runs)", len(history))
	}
	if got := history[0].Fields["category"].Value; got != "run-2" {
		t.Errorf("newest history value after second run = %v, want run-2", got)
	}
	if got := history[1].Fields["category"].Value; got != "run-1" {
		t.Errorf("second history value = %v, want run-1", got)
	}

	resultID, err := st.GetResultIDByURL(ctx, url)
	if err != nil || resultID != cachedID {
		t.Errorf("GetResultIDByURL after reruns = %d, err=%v; want stable %d", resultID, err, cachedID)
	}
}

// TestSchedulerOrdinaryTaskTTLCacheHasNoHistory verifies that an ordinary
// task still reuses a fresh result without invoking the executor or appending
// another history row.
func TestSchedulerOrdinaryTaskTTLCacheHasNoHistory(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	req, url := periodicTestRequest(t, []string{"category", "avg_price"})
	now := time.Now().UTC().Truncate(time.Second)

	exec := newFakeExecutor()
	exec.fn = func(_ context.Context, gotURL string, _ []string) (*model.ScrapeResult, error) {
		return cleanResult(gotURL), nil
	}
	sched := newTestScheduler(t, st, exec, 1)

	if _, err := st.CreateSchedule(ctx, &model.Schedule{
		CrawlRequest: req,
		Every:        "1h",
		NextRun:      now.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	if err := st.DispatchDue(ctx, now); err != nil {
		t.Fatalf("DispatchDue(periodic): %v", err)
	}
	pending := periodicTasksWithStatus(t, st, model.TaskPending)
	if len(pending) != 1 {
		t.Fatalf("pending periodic tasks = %d, want 1", len(pending))
	}
	sched.execute(ctx, pending[0])

	cachedID, err := st.GetResultIDByURL(ctx, url)
	if err != nil || cachedID == 0 {
		t.Fatalf("GetResultIDByURL after periodic run = %d, err=%v", cachedID, err)
	}
	before, err := st.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory before ordinary task: %v", err)
	}
	if len(before) != 1 {
		t.Fatalf("history rows after periodic run = %d, want 1", len(before))
	}

	taskID, err := st.EnqueueTask(ctx, &model.Task{
		URL:    url,
		Fields: []string{"category", "avg_price"},
	})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}

	sched.execute(ctx, &model.Task{
		ID:     taskID,
		URL:    url,
		Fields: []string{"category", "avg_price"},
	})

	got, err := st.GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.Status != model.TaskDone {
		t.Fatalf("task status = %q, want done; error=%q", got.Status, got.ErrorMsg)
	}
	if got.ResultID != cachedID {
		t.Errorf("ordinary task result_id = %d, want cached id %d", got.ResultID, cachedID)
	}
	if n := exec.callCount(url); n != 1 {
		t.Errorf("executor calls = %d, want 1 total (periodic fetch only; ordinary task hits TTL cache)", n)
	}
	history, err := st.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(history) != 1 {
		t.Fatalf("history rows after ordinary cache hit = %d, want unchanged at 1", len(history))
	}
}

// TestSchedulerPeriodicFailuresDoNotRecordHistory covers both an executor
// error and a result missing a requested field on schedule-generated tasks.
func TestSchedulerPeriodicFailuresDoNotRecordHistory(t *testing.T) {
	tests := []struct {
		name    string
		scrape  func(string) (*model.ScrapeResult, error)
		wantErr string
	}{
		{
			name: "executor error",
			scrape: func(string) (*model.ScrapeResult, error) {
				return nil, errors.New("network down")
			},
			wantErr: "network down",
		},
		{
			name: "missing requested field",
			scrape: func(url string) (*model.ScrapeResult, error) {
				result := cleanResult(url)
				delete(result.Fields, "avg_price")
				return result, nil
			},
			wantErr: "avg_price",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := newTestStore(t)
			req, url := periodicTestRequest(t, []string{"category", "avg_price"})
			now := time.Now().UTC().Truncate(time.Second)

			scheduleID, err := st.CreateSchedule(ctx, &model.Schedule{
				CrawlRequest: req,
				Every:        "1h",
				NextRun:      now.Add(-2 * time.Hour),
			})
			if err != nil {
				t.Fatalf("CreateSchedule: %v", err)
			}
			if err := st.DispatchDue(ctx, now); err != nil {
				t.Fatalf("DispatchDue: %v", err)
			}
			pending := periodicTasksWithStatus(t, st, model.TaskPending)
			if len(pending) != 1 {
				t.Fatalf("pending scheduled tasks = %d, want 1", len(pending))
			}
			scheduledTask := pending[0]
			if scheduledTask.ScheduleID != scheduleID {
				t.Errorf("scheduled task id = %d, want %d", scheduledTask.ScheduleID, scheduleID)
			}

			exec := newFakeExecutor()
			exec.fn = func(_ context.Context, gotURL string, _ []string) (*model.ScrapeResult, error) {
				return tc.scrape(gotURL)
			}
			sched := newTestScheduler(t, st, exec, 1)
			sched.execute(ctx, scheduledTask)

			got, err := st.GetTask(ctx, scheduledTask.ID)
			if err != nil {
				t.Fatalf("GetTask: %v", err)
			}
			if got.Status != model.TaskFailed {
				t.Fatalf("task status = %q, want failed", got.Status)
			}
			if !strings.Contains(got.ErrorMsg, tc.wantErr) {
				t.Errorf("error_msg = %q, want it to contain %q", got.ErrorMsg, tc.wantErr)
			}
			if got.ResultID != 0 {
				t.Errorf("failed task result_id = %d, want 0", got.ResultID)
			}
			if n := exec.callCount(url); n != 1 {
				t.Errorf("executor calls = %d, want 1", n)
			}

			history, err := st.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
			if err != nil {
				t.Fatalf("ListHistory: %v", err)
			}
			if len(history) != 0 {
				t.Errorf("history rows = %d, want 0 for failed scheduled result", len(history))
			}
			result, err := st.GetResultByURL(ctx, url)
			if err != nil {
				t.Fatalf("GetResultByURL: %v", err)
			}
			if result != nil {
				t.Errorf("stored result = %+v, want nil for failed scheduled result", result)
			}
		})
	}
}

// TestSchedulerRecoveryDoesNotDuplicatePeriodicRun verifies that a
// schedule-generated task left running is recovered in place. Restarting the
// scheduler must not allocate a second task or execute the due slot twice.
func TestSchedulerRecoveryDoesNotDuplicatePeriodicRun(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	req, url := periodicTestRequest(t, []string{"category", "avg_price"})
	now := time.Now().UTC().Truncate(time.Second)

	scheduleID, err := st.CreateSchedule(ctx, &model.Schedule{
		CrawlRequest: req,
		Every:        "1h",
		NextRun:      now.Add(-2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	if err := st.DispatchDue(ctx, now); err != nil {
		t.Fatalf("DispatchDue before crash: %v", err)
	}
	pending := periodicTasksWithStatus(t, st, model.TaskPending)
	if len(pending) != 1 {
		t.Fatalf("pending tasks before simulated crash = %d, want 1", len(pending))
	}
	taskID := pending[0].ID
	if pending[0].ScheduleID != scheduleID {
		t.Fatalf("scheduled task id = %d, want schedule id %d", pending[0].ScheduleID, scheduleID)
	}
	if err := st.UpdateTaskStatus(ctx, taskID, model.TaskRunning, 0, ""); err != nil {
		t.Fatalf("UpdateTaskStatus(running): %v", err)
	}

	exec := newFakeExecutor()
	started := make(chan int, 4)
	release := make(chan struct{})
	exec.fn = func(execCtx context.Context, gotURL string, _ []string) (*model.ScrapeResult, error) {
		select {
		case started <- exec.callCount(gotURL):
		case <-execCtx.Done():
			return nil, execCtx.Err()
		}
		select {
		case <-release:
		case <-execCtx.Done():
			return nil, execCtx.Err()
		}
		return cleanResult(gotURL), nil
	}
	sched := newTestScheduler(t, st, exec, 1)
	stopScheduler := startPeriodicScheduler(t, sched)

	if call := awaitPeriodicExecutorStart(t, started); call != 1 {
		t.Fatalf("recovered executor call = %d, want 1", call)
	}
	running := periodicTasksWithStatus(t, st, model.TaskRunning)
	if len(running) != 1 || running[0].ID != taskID {
		t.Fatalf("running tasks after recovery = %+v, want only task %d", running, taskID)
	}
	if err := st.DispatchDue(ctx, now); err != nil {
		t.Fatalf("DispatchDue during recovery: %v", err)
	}
	if pending := periodicTasksWithStatus(t, st, model.TaskPending); len(pending) != 0 {
		t.Errorf("pending tasks after duplicate dispatch attempt = %d, want 0", len(pending))
	}

	release <- struct{}{}
	done := waitTaskStatus(t, st, taskID, model.TaskDone, 10*time.Second)
	stopScheduler()

	if n := exec.callCount(url); n != 1 {
		t.Errorf("executor calls = %d, want 1", n)
	}
	if n := periodicTaskCount(t, st); n != 1 {
		t.Errorf("total tasks after recovery = %d, want 1", n)
	}
	if done.ResultID == 0 {
		t.Error("recovered task result_id = 0, want associated result")
	}
	resultID, err := st.GetResultIDByURL(ctx, url)
	if err != nil || resultID != done.ResultID {
		t.Errorf("GetResultIDByURL = %d, err=%v; want task result_id %d", resultID, err, done.ResultID)
	}
	history, err := st.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(history) != 1 {
		t.Errorf("history rows = %d, want 1 for recovered run", len(history))
	}
}
