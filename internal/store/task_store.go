package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// EnqueueTask 入队一个新任务，返回生成的任务 ID。
func (s *SQLiteStore) EnqueueTask(ctx context.Context, t *model.Task) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin enqueue task: %w", err)
	}
	defer tx.Rollback()

	id, err := enqueueTask(ctx, tx, t)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit enqueue task: %w", err)
	}
	return id, nil
}

type taskWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func enqueueTask(ctx context.Context, db taskWriter, t *model.Task) (int64, error) {
	fieldsJSON, err := json.Marshal(t.Fields)
	if err != nil {
		return 0, fmt.Errorf("marshal fields: %w", err)
	}
	now := time.Now()
	res, err := db.ExecContext(ctx, `
		INSERT INTO tasks (url, fields_json, status, priority, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		t.URL, string(fieldsJSON), string(model.TaskPending), t.Priority, now, now)
	if err != nil {
		return 0, fmt.Errorf("enqueue task: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("last insert id: %w", err)
	}
	if t.Traversal.Enabled() {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO task_options (task_id, max_pages, max_details)
			VALUES (?, ?, ?)`,
			id, t.MaxPages, t.MaxDetails); err != nil {
			return 0, fmt.Errorf("enqueue task options: %w", err)
		}
	}
	return id, nil
}

const selectTask = `SELECT tasks.id, tasks.url, tasks.fields_json, tasks.status, tasks.priority,
       COALESCE(tasks.result_id, 0), COALESCE(tasks.error_msg, ''), tasks.created_at, tasks.updated_at,
       COALESCE((SELECT schedule_id FROM scheduled_tasks WHERE task_id = tasks.id), 0),
       COALESCE(task_options.max_pages, 0), COALESCE(task_options.max_details, 0)
 FROM tasks
 LEFT JOIN task_options ON task_options.task_id = tasks.id`

// ListTasks 按状态查询任务，按 priority DESC、id ASC 排序。
func (s *SQLiteStore) ListTasks(ctx context.Context, status model.TaskStatus, limit int) ([]*model.Task, error) {
	rows, err := s.db.QueryContext(ctx, selectTask+`
		WHERE tasks.status = ?
		ORDER BY tasks.priority DESC, tasks.id ASC
		LIMIT ?`, string(status), limit)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	var tasks []*model.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// GetTask 查询单个任务，不存在时返回 (nil, nil)。
func (s *SQLiteStore) GetTask(ctx context.Context, id int64) (*model.Task, error) {
	row := s.db.QueryRowContext(ctx, selectTask+` WHERE tasks.id = ?`, id)
	return scanTask(row)
}

// UpdateTaskStatus 更新任务状态，并可选写回关联结果 ID 与错误信息。
func (s *SQLiteStore) UpdateTaskStatus(ctx context.Context, id int64, status model.TaskStatus, resultID int64, errMsg string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET status = ?, result_id = ?, error_msg = ?, updated_at = ?
		WHERE id = ?`, string(status), resultID, errMsg, time.Now(), id)
	if err != nil {
		return fmt.Errorf("update task status: %w", err)
	}
	return nil
}

// GetResultIDByURL 根据 URL 查询已保存结果的 ID，无则返回 0。
func (s *SQLiteStore) GetResultIDByURL(ctx context.Context, url string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `
		SELECT id FROM scrape_results WHERE url = ? AND is_deleted = 0
		ORDER BY id DESC LIMIT 1`, url).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("get result id: %w", err)
	}
	return id, nil
}

// scanTask 从一行反序列化 Task。
// row 复用 sqlite.go 里的 scanner 接口，兼容 *sql.Row 与 *sql.Rows。
func scanTask(row scanner) (*model.Task, error) {
	var (
		id, scheduleID int64
		url            string
		fieldsJSON     string
		status         string
		priority       int
		resultID       int64
		errMsg         string
		createdAt      time.Time
		updatedAt      time.Time
		maxPages       int
		maxDetails     int
	)
	if err := row.Scan(&id, &url, &fieldsJSON, &status, &priority, &resultID, &errMsg, &createdAt, &updatedAt, &scheduleID, &maxPages, &maxDetails); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("scan task: %w", err)
	}

	t := &model.Task{
		ID:         id,
		ScheduleID: scheduleID,
		URL:        url,
		Status:     model.TaskStatus(status),
		Priority:   priority,
		ResultID:   resultID,
		ErrorMsg:   errMsg,
		CreatedAt:  createdAt,
		UpdatedAt:  updatedAt,
		Traversal: model.Traversal{
			MaxPages:   maxPages,
			MaxDetails: maxDetails,
		},
	}
	if err := json.Unmarshal([]byte(fieldsJSON), &t.Fields); err != nil {
		return nil, fmt.Errorf("unmarshal fields: %w", err)
	}
	return t, nil
}

// CommitResult 原子写入当前值、快照和任务关联。任务状态已变化时回滚整次写入。
func (s *SQLiteStore) CommitResult(ctx context.Context, taskID int64, result *model.ScrapeResult) (int64, error) {
	if result == nil || len(result.Fields) == 0 || len(result.Errors) > 0 {
		return 0, fmt.Errorf("invalid task result")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id, err := saveResult(ctx, tx, result, taskID)
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE tasks SET status='done', result_id=?, error_msg='', updated_at=?
		WHERE id=? AND url=? AND status IN ('pending','running')`, id, time.Now(), taskID, result.URL)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n != 1 {
		return 0, fmt.Errorf("task %d no longer active or URL mismatch", taskID)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE task_options SET checkpoint = NULL
		WHERE task_id = ?`, taskID); err != nil {
		return 0, fmt.Errorf("clear task traversal checkpoint: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func (s *SQLiteStore) RecoverRunning(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET status='pending', result_id=NULL, error_msg=NULL, updated_at=?
		WHERE status='running'`, time.Now())
	return err
}

func (s *SQLiteStore) ClaimTask(ctx context.Context, id int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET status='running',updated_at=? WHERE id=? AND status='pending'`, time.Now(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *SQLiteStore) RetryTask(ctx context.Context, id int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks SET status='pending', result_id=NULL, error_msg=NULL, updated_at=?
		WHERE id=? AND status='failed'`, time.Now(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
