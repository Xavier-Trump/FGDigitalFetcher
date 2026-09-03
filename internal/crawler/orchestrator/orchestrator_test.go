package orchestrator

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// --- mock Extractor ---

// mockExtractor 是一个可控的 Extractor 实现，用于隔离测试 Orchestrator 流程。
//
// 只匹配 matchURL 指定的 URL——全局注册表被多个测试共享，
// 用精确 URL 匹配避免测试间相互干扰。
type mockExtractor struct {
	matchURL   string
	fetchType  extractor.FetcherType
	rateLimit  time.Duration
	fields     map[string]any
	extractErr error
}

func (m *mockExtractor) Match(rawURL string) bool             { return rawURL == m.matchURL }
func (m *mockExtractor) FetcherType() extractor.FetcherType   { return m.fetchType }
func (m *mockExtractor) RateLimit() time.Duration             { return m.rateLimit }
func (m *mockExtractor) AuthProvider() extractor.AuthProvider { return nil }
func (m *mockExtractor) Extract(_ *model.Page, _ []string) (map[string]any, error) {
	return m.fields, m.extractErr
}

// --- 测试辅助 ---

// newTestServer 起一个返回简单 HTML 的本地 HTTP 服务。
// 每次调用产生独立随机端口，保证 URL 唯一。
func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body><h1>Test</h1></body></html>"))
	}))
}

// --- 测试用例 ---

// TestExecuteHappyPath 验证 Execute 的成功路径：
// URL 校验 → Match → 限流 → 认证 → 抓取 → 提取 → 组装。
func TestExecuteHappyPath(t *testing.T) {
	server := newTestServer(t)
	defer server.Close()

	// 注册只匹配本服务器 URL 的 mock extractor
	ext := &mockExtractor{
		matchURL:  server.URL,
		fetchType: extractor.FetcherHTTP,
		fields: map[string]any{
			"title": "测试标题",
			"count": 42,
		},
	}
	extractor.Register(ext)

	orch := New(fetcher.NewHTTPFetcher(nil), nil, nil)
	result, err := orch.Execute(context.Background(), server.URL, []string{"title", "count"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	// 字段数量和值
	if len(result.Fields) != 2 {
		t.Errorf("expected 2 fields, got %d", len(result.Fields))
	}
	if result.Fields["title"].Value != "测试标题" {
		t.Errorf("title = %v, want 测试标题", result.Fields["title"].Value)
	}
	// 类型推断
	if result.Fields["count"].Type != "number" {
		t.Errorf("count type = %q, want number", result.Fields["count"].Type)
	}
	if result.Fields["title"].Type != "string" {
		t.Errorf("title type = %q, want string", result.Fields["title"].Type)
	}
	// 元信息
	if result.Metadata.FetcherType != "http" {
		t.Errorf("fetcher type = %q, want http", result.Metadata.FetcherType)
	}
	if result.Metadata.FetchDuration <= 0 {
		t.Errorf("fetch duration should be > 0, got %v", result.Metadata.FetchDuration)
	}
}

// TestExecuteNoExtractor 验证没有匹配 Extractor 时返回 ErrNoExtractor。
func TestExecuteNoExtractor(t *testing.T) {
	orch := New(fetcher.NewHTTPFetcher(nil), nil, nil)

	// 未注册任何匹配此 URL 的 extractor
	_, err := orch.Execute(context.Background(), "https://unknown.example.com", []string{"title"})
	if err == nil {
		t.Fatal("expected error for unmatched URL")
	}
	if !errors.Is(err, ErrNoExtractor) {
		t.Errorf("expected ErrNoExtractor, got %v", err)
	}
}

// TestExecuteInvalidURL 验证非法 URL（ftp 协议）被拒绝。
func TestExecuteInvalidURL(t *testing.T) {
	orch := New(fetcher.NewHTTPFetcher(nil), nil, nil)
	_, err := orch.Execute(context.Background(), "ftp://example.com", []string{"title"})
	if err == nil {
		t.Fatal("expected error for ftp URL")
	}
	if errors.Is(err, ErrNoExtractor) {
		t.Errorf("expected scheme error, got ErrNoExtractor")
	}
}

// TestExecuteExtractError 验证提取失败时返回带 Errors 的结果而非裸 error。
func TestExecuteExtractError(t *testing.T) {
	server := newTestServer(t)
	defer server.Close()

	ext := &mockExtractor{
		matchURL:   server.URL,
		fetchType:  extractor.FetcherHTTP,
		fields:     nil,
		extractErr: errors.New("boom"),
	}
	extractor.Register(ext)

	orch := New(fetcher.NewHTTPFetcher(nil), nil, nil)
	result, err := orch.Execute(context.Background(), server.URL, []string{"title"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result == nil {
		t.Fatal("result should not be nil")
	}
	if len(result.Errors) != 1 {
		t.Fatalf("expected 1 error, got %d", len(result.Errors))
	}
	if result.Errors[0].Code != "extract_error" {
		t.Errorf("error code = %q, want extract_error", result.Errors[0].Code)
	}
}
