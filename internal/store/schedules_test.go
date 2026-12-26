package store

import (
	"context"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/cnhnb"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

func scheduleTestRequest() model.CrawlRequest {
	return model.CrawlRequest{
		Site:     "cnhnb",
		Province: "广西",
		Category: "辣椒",
		Fields:   []string{"avg_price", "price_list"},
	}
}

func createScheduleForTest(
	t *testing.T,
	st *SQLiteStore,
	every string,
	nextRun time.Time,
) int64 {
	t.Helper()

	id, err := st.CreateSchedule(context.Background(), &model.Schedule{
		CrawlRequest: scheduleTestRequest(),
		Every:        every,
		NextRun:      nextRun,
	})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	if id <= 0 {
		t.Fatalf("CreateSchedule id = %d, want positive", id)
	}
	return id
}

func scheduleDispatchCounts(t *testing.T, st *SQLiteStore, scheduleID int64) (tasks, links int) {
	t.Helper()

	ctx := context.Background()
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks`).Scan(&tasks); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if err := st.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM scheduled_tasks WHERE schedule_id = ?`,
		scheduleID,
	).Scan(&links); err != nil {
		t.Fatalf("count scheduled tasks: %v", err)
	}
	return tasks, links
}

func listSchedulesForTest(t *testing.T, st *SQLiteStore) []*model.Schedule {
	t.Helper()

	schedules, err := st.ListSchedules(context.Background())
	if err != nil {
		t.Fatalf("ListSchedules: %v", err)
	}
	return schedules
}

func TestScheduleCRUDAndConfiguredNextRun(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	nextRun := time.Date(2030, time.March, 4, 5, 6, 7, 89, time.UTC)
	request := scheduleTestRequest()

	id, err := st.CreateSchedule(ctx, &model.Schedule{
		CrawlRequest: request,
		Every:        "2h",
		NextRun:      nextRun,
	})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	if id <= 0 {
		t.Fatalf("CreateSchedule id = %d, want positive", id)
	}

	schedules := listSchedulesForTest(t, st)
	if len(schedules) != 1 {
		t.Fatalf("ListSchedules returned %d rows, want 1", len(schedules))
	}
	created := schedules[0]
	if created.ID != id {
		t.Errorf("schedule id = %d, want %d", created.ID, id)
	}
	if !reflect.DeepEqual(created.CrawlRequest, request) {
		t.Errorf("crawl request = %+v, want %+v", created.CrawlRequest, request)
	}
	if created.Every != "2h" || created.DailyAt != "" {
		t.Errorf("triggers every=%q daily_at=%q, want 2h and empty", created.Every, created.DailyAt)
	}
	if created.Paused {
		t.Error("created schedule is paused, want active")
	}
	if !created.NextRun.Equal(nextRun) {
		t.Errorf("NextRun = %s, want configured %s", created.NextRun, nextRun)
	}
	if created.LastRun != nil {
		t.Errorf("LastRun = %s, want nil", created.LastRun)
	}

	pauseAt := nextRun.Add(-time.Minute)
	paused, err := st.SetSchedulePaused(ctx, id, true, pauseAt)
	if err != nil {
		t.Fatalf("SetSchedulePaused(true): %v", err)
	}
	if paused == nil {
		t.Fatal("SetSchedulePaused(true) returned nil schedule")
	}
	if !paused.Paused || !paused.NextRun.Equal(nextRun) {
		t.Errorf("paused schedule = %+v, want paused with NextRun %s", paused, nextRun)
	}

	resumed, err := st.SetSchedulePaused(ctx, id, false, pauseAt)
	if err != nil {
		t.Fatalf("SetSchedulePaused(false): %v", err)
	}
	if resumed == nil {
		t.Fatal("SetSchedulePaused(false) returned nil schedule")
	}
	if resumed.Paused || !resumed.NextRun.Equal(nextRun) {
		t.Errorf("resumed schedule = %+v, want active with NextRun %s", resumed, nextRun)
	}

	deleted, err := st.DeleteSchedule(ctx, id)
	if err != nil {
		t.Fatalf("DeleteSchedule: %v", err)
	}
	if !deleted {
		t.Fatal("DeleteSchedule returned false, want true")
	}
	if schedules = listSchedulesForTest(t, st); len(schedules) != 0 {
		t.Fatalf("ListSchedules after delete returned %d rows, want 0", len(schedules))
	}

	deleted, err = st.DeleteSchedule(ctx, id)
	if err != nil {
		t.Fatalf("second DeleteSchedule: %v", err)
	}
	if deleted {
		t.Fatal("second DeleteSchedule returned true, want false")
	}

	for _, wantPaused := range []bool{true, false} {
		got, err := st.SetSchedulePaused(ctx, 999999, wantPaused, pauseAt)
		if err != nil {
			t.Errorf("SetSchedulePaused(%v) missing schedule error = %v, want nil", wantPaused, err)
		}
		if got != nil {
			t.Errorf("SetSchedulePaused(%v) missing schedule = %+v, want nil", wantPaused, got)
		}
	}
}

func TestDispatchDueAfterRestartCoalescesMissedRounds(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "schedules.db")
	base := time.Date(2026, time.January, 2, 3, 0, 0, 0, time.UTC)

	first, err := NewSQLite(path)
	if err != nil {
		t.Fatalf("NewSQLite first open: %v", err)
	}
	scheduleID := createScheduleForTest(t, first, "1h", base)
	if err := first.Close(); err != nil {
		t.Fatalf("Close before restart: %v", err)
	}

	restarted, err := NewSQLite(path)
	if err != nil {
		t.Fatalf("NewSQLite restart: %v", err)
	}
	t.Cleanup(func() { _ = restarted.Close() })

	expectedURLs := task.Expand(scheduleTestRequest())
	if len(expectedURLs) == 0 {
		t.Fatal("scheduleTestRequest expanded to no URLs")
	}

	dispatchAt := base.Add(5*time.Hour + 30*time.Minute)
	if err := restarted.DispatchDue(ctx, dispatchAt); err != nil {
		t.Fatalf("DispatchDue after restart: %v", err)
	}

	tasks, links := scheduleDispatchCounts(t, restarted, scheduleID)
	if tasks != len(expectedURLs) || links != len(expectedURLs) {
		t.Fatalf("dispatch counts tasks=%d links=%d, want %d for one coalesced round",
			tasks, links, len(expectedURLs))
	}

	listed, err := restarted.ListTasks(ctx, model.TaskPending, 100)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(listed) != len(expectedURLs) {
		t.Fatalf("ListTasks returned %d tasks, want %d", len(listed), len(expectedURLs))
	}
	for _, item := range listed {
		if item.ScheduleID != scheduleID {
			t.Errorf("task %d schedule_id = %d, want %d", item.ID, item.ScheduleID, scheduleID)
		}
		if !reflect.DeepEqual(item.Fields, scheduleTestRequest().Fields) {
			t.Errorf("task %d fields = %v, want %v", item.ID, item.Fields, scheduleTestRequest().Fields)
		}
	}

	schedules := listSchedulesForTest(t, restarted)
	if len(schedules) != 1 {
		t.Fatalf("ListSchedules returned %d rows, want 1", len(schedules))
	}
	wantNextRun := base.Add(6 * time.Hour)
	if !schedules[0].NextRun.Equal(wantNextRun) {
		t.Errorf("NextRun after coalesced dispatch = %s, want %s",
			schedules[0].NextRun, wantNextRun)
	}
	if schedules[0].LastRun == nil {
		t.Error("LastRun after dispatch = nil, want non-nil")
	}

	if err := restarted.DispatchDue(ctx, dispatchAt); err != nil {
		t.Fatalf("second DispatchDue at same time: %v", err)
	}
	tasksAfter, linksAfter := scheduleDispatchCounts(t, restarted, scheduleID)
	if tasksAfter != tasks || linksAfter != links {
		t.Errorf("second DispatchDue created another round: tasks=%d links=%d, want %d and %d",
			tasksAfter, linksAfter, tasks, links)
	}
}

func TestDispatchDueConcurrentCallsCreateOneRound(t *testing.T) {
	ctx := context.Background()
	base := time.Date(2026, time.February, 3, 4, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "concurrent-schedules.db")
	const workers = 8
	stores := make([]*SQLiteStore, workers)
	for i := range stores {
		st, err := NewSQLite(path)
		if err != nil {
			t.Fatalf("NewSQLite connection %d: %v", i, err)
		}
		stores[i] = st
		t.Cleanup(func() { _ = st.Close() })
	}
	st := stores[0]
	scheduleID := createScheduleForTest(t, st, "1h", base)
	expectedURLs := task.Expand(scheduleTestRequest())
	if len(expectedURLs) == 0 {
		t.Fatal("scheduleTestRequest expanded to no URLs")
	}

	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(worker int) {
			defer wg.Done()
			<-start
			errs <- stores[worker].DispatchDue(ctx, base.Add(2*time.Hour))
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Errorf("concurrent DispatchDue: %v", err)
		}
	}

	tasks, links := scheduleDispatchCounts(t, st, scheduleID)
	if tasks != len(expectedURLs) || links != len(expectedURLs) {
		t.Fatalf("concurrent dispatch counts tasks=%d links=%d, want %d and %d",
			tasks, links, len(expectedURLs), len(expectedURLs))
	}

	listed, err := st.ListTasks(ctx, model.TaskPending, 100)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	seen := make(map[string]int, len(listed))
	for _, item := range listed {
		seen[item.URL]++
	}
	for _, wantURL := range expectedURLs {
		if got := seen[wantURL]; got != 1 {
			t.Errorf("task count for URL %q = %d, want 1", wantURL, got)
		}
	}
	if len(seen) != len(expectedURLs) {
		t.Errorf("unique dispatched URLs = %d, want %d", len(seen), len(expectedURLs))
	}
}

func TestDispatchDueSkipsOverlappingPendingOrRunningTask(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status model.TaskStatus
	}{
		{name: "pending", status: model.TaskPending},
		{name: "running", status: model.TaskRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newTestStore(t)
			ctx := context.Background()
			base := time.Date(2026, time.April, 5, 6, 0, 0, 0, time.UTC)
			scheduleID := createScheduleForTest(t, st, "1h", base)

			if err := st.DispatchDue(ctx, base); err != nil {
				t.Fatalf("initial DispatchDue: %v", err)
			}
			tasks, links := scheduleDispatchCounts(t, st, scheduleID)
			if tasks == 0 || links == 0 {
				t.Fatalf("initial dispatch counts tasks=%d links=%d, want positive", tasks, links)
			}
			if tc.status == model.TaskRunning {
				if _, err := st.db.ExecContext(
					ctx,
					`UPDATE tasks SET status = ?`,
					string(model.TaskRunning),
				); err != nil {
					t.Fatalf("mark scheduled tasks running: %v", err)
				}
			}

			if err := st.DispatchDue(ctx, base.Add(time.Hour)); err != nil {
				t.Fatalf("overlapping DispatchDue: %v", err)
			}
			tasksAfter, linksAfter := scheduleDispatchCounts(t, st, scheduleID)
			if tasksAfter != tasks || linksAfter != links {
				t.Errorf("overlapping dispatch counts tasks=%d links=%d, want %d and %d",
					tasksAfter, linksAfter, tasks, links)
			}

			schedules := listSchedulesForTest(t, st)
			if len(schedules) != 1 {
				t.Fatalf("ListSchedules returned %d rows, want 1", len(schedules))
			}
			wantNextRun := base.Add(2 * time.Hour)
			if !schedules[0].NextRun.Equal(wantNextRun) {
				t.Errorf("NextRun after skipped overlap = %s, want %s",
					schedules[0].NextRun, wantNextRun)
			}
		})
	}
}

func TestSchedulePauseResumeSkipsMissedRounds(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, time.May, 6, 7, 0, 0, 0, time.UTC)
	scheduleID := createScheduleForTest(t, st, "1h", base)

	if _, err := st.SetSchedulePaused(ctx, scheduleID, true, base.Add(-time.Minute)); err != nil {
		t.Fatalf("pause schedule: %v", err)
	}
	if err := st.DispatchDue(ctx, base.Add(3*time.Hour)); err != nil {
		t.Fatalf("DispatchDue while paused: %v", err)
	}
	if tasks, links := scheduleDispatchCounts(t, st, scheduleID); tasks != 0 || links != 0 {
		t.Fatalf("paused dispatch counts tasks=%d links=%d, want 0 and 0", tasks, links)
	}

	resumed, err := st.SetSchedulePaused(ctx, scheduleID, false, base.Add(3*time.Hour))
	if err != nil {
		t.Fatalf("resume schedule: %v", err)
	}
	if resumed == nil || resumed.Paused {
		t.Fatalf("resumed schedule = %+v, want active", resumed)
	}
	wantNextRun := base.Add(4 * time.Hour)
	if !resumed.NextRun.Equal(wantNextRun) {
		t.Errorf("NextRun immediately after resume = %s, want %s", resumed.NextRun, wantNextRun)
	}

	if err := st.DispatchDue(ctx, base.Add(3*time.Hour)); err != nil {
		t.Fatalf("DispatchDue immediately after resume: %v", err)
	}
	if tasks, links := scheduleDispatchCounts(t, st, scheduleID); tasks != 0 || links != 0 {
		t.Fatalf("resume replayed missed rounds: tasks=%d links=%d, want 0 and 0", tasks, links)
	}

	if err := st.DispatchDue(ctx, wantNextRun); err != nil {
		t.Fatalf("DispatchDue at resumed next run: %v", err)
	}
	expectedURLs := task.Expand(scheduleTestRequest())
	if tasks, links := scheduleDispatchCounts(t, st, scheduleID); tasks != len(expectedURLs) || links != len(expectedURLs) {
		t.Errorf("dispatch after resumed NextRun counts tasks=%d links=%d, want %d and %d",
			tasks, links, len(expectedURLs), len(expectedURLs))
	}
}

func TestDeleteSchedulePreservesDispatchedTaskSource(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, time.June, 7, 8, 0, 0, 0, time.UTC)
	scheduleID := createScheduleForTest(t, st, "1h", base)

	if err := st.DispatchDue(ctx, base); err != nil {
		t.Fatalf("DispatchDue: %v", err)
	}
	listed, err := st.ListTasks(ctx, model.TaskPending, 100)
	if err != nil {
		t.Fatalf("ListTasks before delete: %v", err)
	}
	if len(listed) == 0 {
		t.Fatal("ListTasks before delete returned no tasks")
	}
	dispatched := listed[0]
	if dispatched.ScheduleID != scheduleID {
		t.Fatalf("dispatched task schedule_id = %d, want %d", dispatched.ScheduleID, scheduleID)
	}

	deleted, err := st.DeleteSchedule(ctx, scheduleID)
	if err != nil {
		t.Fatalf("DeleteSchedule: %v", err)
	}
	if !deleted {
		t.Fatal("DeleteSchedule returned false, want true")
	}

	got, err := st.GetTask(ctx, dispatched.ID)
	if err != nil {
		t.Fatalf("GetTask after schedule delete: %v", err)
	}
	if got == nil {
		t.Fatal("GetTask after schedule delete returned nil, want retained task")
	}
	if got.ScheduleID != scheduleID {
		t.Errorf("retained task schedule_id = %d, want %d", got.ScheduleID, scheduleID)
	}
	if got.Status != model.TaskPending {
		t.Errorf("retained task status = %q, want pending", got.Status)
	}

	tasks, links := scheduleDispatchCounts(t, st, scheduleID)
	if tasks != len(listed) || links != len(listed) {
		t.Errorf("after schedule delete counts tasks=%d links=%d, want %d and %d",
			tasks, links, len(listed), len(listed))
	}

	if err := st.DispatchDue(ctx, base.Add(time.Hour)); err != nil {
		t.Fatalf("DispatchDue after schedule delete: %v", err)
	}
	tasksAfter, linksAfter := scheduleDispatchCounts(t, st, scheduleID)
	if tasksAfter != tasks || linksAfter != links {
		t.Errorf("deleted schedule dispatched more tasks: tasks=%d links=%d, want %d and %d",
			tasksAfter, linksAfter, tasks, links)
	}
}

func TestDispatchDueRollsBackWhenScheduledTaskInsertFails(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, time.July, 8, 9, 0, 0, 0, time.UTC)
	scheduleID := createScheduleForTest(t, st, "1h", base)

	if _, err := st.db.ExecContext(ctx, `
		CREATE TRIGGER fail_scheduled_task_insert
		BEFORE INSERT ON scheduled_tasks
		BEGIN
			SELECT RAISE(ABORT, 'forced scheduled_tasks insert failure');
		END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	if err := st.DispatchDue(ctx, base); err == nil {
		t.Fatal("DispatchDue succeeded despite forced scheduled_tasks insert failure")
	}
	if tasks, links := scheduleDispatchCounts(t, st, scheduleID); tasks != 0 || links != 0 {
		t.Fatalf("failed dispatch counts tasks=%d links=%d, want 0 and 0", tasks, links)
	}

	schedules := listSchedulesForTest(t, st)
	if len(schedules) != 1 {
		t.Fatalf("ListSchedules after failed dispatch returned %d rows, want 1", len(schedules))
	}
	if !schedules[0].NextRun.Equal(base) {
		t.Errorf("NextRun after failed dispatch = %s, want unchanged %s", schedules[0].NextRun, base)
	}
	if schedules[0].LastRun != nil {
		t.Errorf("LastRun after failed dispatch = %s, want nil", schedules[0].LastRun)
	}

	if _, err := st.db.ExecContext(ctx, `DROP TRIGGER fail_scheduled_task_insert`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}
	if err := st.DispatchDue(ctx, base); err != nil {
		t.Fatalf("DispatchDue after removing trigger: %v", err)
	}
	expected := len(task.Expand(scheduleTestRequest()))
	if tasks, links := scheduleDispatchCounts(t, st, scheduleID); tasks != expected || links != expected {
		t.Errorf("retry counts tasks=%d links=%d, want %d and %d", tasks, links, expected, expected)
	}
}

func TestCommitResultPersistsResultHistoryAndTaskTogether(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	resultURL := "https://example.com/scheduled/commit-success"
	taskID, err := st.EnqueueTask(ctx, &model.Task{
		URL:    resultURL,
		Fields: []string{"avg_price"},
	})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}

	capturedAt := time.Date(2026, time.August, 9, 10, 11, 12, 345000000, time.UTC)
	result := &model.ScrapeResult{
		URL: resultURL,
		Fields: map[string]model.FieldResult{
			"avg_price": {Name: "avg_price", Value: 3.25, Type: "number"},
		},
		Metadata:  model.ResultMeta{FetcherType: "http"},
		Timestamp: capturedAt,
	}
	resultID, err := st.CommitResult(ctx, taskID, result)
	if err != nil {
		t.Fatalf("CommitResult: %v", err)
	}
	if resultID <= 0 {
		t.Fatalf("CommitResult result id = %d, want positive", resultID)
	}

	gotTask, err := st.GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if gotTask == nil {
		t.Fatal("GetTask returned nil")
	}
	if gotTask.Status != model.TaskDone || gotTask.ResultID != resultID {
		t.Errorf("task status=%q result_id=%d, want done and %d",
			gotTask.Status, gotTask.ResultID, resultID)
	}

	current, err := st.GetResultByURL(ctx, resultURL)
	if err != nil {
		t.Fatalf("GetResultByURL: %v", err)
	}
	if current == nil {
		t.Fatal("GetResultByURL returned nil")
	}
	if current.Fields["avg_price"].Value != 3.25 {
		t.Errorf("current avg_price = %v, want 3.25", current.Fields["avg_price"].Value)
	}
	if !current.Timestamp.Equal(capturedAt) {
		t.Errorf("current timestamp = %s, want %s", current.Timestamp, capturedAt)
	}

	history, err := st.ListHistory(ctx, resultURL, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(history) != 1 {
		t.Fatalf("ListHistory returned %d rows, want 1", len(history))
	}
	if history[0].Fields["avg_price"].Value != 3.25 || !history[0].Timestamp.Equal(capturedAt) {
		t.Errorf("history = %+v, want committed value and timestamp", history[0])
	}

	var storedTaskID int64
	if err := st.db.QueryRowContext(
		ctx,
		`SELECT task_id FROM result_history WHERE url = ?`,
		resultURL,
	).Scan(&storedTaskID); err != nil {
		t.Fatalf("query history task_id: %v", err)
	}
	if storedTaskID != taskID {
		t.Errorf("history task_id = %d, want %d", storedTaskID, taskID)
	}
}

func TestCommitResultRollsBackOnFailure(t *testing.T) {
	for _, tc := range []struct {
		name      string
		trigger   string
		drop      string
		failStage string
	}{
		{
			name: "history insert",
			trigger: `
				CREATE TRIGGER fail_commit_history
				BEFORE INSERT ON result_history
				BEGIN
					SELECT RAISE(ABORT, 'forced history insert failure');
				END
			`,
			drop:      `DROP TRIGGER fail_commit_history`,
			failStage: "result_history insert",
		},
		{
			name: "task completion",
			trigger: `
				CREATE TRIGGER fail_commit_task
				BEFORE UPDATE OF status ON tasks
				BEGIN
					SELECT RAISE(ABORT, 'forced task completion failure');
				END
			`,
			drop:      `DROP TRIGGER fail_commit_task`,
			failStage: "task completion update",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newTestStore(t)
			ctx := context.Background()
			resultURL := "https://example.com/scheduled/atomic-rollback"
			taskID, err := st.EnqueueTask(ctx, &model.Task{
				URL:    resultURL,
				Fields: []string{"avg_price"},
			})
			if err != nil {
				t.Fatalf("EnqueueTask: %v", err)
			}
			if _, err := st.db.ExecContext(ctx, tc.trigger); err != nil {
				t.Fatalf("create failure trigger: %v", err)
			}

			result := &model.ScrapeResult{
				URL: resultURL,
				Fields: map[string]model.FieldResult{
					"avg_price": {Name: "avg_price", Value: 4.5, Type: "number"},
				},
				Timestamp: time.Date(2026, time.September, 10, 11, 12, 13, 0, time.UTC),
			}
			resultID, err := st.CommitResult(ctx, taskID, result)
			if err == nil {
				t.Fatalf("CommitResult succeeded despite forced %s failure", tc.failStage)
			}

			current, err := st.GetResultByURL(ctx, resultURL)
			if err != nil {
				t.Fatalf("GetResultByURL after failed commit: %v", err)
			}
			if current != nil {
				t.Errorf("failed commit left current result id=%d, want none", resultID)
			}
			history, err := st.ListHistory(ctx, resultURL, time.Time{}, time.Time{}, 0, 10)
			if err != nil {
				t.Fatalf("ListHistory after failed commit: %v", err)
			}
			if len(history) != 0 {
				t.Errorf("failed commit left %d history rows, want 0", len(history))
			}
			gotTask, err := st.GetTask(ctx, taskID)
			if err != nil {
				t.Fatalf("GetTask after failed commit: %v", err)
			}
			if gotTask == nil {
				t.Fatal("GetTask after failed commit returned nil")
			}
			if gotTask.Status != model.TaskPending || gotTask.ResultID != 0 {
				t.Errorf("task after failed commit status=%q result_id=%d, want pending and 0",
					gotTask.Status, gotTask.ResultID)
			}

			if _, err := st.db.ExecContext(ctx, tc.drop); err != nil {
				t.Fatalf("drop failure trigger: %v", err)
			}
			resultID, err = st.CommitResult(ctx, taskID, result)
			if err != nil {
				t.Fatalf("CommitResult after removing trigger: %v", err)
			}
			if resultID <= 0 {
				t.Fatalf("CommitResult retry result id = %d, want positive", resultID)
			}
		})
	}
}

func TestClaimTaskOnlyClaimsPendingOnce(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id, err := st.EnqueueTask(ctx, &model.Task{URL: "https://example.com/claim"})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}

	claimed, err := st.ClaimTask(ctx, id)
	if err != nil || !claimed {
		t.Fatalf("first ClaimTask = %v, %v; want true, nil", claimed, err)
	}
	claimed, err = st.ClaimTask(ctx, id)
	if err != nil || claimed {
		t.Fatalf("second ClaimTask = %v, %v; want false, nil", claimed, err)
	}
	got, err := st.GetTask(ctx, id)
	if err != nil || got == nil || got.Status != model.TaskRunning {
		t.Fatalf("claimed task = %+v, error %v; want running", got, err)
	}
}

func TestRecoverRunningOnlyResetsRunningTasks(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	enqueue := func(url string, priority int) int64 {
		t.Helper()
		id, err := st.EnqueueTask(ctx, &model.Task{URL: url, Priority: priority})
		if err != nil {
			t.Fatalf("EnqueueTask(%s): %v", url, err)
		}
		return id
	}
	runningID := enqueue("https://example.com/running", 0)
	doneID := enqueue("https://example.com/done", 0)
	failedID := enqueue("https://example.com/failed", 0)
	pendingID := enqueue("https://example.com/pending", 5)
	if err := st.UpdateTaskStatus(ctx, runningID, model.TaskRunning, 55, "interrupted"); err != nil {
		t.Fatalf("mark running: %v", err)
	}
	if err := st.UpdateTaskStatus(ctx, doneID, model.TaskDone, 77, ""); err != nil {
		t.Fatalf("mark done: %v", err)
	}
	if err := st.UpdateTaskStatus(ctx, failedID, model.TaskFailed, 0, "boom"); err != nil {
		t.Fatalf("mark failed: %v", err)
	}

	if err := st.RecoverRunning(ctx); err != nil {
		t.Fatalf("RecoverRunning: %v", err)
	}

	running, err := st.GetTask(ctx, runningID)
	if err != nil {
		t.Fatalf("GetTask running: %v", err)
	}
	if running.Status != model.TaskPending || running.ResultID != 0 || running.ErrorMsg != "" {
		t.Errorf("recovered running task = %+v, want pending with cleared result and error", running)
	}
	done, err := st.GetTask(ctx, doneID)
	if err != nil {
		t.Fatalf("GetTask done: %v", err)
	}
	if done.Status != model.TaskDone || done.ResultID != 77 {
		t.Errorf("done task after recovery = %+v, want unchanged done/77", done)
	}
	failed, err := st.GetTask(ctx, failedID)
	if err != nil {
		t.Fatalf("GetTask failed: %v", err)
	}
	if failed.Status != model.TaskFailed || failed.ErrorMsg != "boom" {
		t.Errorf("failed task after recovery = %+v, want unchanged failed/boom", failed)
	}
	pending, err := st.GetTask(ctx, pendingID)
	if err != nil {
		t.Fatalf("GetTask pending: %v", err)
	}
	if pending.Status != model.TaskPending || pending.Priority != 5 {
		t.Errorf("pending task after recovery = %+v, want unchanged pending/priority 5", pending)
	}
}
