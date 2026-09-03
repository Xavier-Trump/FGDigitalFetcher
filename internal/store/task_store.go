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
	fieldsJSON, err := json.Marshal(t.Fields)
	if err != nil {
		return 0, fmt.Errorf("marshal fields: %w", err)
	}
	now := time.Now()
	res, err := s.db.ExecContext(ctx, `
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
	return id, nil
}

// ListTasks 按状态查询任务，按 priority DESC、id ASC 排序。
func (s *SQLiteStore) ListTasks(ctx context.Context, status model.TaskStatus, limit int) ([]*model.Task, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, url, fields_json, status, priority, COALESCE(result_id, 0), COALESCE(error_msg, ''), created_at, updated_at
		FROM tasks
		WHERE status = ?
		ORDER BY priority DESC, id ASC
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
	row := s.db.QueryRowContext(ctx, `
		SELECT id, url, fields_json, status, priority, COALESCE(result_id, 0), COALESCE(error_msg, ''), created_at, updated_at
		FROM tasks WHERE id = ?`, id)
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
		id         int64
		url        string
		fieldsJSON string
		status     string
		priority   int
		resultID   int64
		errMsg     string
		createdAt  time.Time
		updatedAt  time.Time
	)
	if err := row.Scan(&id, &url, &fieldsJSON, &status, &priority, &resultID, &errMsg, &createdAt, &updatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("scan task: %w", err)
	}

	t := &model.Task{
		ID:        id,
		URL:       url,
		Status:    model.TaskStatus(status),
		Priority:  priority,
		ResultID:  resultID,
		ErrorMsg:  errMsg,
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
	if err := json.Unmarshal([]byte(fieldsJSON), &t.Fields); err != nil {
		return nil, fmt.Errorf("unmarshal fields: %w", err)
	}
	return t, nil
}
