package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// ListHistory 分页查询成功抓取历史。
// url 为空时查询全部 URL；from 为闭区间下界，until 为开区间上界。
func (s *SQLiteStore) ListHistory(
	ctx context.Context,
	url string,
	from, until time.Time,
	offset, limit int,
) ([]*model.ScrapeResult, error) {
	query, args := historyQuery(url, from, until)
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(ctx, query+" LIMIT ? OFFSET ?", args...)
	if err != nil {
		return nil, fmt.Errorf("list history: %w", err)
	}
	defer rows.Close()

	var results []*model.ScrapeResult
	for rows.Next() {
		result, err := scanHistoryResult(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list history: %w", err)
	}
	return results, nil
}

func scanHistoryResult(row scanner) (*model.ScrapeResult, error) {
	var (
		url        string
		fieldsJSON string
		metaJSON   sql.NullString
		errorsJSON sql.NullString
		capturedNS int64
	)
	if err := row.Scan(&url, &fieldsJSON, &metaJSON, &errorsJSON, &capturedNS); err != nil {
		return nil, fmt.Errorf("scan history: %w", err)
	}

	result, err := decodeStoredResult(url, fieldsJSON, metaJSON, errorsJSON)
	if err != nil {
		return nil, err
	}
	result.Timestamp = time.Unix(0, capturedNS).UTC()
	return result, nil
}

func historyQuery(url string, from, until time.Time) (string, []any) {
	var query strings.Builder
	query.WriteString(`
		SELECT url, fields_json, meta_json, errors_json, captured_ns
		FROM result_history
		WHERE 1 = 1`)

	args := make([]any, 0, 5)
	if url != "" {
		query.WriteString(` AND url = ?`)
		args = append(args, url)
	}
	if !from.IsZero() {
		query.WriteString(` AND captured_ns >= ?`)
		args = append(args, from.UTC().UnixNano())
	}
	if !until.IsZero() {
		query.WriteString(` AND captured_ns < ?`)
		args = append(args, until.UTC().UnixNano())
	}
	query.WriteString(` ORDER BY captured_ns DESC, id DESC`)
	return query.String(), args
}
