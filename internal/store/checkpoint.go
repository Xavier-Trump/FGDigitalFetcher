package store

import (
	"context"
	"database/sql"
	"fmt"
)

func (s *SQLiteStore) LoadCheckpoint(ctx context.Context, id int64) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, "SELECT checkpoint FROM task_options WHERE task_id=?", id).Scan(&data)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("missing traversal options for task %d", id)
	}
	return data, err
}
func (s *SQLiteStore) SaveCheckpoint(ctx context.Context, id int64, data []byte) error {
	res, err := s.db.ExecContext(ctx, "UPDATE task_options SET checkpoint=? WHERE task_id=?", data, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("missing task %d checkpoint", id)
	}
	return nil
}
