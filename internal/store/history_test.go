package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func historyResult(url, value string, captured time.Time) *model.ScrapeResult {
	return &model.ScrapeResult{
		URL: url,
		Fields: map[string]model.FieldResult{
			"category": {
				Name:  "category",
				Value: value,
				Type:  "string",
			},
		},
		Metadata: model.ResultMeta{
			FetcherType: "http",
		},
		Timestamp: captured,
	}
}

func TestSaveResultPersistsHistoryAndReadsNewestTimestamp(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	url := "https://example.com/history"
	base := time.Date(2026, 3, 4, 5, 6, 7, 123456789, time.UTC)

	first := historyResult(url, "first", base.Add(2*time.Hour))
	if err := s.SaveResult(ctx, first); err != nil {
		t.Fatalf("SaveResult first: %v", err)
	}
	second := historyResult(url, "second", base.Add(time.Hour))
	if err := s.SaveResult(ctx, second); err != nil {
		t.Fatalf("SaveResult second: %v", err)
	}

	current, err := s.GetResultByURL(ctx, url)
	if err != nil {
		t.Fatalf("GetResultByURL: %v", err)
	}
	if current == nil {
		t.Fatal("GetResultByURL returned nil")
	}
	if current.Fields["category"].Value != "second" {
		t.Errorf("current value = %v, want second", current.Fields["category"].Value)
	}
	if !current.Timestamp.Equal(second.Timestamp) {
		t.Errorf("current timestamp = %v, want %v", current.Timestamp, second.Timestamp)
	}
	if current.Timestamp.Location() != time.UTC {
		t.Errorf("current timestamp location = %v, want UTC", current.Timestamp.Location())
	}

	history, err := s.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("history length = %d, want 2", len(history))
	}
	if history[0].Fields["category"].Value != "first" {
		t.Errorf("newest captured value = %v, want first", history[0].Fields["category"].Value)
	}
	if history[1].Fields["category"].Value != "second" {
		t.Errorf("older captured value = %v, want second", history[1].Fields["category"].Value)
	}
	if !history[0].Timestamp.Equal(first.Timestamp) || !history[1].Timestamp.Equal(second.Timestamp) {
		t.Errorf("history timestamps = [%v, %v], want [%v, %v]",
			history[0].Timestamp, history[1].Timestamp, first.Timestamp, second.Timestamp)
	}

	var taskID sql.NullInt64
	if err := s.db.QueryRowContext(ctx,
		`SELECT task_id FROM result_history WHERE url = ? ORDER BY id LIMIT 1`, url,
	).Scan(&taskID); err != nil {
		t.Fatalf("query task_id: %v", err)
	}
	if taskID.Valid {
		t.Errorf("SaveResult task_id = %v, want NULL", taskID.Int64)
	}
}

func TestSaveResultUsesNowForZeroTimestamp(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	before := time.Now().UTC()

	if err := s.SaveResult(ctx, historyResult("https://example.com/zero", "v", time.Time{})); err != nil {
		t.Fatalf("SaveResult: %v", err)
	}
	after := time.Now().UTC()

	got, err := s.GetResultByURL(ctx, "https://example.com/zero")
	if err != nil {
		t.Fatalf("GetResultByURL: %v", err)
	}
	if got == nil {
		t.Fatal("GetResultByURL returned nil")
	}
	if got.Timestamp.Before(before) || got.Timestamp.After(after) {
		t.Errorf("timestamp = %v, want within [%v, %v]", got.Timestamp, before, after)
	}
	if got.Timestamp.Location() != time.UTC {
		t.Errorf("timestamp location = %v, want UTC", got.Timestamp.Location())
	}
}

func TestSaveResultHistoryOnlyForSuccessfulNonEmptyResult(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	url := "https://example.com/conditional"
	explicit := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

	failed := historyResult(url, "failed", explicit)
	failed.Errors = []model.FieldError{{Field: "category", Code: "parse_error", Message: "bad"}}
	if err := s.SaveResult(ctx, failed); err != nil {
		t.Fatalf("SaveResult failed result: %v", err)
	}
	history, err := s.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory after failed result: %v", err)
	}
	if len(history) != 0 {
		t.Fatalf("history after failed result = %d rows, want 0", len(history))
	}

	current, err := s.GetResultByURL(ctx, url)
	if err != nil {
		t.Fatalf("GetResultByURL after failed result: %v", err)
	}
	if current == nil {
		t.Fatal("GetResultByURL after failed result returned nil")
	}
	if current.Timestamp.Location() != time.UTC {
		t.Errorf("failed result fallback timestamp location = %v, want UTC", current.Timestamp.Location())
	}
	if current.Timestamp.Equal(explicit) {
		t.Errorf("fallback timestamp = %v, should not use failed result Timestamp", current.Timestamp)
	}

	empty := &model.ScrapeResult{URL: url, Fields: map[string]model.FieldResult{}, Timestamp: explicit}
	if err := s.SaveResult(ctx, empty); err != nil {
		t.Fatalf("SaveResult empty result: %v", err)
	}
	history, err = s.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory after empty result: %v", err)
	}
	if len(history) != 0 {
		t.Fatalf("history after empty result = %d rows, want 0", len(history))
	}

	successful := historyResult(url, "ok", explicit.Add(24*time.Hour))
	if err := s.SaveResult(ctx, successful); err != nil {
		t.Fatalf("SaveResult successful result: %v", err)
	}
	history, err = s.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory after successful result: %v", err)
	}
	if len(history) != 1 {
		t.Fatalf("history after successful result = %d rows, want 1", len(history))
	}

	if err := s.SaveResult(ctx, failed); err != nil {
		t.Fatalf("SaveResult failed result after success: %v", err)
	}
	history, err = s.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory after second failed result: %v", err)
	}
	if len(history) != 1 {
		t.Fatalf("history after second failed result = %d rows, want 1", len(history))
	}
}

func TestLegacyNullMetadataUsesUpdatedAtTimestamp(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	url := "https://example.com/legacy"
	updatedAt := time.Date(2024, 5, 6, 7, 8, 9, 123000000, time.UTC)

	result, err := s.db.ExecContext(ctx, `
		INSERT INTO scrape_results
			(url, domain, fields_json, meta_json, errors_json, is_deleted, created_at, updated_at)
		VALUES (?, ?, ?, NULL, NULL, 0, ?, ?)
	`, url, "example.com", `{"category":{"Name":"category","Value":"legacy","Type":"string"}}`,
		updatedAt.Add(-time.Hour), updatedAt)
	if err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatalf("legacy LastInsertId: %v", err)
	}

	checks := []struct {
		name string
		load func() (*model.ScrapeResult, error)
	}{
		{
			name: "GetResult",
			load: func() (*model.ScrapeResult, error) {
				return s.GetResult(ctx, id)
			},
		},
		{
			name: "GetResultByURL",
			load: func() (*model.ScrapeResult, error) {
				return s.GetResultByURL(ctx, url)
			},
		},
		{
			name: "ListResults",
			load: func() (*model.ScrapeResult, error) {
				results, err := s.ListResults(ctx, 0, 10)
				if err != nil || len(results) == 0 {
					return nil, err
				}
				return results[0], nil
			},
		},
	}
	for _, check := range checks {
		got, err := check.load()
		if err != nil {
			t.Fatalf("%s: %v", check.name, err)
		}
		if got == nil {
			t.Fatalf("%s returned nil", check.name)
		}
		if got.Metadata != (model.ResultMeta{}) {
			t.Errorf("%s metadata = %+v, want zero value", check.name, got.Metadata)
		}
		if len(got.Errors) != 0 {
			t.Errorf("%s errors = %v, want empty", check.name, got.Errors)
		}
		if !got.Timestamp.Equal(updatedAt) {
			t.Errorf("%s timestamp = %v, want updated_at %v", check.name, got.Timestamp, updatedAt)
		}
		if got.Timestamp.Location() != time.UTC {
			t.Errorf("%s timestamp location = %v, want UTC", check.name, got.Timestamp.Location())
		}
	}
}

func TestListHistoryRangesURLPaginationAndTieOrder(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

	rows := []*model.ScrapeResult{
		historyResult("https://example.com/a", "a-at-2h", base.Add(2*time.Hour)),
		historyResult("https://example.com/b", "b-at-1h", base.Add(time.Hour)),
		historyResult("https://example.com/c", "c-at-1h", base.Add(time.Hour)),
		historyResult("https://example.com/a", "a-at-3h", base.Add(3*time.Hour)),
	}
	for _, row := range rows {
		if err := s.SaveResult(ctx, row); err != nil {
			t.Fatalf("SaveResult(%s): %v", row.URL, err)
		}
	}

	all, err := s.ListHistory(ctx, "", time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory all: %v", err)
	}
	wantAll := []string{"a-at-3h", "a-at-2h", "c-at-1h", "b-at-1h"}
	if len(all) != len(wantAll) {
		t.Fatalf("all history length = %d, want %d", len(all), len(wantAll))
	}
	for i, want := range wantAll {
		if got := all[i].Fields["category"].Value; got != want {
			t.Errorf("all[%d] = %v, want %v", i, got, want)
		}
	}

	ranged, err := s.ListHistory(ctx, "", base.Add(time.Hour), base.Add(2*time.Hour), 0, 10)
	if err != nil {
		t.Fatalf("ListHistory range: %v", err)
	}
	wantRange := []string{"c-at-1h", "b-at-1h"}
	if len(ranged) != len(wantRange) {
		t.Fatalf("range history length = %d, want %d", len(ranged), len(wantRange))
	}
	for i, want := range wantRange {
		if got := ranged[i].Fields["category"].Value; got != want {
			t.Errorf("range[%d] = %v, want %v", i, got, want)
		}
	}

	byURL, err := s.ListHistory(ctx, "https://example.com/a", time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory by URL: %v", err)
	}
	if len(byURL) != 2 || byURL[0].Fields["category"].Value != "a-at-3h" || byURL[1].Fields["category"].Value != "a-at-2h" {
		t.Errorf("byURL = %v, want [a-at-3h a-at-2h]", byURL)
	}

	page, err := s.ListHistory(ctx, "", time.Time{}, time.Time{}, 1, 2)
	if err != nil {
		t.Fatalf("ListHistory page: %v", err)
	}
	if len(page) != 2 || page[0].Fields["category"].Value != "a-at-2h" || page[1].Fields["category"].Value != "c-at-1h" {
		t.Errorf("page = %v, want [a-at-2h c-at-1h]", page)
	}
}

func TestSaveResultTaskRollbackIsAtomic(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	url := "https://example.com/atomic"
	base := historyResult(url, "original", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx initial: %v", err)
	}
	resultID, err := saveResult(ctx, tx, base, 42)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("saveResult initial: %v", err)
	}
	if resultID == 0 {
		_ = tx.Rollback()
		t.Fatal("saveResult initial returned id 0")
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit initial: %v", err)
	}

	var storedTaskID sql.NullInt64
	if err := s.db.QueryRowContext(ctx,
		`SELECT task_id FROM result_history WHERE url = ?`, url,
	).Scan(&storedTaskID); err != nil {
		t.Fatalf("query task_id: %v", err)
	}
	if !storedTaskID.Valid || storedTaskID.Int64 != 42 {
		t.Errorf("task_id = %v, want 42", storedTaskID)
	}

	changed := historyResult(url, "changed", base.Timestamp.Add(time.Hour))
	tx, err = s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx changed: %v", err)
	}
	if _, err := saveResult(ctx, tx, changed, 42); err == nil {
		_ = tx.Rollback()
		t.Fatal("saveResult duplicated task_id should fail")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback changed: %v", err)
	}

	current, err := s.GetResultByURL(ctx, url)
	if err != nil {
		t.Fatalf("GetResultByURL after rollback: %v", err)
	}
	if current == nil {
		t.Fatal("GetResultByURL after rollback returned nil")
	}
	if current.Fields["category"].Value != "original" {
		t.Errorf("current value after rollback = %v, want original", current.Fields["category"].Value)
	}
	if !current.Timestamp.Equal(base.Timestamp) {
		t.Errorf("current timestamp after rollback = %v, want %v", current.Timestamp, base.Timestamp)
	}

	history, err := s.ListHistory(ctx, url, time.Time{}, time.Time{}, 0, 10)
	if err != nil {
		t.Fatalf("ListHistory after rollback: %v", err)
	}
	if len(history) != 1 {
		t.Fatalf("history after rollback = %d rows, want 1", len(history))
	}
	if history[0].Fields["category"].Value != "original" {
		t.Errorf("history value after rollback = %v, want original", history[0].Fields["category"].Value)
	}
}
