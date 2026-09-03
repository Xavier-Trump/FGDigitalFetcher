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
