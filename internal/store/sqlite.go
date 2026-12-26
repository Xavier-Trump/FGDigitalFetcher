package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"

	_ "modernc.org/sqlite" // 纯 Go SQLite 驱动，无需 CGO
)

// SQLiteStore 是 Store 接口的 SQLite 实现。
//
// 连接参数：
//   - journal_mode=WAL：读不阻塞写，爬虫边写边查不卡
//   - busy_timeout=5000：写锁冲突时等待 5 秒而非立即报错
type SQLiteStore struct {
	db *sql.DB
}

// NewSQLite 打开（或创建）SQLite 数据库并执行迁移。
func NewSQLite(path string) (*SQLiteStore, error) {
	// DSN 参数必须以 ? 开头——modernc 用 strings.IndexRune(dsn, '?') 定位查询串，
	// 少了 ? 整个字符串（含参数）会被当成文件名，WAL 和 busy_timeout 全部失效。
	db, err := sql.Open("sqlite", path+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// WAL 模式需要连接持有，设置连接池
	db.SetMaxOpenConns(1)

	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}

	return &SQLiteStore{db: db}, nil
}

// Close 关闭数据库连接。
func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

// SaveResult 保存一条结果，URL 已存在则更新，并为成功且非空的结果追加历史。
func (s *SQLiteStore) SaveResult(ctx context.Context, r *model.ScrapeResult) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin save result: %w", err)
	}
	defer tx.Rollback()

	if _, err := saveResult(ctx, tx, r, 0); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit result: %w", err)
	}
	return nil
}

// saveResult 在调用方事务内更新当前结果，并根据需要追加历史。
// 成功指没有字段错误且至少提取到一个字段。
func saveResult(ctx context.Context, tx *sql.Tx, r *model.ScrapeResult, taskID int64) (int64, error) {
	if r == nil {
		return 0, fmt.Errorf("save result: nil scrape result")
	}

	fieldsJSON, err := json.Marshal(r.Fields)
	if err != nil {
		return 0, fmt.Errorf("marshal fields: %w", err)
	}
	metaJSON, err := json.Marshal(r.Metadata)
	if err != nil {
		return 0, fmt.Errorf("marshal meta: %w", err)
	}
	errorJSON, err := json.Marshal(r.Errors)
	if err != nil {
		return 0, fmt.Errorf("marshal errors: %w", err)
	}

	domain := extractDomain(r.URL)
	now := time.Now()

	var resultID int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO scrape_results (url, domain, fields_json, meta_json, errors_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET
			fields_json = excluded.fields_json,
			meta_json   = excluded.meta_json,
			errors_json = excluded.errors_json,
			is_deleted  = 0,
			updated_at  = excluded.updated_at
		RETURNING id
	`, r.URL, domain, string(fieldsJSON), string(metaJSON), string(errorJSON), now, now).Scan(&resultID)
	if err != nil {
		return 0, fmt.Errorf("insert result: %w", err)
	}

	if len(r.Errors) == 0 && len(r.Fields) > 0 {
		capturedAt := r.Timestamp
		if capturedAt.IsZero() {
			capturedAt = now
		}
		if !model.FitsUnixNano(capturedAt) {
			return 0, fmt.Errorf("capture time outside SQLite nanosecond range")
		}

		var taskValue any
		if taskID != 0 {
			taskValue = taskID
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO result_history
				(url, captured_ns, fields_json, meta_json, errors_json, task_id)
			VALUES (?, ?, ?, ?, ?, ?)
		`, r.URL, capturedAt.UnixNano(), string(fieldsJSON), string(metaJSON), string(errorJSON), taskValue); err != nil {
			return 0, fmt.Errorf("insert result history: %w", err)
		}
	}

	return resultID, nil
}

const currentResultsSQL = `SELECT r.url, r.fields_json, r.meta_json, r.errors_json,
			(SELECT h.captured_ns FROM result_history h
			 WHERE h.url = r.url ORDER BY h.id DESC LIMIT 1),
			r.updated_at
		FROM scrape_results r`

// GetResult 根据 ID 查询单条结果。
func (s *SQLiteStore) GetResult(ctx context.Context, id int64) (*model.ScrapeResult, error) {
	row := s.db.QueryRowContext(ctx, currentResultsSQL+` WHERE r.id = ? AND r.is_deleted = 0
	`, id)
	return scanResult(row)
}

// GetResultByURL 根据 URL 查询最新的抓取结果。
func (s *SQLiteStore) GetResultByURL(ctx context.Context, url string) (*model.ScrapeResult, error) {
	row := s.db.QueryRowContext(ctx, currentResultsSQL+` WHERE r.url = ? AND r.is_deleted = 0
		`, url)
	return scanResult(row)
}

// ListResults 分页查询结果列表。
func (s *SQLiteStore) ListResults(ctx context.Context, offset, limit int) ([]*model.ScrapeResult, error) {
	rows, err := s.db.QueryContext(ctx, currentResultsSQL+` WHERE r.is_deleted = 0
		ORDER BY r.updated_at DESC, r.id DESC LIMIT ? OFFSET ?
	`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list results: %w", err)
	}
	defer rows.Close()

	var results []*model.ScrapeResult
	for rows.Next() {
		r, err := scanResult(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	return results, rows.Err()
}

// DeleteResult 软删除一条结果。
func (s *SQLiteStore) DeleteResult(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE scrape_results SET is_deleted = 1, updated_at = ? WHERE id = ?`,
		time.Now(), id)
	if err != nil {
		return fmt.Errorf("delete result: %w", err)
	}
	return nil
}

// IsDuplicate 判断 URL 在 ttl 内是否已抓取过。
func (s *SQLiteStore) IsDuplicate(ctx context.Context, url string, ttl time.Duration) (bool, error) {
	if ttl <= 0 {
		return false, nil
	}
	var updated time.Time
	err := s.db.QueryRowContext(ctx, "SELECT updated_at FROM scrape_results WHERE url=? AND is_deleted=0", url).Scan(&updated)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("is duplicate: %w", err)
	}
	return updated.After(time.Now().Add(-ttl)), nil
}

// --- 内部辅助 ---

// scanResult 从一行数据反序列化 ScrapeResult。
// row 同时兼容 *sql.Row 和 *sql.Rows（都实现 Scan）。
type scanner interface {
	Scan(dest ...any) error
}

func scanResult(row scanner) (*model.ScrapeResult, error) {
	var (
		url              string
		fieldsJSON       string
		metaJSON         sql.NullString
		errorsJSON       sql.NullString
		latestCapturedNS sql.NullInt64
		updatedAt        time.Time
	)
	if err := row.Scan(&url, &fieldsJSON, &metaJSON, &errorsJSON, &latestCapturedNS, &updatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // 未找到返回 nil, nil
		}
		return nil, fmt.Errorf("scan result: %w", err)
	}

	r, err := decodeStoredResult(url, fieldsJSON, metaJSON, errorsJSON)
	if err != nil {
		return nil, err
	}
	if latestCapturedNS.Valid && len(r.Fields) > 0 && len(r.Errors) == 0 {
		r.Timestamp = time.Unix(0, latestCapturedNS.Int64).UTC()
	} else {
		r.Timestamp = updatedAt.UTC()
	}
	return r, nil
}

// decodeStoredResult 反序列化结果中的 JSON 字段，兼容旧数据的 NULL 元信息与错误字段。
func decodeStoredResult(url, fieldsJSON string, metaJSON, errorsJSON sql.NullString) (*model.ScrapeResult, error) {
	r := &model.ScrapeResult{URL: url}

	if err := json.Unmarshal([]byte(fieldsJSON), &r.Fields); err != nil {
		return nil, fmt.Errorf("unmarshal fields: %w", err)
	}
	if metaJSON.Valid && metaJSON.String != "" {
		if err := json.Unmarshal([]byte(metaJSON.String), &r.Metadata); err != nil {
			return nil, fmt.Errorf("unmarshal meta: %w", err)
		}
	}
	if errorsJSON.Valid && errorsJSON.String != "" {
		if err := json.Unmarshal([]byte(errorsJSON.String), &r.Errors); err != nil {
			return nil, fmt.Errorf("unmarshal errors: %w", err)
		}
	}

	return r, nil
}

// extractDomain 从 URL 提取域名。
func extractDomain(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	return strings.ToLower(u.Hostname())
}
