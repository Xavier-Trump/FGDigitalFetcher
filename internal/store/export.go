package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// StreamResults 用单个只读查询逐条导出，避免采集中分页偏移导致重复或漏行。
// 直接读取旧库时不执行建表迁移，旧记录使用 updated_at 作为时间戳。
func StreamResults(ctx context.Context, path string, history bool, exactURL string, from, until time.Time, write func(*model.ScrapeResult) error) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	uri := url.URL{Scheme: "file", OmitHost: true, Path: filepath.ToSlash(absolute), RawQuery: "mode=ro&_busy_timeout=5000"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer db.Close()
	var hasHistory, hasResults bool
	err = db.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='result_history'),
		       EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='scrape_results')`).Scan(&hasHistory, &hasResults)
	if err != nil {
		return err
	}
	if !hasResults {
		return fmt.Errorf("missing scrape_results table")
	}
	query := currentResultsSQL
	scan := scanResult
	var args []any
	if history {
		if !hasHistory {
			return nil
		}
		query, args = historyQuery(exactURL, from, until)
		scan = scanHistoryResult
	} else {
		if !hasHistory {
			query = "SELECT r.url,r.fields_json,r.meta_json,r.errors_json,NULL,r.updated_at FROM scrape_results r"
		}
		query += " WHERE r.is_deleted=0"
		if exactURL != "" {
			query += " AND r.url=?"
			args = append(args, exactURL)
		}
		query += " ORDER BY r.updated_at DESC,r.id DESC"
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		result, err := scan(rows)
		if err != nil {
			return err
		}
		if err := write(result); err != nil {
			return err
		}
	}
	return rows.Err()
}
