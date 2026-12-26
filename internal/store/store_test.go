package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// newTestStore 打开一个临时文件数据库。
// 不用 :memory:——modernc 驱动下 SQLite 的连接生命周期与连接池耦合，
// 内存库在连接切换时会丢数据。临时文件隔离每个测试。
func newTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	// 每个测试独立临时文件，避免并行冲突
	dir := t.TempDir()
	s, err := NewSQLite(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// sampleResult 构造一个测试结果。
func sampleResult() *model.ScrapeResult {
	return &model.ScrapeResult{
		URL: "https://www.cnhnb.com/hangqing/lajiao/",
		Fields: map[string]model.FieldResult{
			"price_list": {
				Name:  "price_list",
				Value: []any{map[string]any{"cate_name": "辣椒", "avg_price": 0.8}},
				Type:  "string",
			},
			"category": {
				Name:  "category",
				Value: "辣椒",
				Type:  "string",
			},
		},
		Metadata: model.ResultMeta{
			FetcherType:   "http",
			FetchDuration: 10 * time.Millisecond,
		},
		Timestamp: time.Now(),
	}
}

// TestSaveAndGetByURL 验证保存后能按 URL 查回。
func TestSaveAndGetByURL(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	if err := s.SaveResult(ctx, sampleResult()); err != nil {
		t.Fatalf("SaveResult: %v", err)
	}

	got, err := s.GetResultByURL(ctx, "https://www.cnhnb.com/hangqing/lajiao/")
	if err != nil {
		t.Fatalf("GetResultByURL: %v", err)
	}
	if got == nil {
		t.Fatal("expected result, got nil")
	}
	if got.Fields["category"].Value != "辣椒" {
		t.Errorf("category = %v, want 辣椒", got.Fields["category"].Value)
	}
	if got.Metadata.FetcherType != "http" {
		t.Errorf("fetcher type = %q, want http", got.Metadata.FetcherType)
	}
}

// TestIsDuplicate 验证去重逻辑。
func TestIsDuplicate(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	url := "https://www.cnhnb.com/hangqing/lajiao/"

	// 未保存过 → 不重复
	dup, err := s.IsDuplicate(ctx, url, 24*time.Hour)
	if err != nil {
		t.Fatalf("IsDuplicate: %v", err)
	}
	if dup {
		t.Error("expected not duplicate before save")
	}

	// 保存后 → 重复
	if err := s.SaveResult(ctx, sampleResult()); err != nil {
		t.Fatalf("SaveResult: %v", err)
	}
	dup, err = s.IsDuplicate(ctx, url, 24*time.Hour)
	if err != nil {
		t.Fatalf("IsDuplicate: %v", err)
	}
	if !dup {
		t.Error("expected duplicate after save")
	}
}

// TestTTLExpiresAndResaveRestoresDuplicate 验证 TTL 以最近写入为准。
func TestTTLExpiresAndResaveRestoresDuplicate(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	result := sampleResult()

	if err := s.SaveResult(ctx, result); err != nil {
		t.Fatalf("SaveResult: %v", err)
	}

	expiredAt := time.Now().Add(-48 * time.Hour)
	if _, err := s.db.ExecContext(ctx,
		`UPDATE scrape_results SET created_at = ?, updated_at = ? WHERE url = ?`,
		expiredAt, expiredAt, result.URL,
	); err != nil {
		t.Fatalf("age timestamps: %v", err)
	}

	dup, err := s.IsDuplicate(ctx, result.URL, 24*time.Hour)
	if err != nil {
		t.Fatalf("IsDuplicate after expiry: %v", err)
	}
	if dup {
		t.Fatal("expected expired result not to be duplicate")
	}

	if err := s.SaveResult(ctx, result); err != nil {
		t.Fatalf("SaveResult after expiry: %v", err)
	}
	dup, err = s.IsDuplicate(ctx, result.URL, 24*time.Hour)
	if err != nil {
		t.Fatalf("IsDuplicate after re-save: %v", err)
	}
	if !dup {
		t.Fatal("expected re-saved result to be duplicate again")
	}
}

// TestUpsert 验证同一 URL 二次保存是更新而非报错。
func TestUpsert(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	if err := s.SaveResult(ctx, sampleResult()); err != nil {
		t.Fatalf("first save: %v", err)
	}

	// 修改 category 再保存
	r2 := sampleResult()
	r2.Fields["category"] = model.FieldResult{Name: "category", Value: "线椒", Type: "string"}
	if err := s.SaveResult(ctx, r2); err != nil {
		t.Fatalf("second save: %v", err)
	}

	got, err := s.GetResultByURL(ctx, r2.URL)
	if err != nil {
		t.Fatalf("GetResultByURL: %v", err)
	}
	if got.Fields["category"].Value != "线椒" {
		t.Errorf("category = %v, want 线椒 (updated)", got.Fields["category"].Value)
	}
}

// TestDeleteSoft 验证软删除后查询不到但数据仍在。
func TestDeleteSoft(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	url := "https://www.cnhnb.com/hangqing/lajiao/"

	if err := s.SaveResult(ctx, sampleResult()); err != nil {
		t.Fatalf("SaveResult: %v", err)
	}
	got, err := s.GetResultByURL(ctx, url)
	if err != nil {
		t.Fatalf("GetResultByURL: %v", err)
	}
	if got == nil {
		t.Fatal("expected result before delete")
	}

	if err := s.DeleteResult(ctx, 1); err != nil {
		t.Fatalf("DeleteResult: %v", err)
	}

	// 软删除后查不到
	after, err := s.GetResultByURL(ctx, url)
	if err != nil {
		t.Fatalf("GetResultByURL after delete: %v", err)
	}
	if after != nil {
		t.Error("expected nil after soft delete")
	}
}

// TestDeleteAndSaveResultRetainsID 验证软删除后重存可查且保留原 ID。
func TestDeleteAndSaveResultRetainsID(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	result := sampleResult()

	if err := s.SaveResult(ctx, result); err != nil {
		t.Fatalf("SaveResult: %v", err)
	}
	originalID, err := s.GetResultIDByURL(ctx, result.URL)
	if err != nil {
		t.Fatalf("GetResultIDByURL: %v", err)
	}
	if originalID == 0 {
		t.Fatal("expected non-zero result id")
	}

	if err := s.DeleteResult(ctx, originalID); err != nil {
		t.Fatalf("DeleteResult: %v", err)
	}
	if err := s.SaveResult(ctx, result); err != nil {
		t.Fatalf("SaveResult after delete: %v", err)
	}

	got, err := s.GetResult(ctx, originalID)
	if err != nil {
		t.Fatalf("GetResult after re-save: %v", err)
	}
	if got == nil {
		t.Fatal("expected soft-deleted result to be visible after re-save")
	}
	currentID, err := s.GetResultIDByURL(ctx, result.URL)
	if err != nil {
		t.Fatalf("GetResultIDByURL after re-save: %v", err)
	}
	if currentID != originalID {
		t.Errorf("result id after re-save = %d, want %d", currentID, originalID)
	}
}

// TestListResults 验证分页查询。
func TestListResults(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		r := sampleResult()
		r.URL = "https://example.com/page/" + string(rune('a'+i))
		if err := s.SaveResult(ctx, r); err != nil {
			t.Fatalf("SaveResult %d: %v", i, err)
		}
	}

	list, err := s.ListResults(ctx, 0, 2)
	if err != nil {
		t.Fatalf("ListResults: %v", err)
	}
	if len(list) != 2 {
		t.Errorf("expected 2 results, got %d", len(list))
	}
}

// TestResultListOrdersByUpdatedAtAndIDDesc 验证更新时间优先，同时间按 ID 倒序。
func TestResultListOrdersByUpdatedAtAndIDDesc(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	urls := []string{
		"https://example.com/result/one",
		"https://example.com/result/two",
		"https://example.com/result/three",
		"https://example.com/result/four",
	}
	for _, u := range urls {
		if err := s.SaveResult(ctx, &model.ScrapeResult{URL: u}); err != nil {
			t.Fatalf("SaveResult(%s): %v", u, err)
		}
	}

	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	updatedAt := []time.Time{
		base.Add(3 * time.Hour),
		base,
		base.Add(2 * time.Hour),
		base.Add(2 * time.Hour),
	}
	for i, u := range urls {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE scrape_results SET updated_at = ? WHERE url = ?`,
			updatedAt[i], u,
		); err != nil {
			t.Fatalf("set updated_at(%s): %v", u, err)
		}
	}

	list, err := s.ListResults(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListResults: %v", err)
	}
	want := []string{urls[0], urls[3], urls[2], urls[1]}
	if len(list) != len(want) {
		t.Fatalf("ListResults returned %d rows, want %d", len(list), len(want))
	}
	for i, item := range list {
		if item.URL != want[i] {
			t.Errorf("result[%d] = %q, want %q", i, item.URL, want[i])
		}
	}
}
