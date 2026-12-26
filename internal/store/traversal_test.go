package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/cnhnb"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

func assertTaskTraversal(t *testing.T, got *model.Task, want model.Traversal) {
	t.Helper()

	if got == nil {
		t.Fatal("GetTask returned nil")
	}
	if !reflect.DeepEqual(got.Traversal, want) {
		t.Errorf("traversal = %+v, want %+v", got.Traversal, want)
	}
}

func countTaskOptions(t *testing.T, st *SQLiteStore) int {
	t.Helper()

	var count int
	if err := st.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM task_options`).Scan(&count); err != nil {
		t.Fatalf("count task_options: %v", err)
	}
	return count
}

func TestEnqueueTaskTraversalAndDefault(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	want := model.Traversal{MaxPages: 4, MaxDetails: 12}

	withOptionsID, err := st.EnqueueTask(ctx, &model.Task{
		URL:       "https://www.roujiaosuo.com/mall/search.php?keyword=1",
		Fields:    []string{"item_list"},
		Traversal: want,
	})
	if err != nil {
		t.Fatalf("EnqueueTask with traversal: %v", err)
	}
	withoutOptionsID, err := st.EnqueueTask(ctx, &model.Task{
		URL:    "https://example.com/item",
		Fields: []string{"price_list"},
	})
	if err != nil {
		t.Fatalf("EnqueueTask without traversal: %v", err)
	}

	if count := countTaskOptions(t, st); count != 1 {
		t.Fatalf("task_options count = %d, want 1", count)
	}
	var maxPages, maxDetails int
	if err := st.db.QueryRowContext(
		ctx,
		`SELECT max_pages, max_details FROM task_options WHERE task_id = ?`,
		withOptionsID,
	).Scan(&maxPages, &maxDetails); err != nil {
		t.Fatalf("query task_options: %v", err)
	}
	if maxPages != want.MaxPages || maxDetails != want.MaxDetails {
		t.Errorf("stored traversal = (%d, %d), want (%d, %d)",
			maxPages, maxDetails, want.MaxPages, want.MaxDetails)
	}

	got, err := st.GetTask(ctx, withOptionsID)
	if err != nil {
		t.Fatalf("GetTask with traversal: %v", err)
	}
	assertTaskTraversal(t, got, want)

	got, err = st.GetTask(ctx, withoutOptionsID)
	if err != nil {
		t.Fatalf("GetTask without traversal: %v", err)
	}
	assertTaskTraversal(t, got, model.Traversal{})

	listed, err := st.ListTasks(ctx, model.TaskPending, 10)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("ListTasks returned %d tasks, want 2", len(listed))
	}
	seen := make(map[int64]model.Traversal, len(listed))
	for _, item := range listed {
		seen[item.ID] = item.Traversal
	}
	if seen[withOptionsID] != want {
		t.Errorf("listed traversal = %+v, want %+v", seen[withOptionsID], want)
	}
	if seen[withoutOptionsID] != (model.Traversal{}) {
		t.Errorf("listed default traversal = %+v, want zero", seen[withoutOptionsID])
	}
}

func TestLegacyTaskDefaultsToZeroTraversal(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := raw.ExecContext(ctx, `
		CREATE TABLE tasks (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			url         TEXT NOT NULL,
			fields_json TEXT NOT NULL,
			status      TEXT NOT NULL DEFAULT 'pending',
			priority    INTEGER NOT NULL DEFAULT 0,
			result_id   INTEGER,
			error_msg   TEXT,
			created_at  DATETIME NOT NULL,
			updated_at  DATETIME NOT NULL
		)`); err != nil {
		t.Fatalf("create legacy tasks table: %v", err)
	}
	createdAt := time.Date(2025, time.December, 1, 2, 3, 4, 0, time.UTC)
	if _, err := raw.ExecContext(ctx, `
		INSERT INTO tasks (url, fields_json, status, priority, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		"https://example.com/legacy", `["price_list"]`, string(model.TaskPending), 2, createdAt, createdAt,
	); err != nil {
		t.Fatalf("insert legacy task: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	st, err := NewSQLite(path)
	if err != nil {
		t.Fatalf("NewSQLite legacy db: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	got, err := st.GetTask(ctx, 1)
	if err != nil {
		t.Fatalf("GetTask legacy: %v", err)
	}
	assertTaskTraversal(t, got, model.Traversal{})

	listed, err := st.ListTasks(ctx, model.TaskPending, 10)
	if err != nil {
		t.Fatalf("ListTasks legacy: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("ListTasks returned %d legacy tasks, want 1", len(listed))
	}
	assertTaskTraversal(t, listed[0], model.Traversal{})
	if count := countTaskOptions(t, st); count != 0 {
		t.Errorf("task_options count for legacy task = %d, want 0", count)
	}
}

func TestTaskTraversalSurvivesRestartAndRecovery(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "recovery.db")
	want := model.Traversal{MaxPages: 6, MaxDetails: 9}

	first, err := NewSQLite(path)
	if err != nil {
		t.Fatalf("NewSQLite first open: %v", err)
	}
	taskID, err := first.EnqueueTask(ctx, &model.Task{
		URL:       "https://www.roujiaosuo.com/mall/search.php?keyword=2",
		Fields:    []string{"item_list"},
		Traversal: want,
	})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}
	claimed, err := first.ClaimTask(ctx, taskID)
	if err != nil || !claimed {
		t.Fatalf("ClaimTask = %v, %v; want true, nil", claimed, err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first db: %v", err)
	}

	restarted, err := NewSQLite(path)
	if err != nil {
		t.Fatalf("NewSQLite restart: %v", err)
	}
	t.Cleanup(func() { _ = restarted.Close() })

	if err := restarted.RecoverRunning(ctx); err != nil {
		t.Fatalf("RecoverRunning: %v", err)
	}
	got, err := restarted.GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTask after recovery: %v", err)
	}
	if got == nil || got.Status != model.TaskPending {
		t.Fatalf("recovered task = %+v, want pending", got)
	}
	assertTaskTraversal(t, got, want)

	var storedMaxPages, storedMaxDetails int
	if err := restarted.db.QueryRowContext(
		ctx,
		`SELECT max_pages, max_details FROM task_options WHERE task_id = ?`,
		taskID,
	).Scan(&storedMaxPages, &storedMaxDetails); err != nil {
		t.Fatalf("query recovered task_options: %v", err)
	}
	if storedMaxPages != want.MaxPages || storedMaxDetails != want.MaxDetails {
		t.Errorf("recovered stored traversal = (%d, %d), want (%d, %d)",
			storedMaxPages, storedMaxDetails, want.MaxPages, want.MaxDetails)
	}
}

func TestEnqueueTaskRollsBackWhenOptionsInsertFails(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	want := model.Traversal{MaxPages: 3, MaxDetails: 5}

	if _, err := st.db.ExecContext(ctx, `
		CREATE TRIGGER fail_enqueue_task_options
		BEFORE INSERT ON task_options
		BEGIN
			SELECT RAISE(ABORT, 'forced task_options insert failure');
		END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	_, err := st.EnqueueTask(ctx, &model.Task{
		URL:       "https://www.roujiaosuo.com/mall/search.php?keyword=3",
		Fields:    []string{"item_list"},
		Traversal: want,
	})
	if err == nil {
		t.Fatal("EnqueueTask succeeded despite forced task_options insert failure")
	}

	var taskCount int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks`).Scan(&taskCount); err != nil {
		t.Fatalf("count tasks after rollback: %v", err)
	}
	if taskCount != 0 {
		t.Errorf("tasks after rollback = %d, want 0", taskCount)
	}
	if count := countTaskOptions(t, st); count != 0 {
		t.Errorf("task_options after rollback = %d, want 0", count)
	}

	if _, err := st.db.ExecContext(ctx, `DROP TRIGGER fail_enqueue_task_options`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}
	id, err := st.EnqueueTask(ctx, &model.Task{
		URL:       "https://www.roujiaosuo.com/mall/search.php?keyword=3",
		Fields:    []string{"item_list"},
		Traversal: want,
	})
	if err != nil {
		t.Fatalf("EnqueueTask after rollback: %v", err)
	}
	got, err := st.GetTask(ctx, id)
	if err != nil {
		t.Fatalf("GetTask after retry: %v", err)
	}
	assertTaskTraversal(t, got, want)
}

func TestCommitResultClearsCheckpointOnlyAfterSuccess(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	taskURL := "https://www.roujiaosuo.com/mall/search.php?keyword=4"
	wantTraversal := model.Traversal{MaxPages: 4, MaxDetails: 6}
	taskID, err := st.EnqueueTask(ctx, &model.Task{
		URL:       taskURL,
		Fields:    []string{"item_list"},
		Traversal: wantTraversal,
	})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}

	checkpoint := []byte(`{"page":2}`)
	if _, err := st.db.ExecContext(
		ctx,
		`UPDATE task_options SET checkpoint = ? WHERE task_id = ?`,
		checkpoint, taskID,
	); err != nil {
		t.Fatalf("set traversal checkpoint: %v", err)
	}
	if _, err := st.db.ExecContext(ctx, `
		CREATE TRIGGER fail_checkpoint_commit_task
		BEFORE UPDATE OF status ON tasks
		BEGIN
			SELECT RAISE(ABORT, 'forced task completion failure');
		END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	result := &model.ScrapeResult{
		URL: taskURL,
		Fields: map[string]model.FieldResult{
			"item_list": {Name: "item_list", Value: []any{"item"}, Type: "string"},
		},
		Timestamp: time.Date(2032, time.February, 3, 4, 5, 6, 0, time.UTC),
	}
	if _, err := st.CommitResult(ctx, taskID, result); err == nil {
		t.Fatal("CommitResult succeeded despite forced task completion failure")
	}
	var storedCheckpoint []byte
	if err := st.db.QueryRowContext(
		ctx,
		`SELECT checkpoint FROM task_options WHERE task_id = ?`,
		taskID,
	).Scan(&storedCheckpoint); err != nil {
		t.Fatalf("query checkpoint after failed commit: %v", err)
	}
	if string(storedCheckpoint) != string(checkpoint) {
		t.Errorf("checkpoint after failed commit = %q, want %q", storedCheckpoint, checkpoint)
	}

	if _, err := st.db.ExecContext(ctx, `DROP TRIGGER fail_checkpoint_commit_task`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}
	if _, err := st.CommitResult(ctx, taskID, result); err != nil {
		t.Fatalf("CommitResult after removing failure: %v", err)
	}
	if err := st.db.QueryRowContext(
		ctx,
		`SELECT checkpoint FROM task_options WHERE task_id = ?`,
		taskID,
	).Scan(&storedCheckpoint); err != nil {
		t.Fatalf("query checkpoint after successful commit: %v", err)
	}
	if storedCheckpoint != nil {
		t.Errorf("checkpoint after successful commit = %q, want NULL", storedCheckpoint)
	}
	got, err := st.GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTask after commit: %v", err)
	}
	assertTaskTraversal(t, got, wantTraversal)
}

func TestScheduleDispatchPropagatesTraversalAndRollsBack(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	base := time.Date(2031, time.January, 2, 3, 0, 0, 0, time.UTC)
	request := model.CrawlRequest{
		Site:      "cnhnb",
		Province:  "广西",
		Category:  "辣椒",
		Fields:    []string{"avg_price", "price_list"},
		Traversal: model.Traversal{MaxPages: 5, MaxDetails: 8},
	}
	scheduleID, err := st.CreateSchedule(ctx, &model.Schedule{
		CrawlRequest: request,
		Every:        "1h",
		NextRun:      base,
	})
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}

	if _, err := st.db.ExecContext(ctx, `
		CREATE TRIGGER fail_dispatch_task_options
		BEFORE INSERT ON task_options
		BEGIN
			SELECT RAISE(ABORT, 'forced dispatch task_options insert failure');
		END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	if err := st.DispatchDue(ctx, base); err == nil {
		t.Fatal("DispatchDue succeeded despite forced task_options insert failure")
	}
	if tasks, links := scheduleDispatchCounts(t, st, scheduleID); tasks != 0 || links != 0 {
		t.Fatalf("failed dispatch counts tasks=%d links=%d, want 0 and 0", tasks, links)
	}
	if count := countTaskOptions(t, st); count != 0 {
		t.Fatalf("failed dispatch task_options = %d, want 0", count)
	}
	schedules := listSchedulesForTest(t, st)
	if len(schedules) != 1 || !schedules[0].NextRun.Equal(base) || schedules[0].LastRun != nil {
		t.Fatalf("schedule after failed dispatch = %+v, want unchanged at %s", schedules, base)
	}

	if _, err := st.db.ExecContext(ctx, `DROP TRIGGER fail_dispatch_task_options`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}
	if err := st.DispatchDue(ctx, base); err != nil {
		t.Fatalf("DispatchDue after rollback: %v", err)
	}

	expectedURLs := task.Expand(request)
	if len(expectedURLs) == 0 {
		t.Fatal("schedule request expanded to no URLs")
	}
	tasks, links := scheduleDispatchCounts(t, st, scheduleID)
	if tasks != len(expectedURLs) || links != len(expectedURLs) {
		t.Fatalf("dispatch counts tasks=%d links=%d, want %d and %d",
			tasks, links, len(expectedURLs), len(expectedURLs))
	}
	if count := countTaskOptions(t, st); count != len(expectedURLs) {
		t.Fatalf("dispatched task_options = %d, want %d", count, len(expectedURLs))
	}

	listed, err := st.ListTasks(ctx, model.TaskPending, 100)
	if err != nil {
		t.Fatalf("ListTasks dispatched tasks: %v", err)
	}
	if len(listed) != len(expectedURLs) {
		t.Fatalf("ListTasks returned %d tasks, want %d", len(listed), len(expectedURLs))
	}
	for _, item := range listed {
		if item.ScheduleID != scheduleID {
			t.Errorf("task %d schedule_id = %d, want %d", item.ID, item.ScheduleID, scheduleID)
		}
		assertTaskTraversal(t, item, request.Traversal)

		got, err := st.GetTask(ctx, item.ID)
		if err != nil {
			t.Fatalf("GetTask(%d): %v", item.ID, err)
		}
		if got.ScheduleID != scheduleID {
			t.Errorf("GetTask(%d) schedule_id = %d, want %d", item.ID, got.ScheduleID, scheduleID)
		}
		assertTaskTraversal(t, got, request.Traversal)
	}
}
