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

// SaveResult 保存一条结果，URL 已存在则更新。
func (s *SQLiteStore) SaveResult(ctx context.Context, r *model.ScrapeResult) error {
	fieldsJSON, err := json.Marshal(r.Fields)
	if err != nil {
		return fmt.Errorf("marshal fields: %w", err)
	}
	metaJSON, err := json.Marshal(r.Metadata)
	if err != nil {
		return fmt.Errorf("marshal meta: %w", err)
	}
	errorJSON, err := json.Marshal(r.Errors)
	if err != nil {
		return fmt.Errorf("marshal errors: %w", err)
	}

	domain := extractDomain(r.URL)
	now := time.Now()

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO scrape_results (url, domain, fields_json, meta_json, errors_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET
			fields_json = excluded.fields_json,
			meta_json   = excluded.meta_json,
			errors_json = excluded.errors_json,
			is_deleted  = 0,
			updated_at  = excluded.updated_at
	`, r.URL, domain, string(fieldsJSON), string(metaJSON), string(errorJSON), now, now)
	if err != nil {
		return fmt.Errorf("insert result: %w", err)
	}
	return nil
}

// GetResult 根据 ID 查询单条结果。
func (s *SQLiteStore) GetResult(ctx context.Context, id int64) (*model.ScrapeResult, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT url, fields_json, meta_json, errors_json
		FROM scrape_results WHERE id = ? AND is_deleted = 0
	`, id)
	return scanResult(row)
}

// GetResultByURL 根据 URL 查询最新的抓取结果。
func (s *SQLiteStore) GetResultByURL(ctx context.Context, url string) (*model.ScrapeResult, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT url, fields_json, meta_json, errors_json
		FROM scrape_results WHERE url = ? AND is_deleted = 0
		`, url)
	return scanResult(row)
}

// ListResults 分页查询结果列表。
func (s *SQLiteStore) ListResults(ctx context.Context, offset, limit int) ([]*model.ScrapeResult, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT url, fields_json, meta_json, errors_json
		FROM scrape_results WHERE is_deleted = 0
		ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?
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
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM scrape_results
		WHERE url = ? AND is_deleted = 0 AND updated_at > ?
	`, url, time.Now().Add(-ttl)).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("is duplicate: %w", err)
	}
	return count > 0, nil
}

// --- 内部辅助 ---

// scanResult 从一行数据反序列化 ScrapeResult。
// row 同时兼容 *sql.Row 和 *sql.Rows（都实现 Scan）。
type scanner interface {
	Scan(dest ...any) error
}

func scanResult(row scanner) (*model.ScrapeResult, error) {
	var url, fieldsJSON, metaJSON, errorsJSON string
	if err := row.Scan(&url, &fieldsJSON, &metaJSON, &errorsJSON); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // 未找到返回 nil, nil
		}
		return nil, fmt.Errorf("scan result: %w", err)
	}

	r := &model.ScrapeResult{URL: url}

	if err := json.Unmarshal([]byte(fieldsJSON), &r.Fields); err != nil {
		return nil, fmt.Errorf("unmarshal fields: %w", err)
	}
	if err := json.Unmarshal([]byte(metaJSON), &r.Metadata); err != nil {
		return nil, fmt.Errorf("unmarshal meta: %w", err)
	}
	if err := json.Unmarshal([]byte(errorsJSON), &r.Errors); err != nil {
		return nil, fmt.Errorf("unmarshal errors: %w", err)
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
