package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

func (s *SQLiteStore) CreateSchedule(ctx context.Context, plan *model.Schedule) (int64, error) {
	if plan.NextRun.IsZero() || !model.FitsUnixNano(plan.NextRun) {
		return 0, fmt.Errorf("invalid next_run")
	}
	request, err := json.Marshal(plan.CrawlRequest)
	if err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO schedules(request_json, every_interval, daily_at, paused, next_ns)
		VALUES (?, ?, ?, ?, ?)`,
		string(request), plan.Every, plan.DailyAt, plan.Paused, plan.NextRun.UnixNano())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

const selectSchedule = `SELECT id, request_json, every_interval, daily_at, paused, next_ns, last_ns FROM schedules`

func scanSchedule(row scanner) (*model.Schedule, error) {
	var p model.Schedule
	var request string
	var next int64
	var last sql.NullInt64
	err := row.Scan(&p.ID, &request, &p.Every, &p.DailyAt, &p.Paused, &next, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(request), &p.CrawlRequest); err != nil {
		return nil, fmt.Errorf("schedule %d: %w", p.ID, err)
	}
	p.NextRun = time.Unix(0, next)
	if last.Valid {
		t := time.Unix(0, last.Int64)
		p.LastRun = &t
	}
	return &p, nil
}

func (s *SQLiteStore) ListSchedules(ctx context.Context) ([]*model.Schedule, error) {
	rows, err := s.db.QueryContext(ctx, selectSchedule+" ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plans []*model.Schedule
	for rows.Next() {
		p, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	return plans, rows.Err()
}

func (s *SQLiteStore) SetSchedulePaused(ctx context.Context, id int64, paused bool, now time.Time) (*model.Schedule, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	p, err := scanSchedule(tx.QueryRowContext(ctx, selectSchedule+" WHERE id=?", id))
	if err != nil || p == nil || p.Paused == paused {
		return p, err
	}
	if !paused {
		// 暂停期间错过的时刻不补跑，固定间隔仍沿用原起点。
		p.NextRun, err = p.NextAfter(now)
		if err != nil {
			return nil, err
		}
	}
	p.Paused = paused
	if _, err := tx.ExecContext(ctx, "UPDATE schedules SET paused=?, next_ns=? WHERE id=?", paused, p.NextRun.UnixNano(), id); err != nil {
		return nil, err
	}
	return p, tx.Commit()
}

func (s *SQLiteStore) DeleteSchedule(ctx context.Context, id int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM schedules WHERE id=?", id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DispatchDue 先释放查询占用的连接，再逐个计划提交，单个失败不阻塞其余计划。
func (s *SQLiteStore) DispatchDue(ctx context.Context, now time.Time) error {
	rows, err := s.db.QueryContext(ctx, selectSchedule+" WHERE paused=0 AND next_ns<=? ORDER BY next_ns,id", now.UnixNano())
	if err != nil {
		return err
	}
	defer rows.Close()
	var due []*model.Schedule
	var failures []error
	for rows.Next() {
		p, err := scanSchedule(rows)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		due = append(due, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range due {
		if err := s.dispatch(ctx, p, now); err != nil {
			failures = append(failures, fmt.Errorf("dispatch schedule %d: %w", p.ID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *SQLiteStore) dispatch(ctx context.Context, p *model.Schedule, now time.Time) error {
	next, err := p.NextAfter(now)
	if err != nil {
		return err
	}
	urls := task.Expand(p.CrawlRequest)
	if len(urls) == 0 {
		return fmt.Errorf("no matching targets")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 抢占仍然有效的时隙。同一时隙被其他轮询处理、暂停或删除时跳过。
	res, err := tx.ExecContext(ctx, `
		UPDATE schedules SET next_ns=? WHERE id=? AND next_ns=? AND paused=0`,
		next.UnixNano(), p.ID, p.NextRun.UnixNano())
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	var active bool
	err = tx.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM scheduled_tasks st JOIN tasks t ON t.id=st.task_id
			WHERE st.schedule_id=? AND t.status IN ('pending','running')
		)`, p.ID).Scan(&active)
	if err != nil {
		return err
	}
	if active {
		return tx.Commit()
	}
	for _, url := range urls {
		fields := p.Fields
		if len(fields) == 0 {
			fields = task.DefaultFields(url)
		}
		id, err := enqueueTask(ctx, tx, &model.Task{
			URL:       url,
			Fields:    fields,
			Traversal: p.CrawlRequest.Traversal,
		})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO scheduled_tasks(task_id, schedule_id, slot_ns) VALUES (?, ?, ?)`,
			id, p.ID, p.NextRun.UnixNano())
		if err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE schedules SET last_ns=? WHERE id=?", now.UnixNano(), p.ID); err != nil {
		return err
	}
	return tx.Commit()
}
