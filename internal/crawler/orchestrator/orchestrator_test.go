package orchestrator

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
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
	seenPage   *model.Page
}

func (m *mockExtractor) Match(rawURL string) bool             { return rawURL == m.matchURL }
func (m *mockExtractor) FetcherType() extractor.FetcherType   { return m.fetchType }
func (m *mockExtractor) RateLimit() time.Duration             { return m.rateLimit }
func (m *mockExtractor) AuthProvider() extractor.AuthProvider { return nil }
func (m *mockExtractor) Extract(page *model.Page, _ []string) (map[string]any, error) {
	m.seenPage = page
	return m.fields, m.extractErr
}

type recordingArchive struct {
	page       *model.Page
	capturedAt time.Time
}

func (a *recordingArchive) Save(page *model.Page, capturedAt time.Time) (string, error) {
	a.page = page
	a.capturedAt = capturedAt
	return "", nil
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

// TestExecuteRetriesAndRecordsCompletion 验证重试次数和完成时间写回结果。
func TestExecuteRetriesAndRecordsCompletion(t *testing.T) {
	var calls atomic.Int32
	responded := make(chan time.Time, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		responded <- time.Now()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body>ok</body></html>"))
	}))
	defer server.Close()

	ext := &mockExtractor{
		matchURL:  server.URL,
		fetchType: extractor.FetcherHTTP,
		fields:    map[string]any{"title": "ok"},
	}
	extractor.Register(ext)

	httpFetcher := fetcher.NewHTTPFetcher(nil)
	httpFetcher.SetRetryPolicy(1, 0)
	orch := New(httpFetcher, nil, nil)
	result, err := orch.Execute(context.Background(), server.URL, []string{"title"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("request count = %d, want 2", got)
	}
	if result.Metadata.RetryCount != 1 {
		t.Errorf("retry count = %d, want 1", result.Metadata.RetryCount)
	}

	secondResponseAt := <-responded
	if result.Timestamp.IsZero() {
		t.Fatal("completion timestamp is zero")
	}
	if result.Timestamp.Before(secondResponseAt) {
		t.Errorf("completion timestamp %v is before final response %v", result.Timestamp, secondResponseAt)
	}
	if result.Timestamp.After(time.Now()) {
		t.Errorf("completion timestamp %v is in the future", result.Timestamp)
	}
}

// TestExecuteNoExtractor 验证没有匹配 Extractor 时返回 ErrNoExtractor 和非零时间戳。
func TestExecuteNoExtractor(t *testing.T) {
	orch := New(fetcher.NewHTTPFetcher(nil), nil, nil)

	// 未注册任何匹配此 URL 的 extractor
	result, err := orch.Execute(context.Background(), "https://unknown.example.com", []string{"title"})
	if err == nil {
		t.Fatal("expected error for unmatched URL")
	}
	if !errors.Is(err, ErrNoExtractor) {
		t.Errorf("expected ErrNoExtractor, got %v", err)
	}
	if result == nil {
		t.Fatal("result should not be nil")
	}
	if result.Timestamp.IsZero() {
		t.Error("failure timestamp should not be zero")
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

func TestExecutePassesArchiveTimeOnPageCopy(t *testing.T) {
	server := newTestServer(t)
	defer server.Close()
	pageURL := server.URL + "/" + rand.Text()

	ext := &mockExtractor{
		matchURL:  pageURL,
		fetchType: extractor.FetcherHTTP,
		fields:    map[string]any{"title": "ok"},
	}
	extractor.Register(ext)
	archive := &recordingArchive{}
	orch := New(fetcher.NewHTTPFetcher(nil), nil, nil)

	if _, err := orch.Execute(WithArchive(context.Background(), archive), pageURL, []string{"title"}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if archive.page == nil {
		t.Fatal("archive did not receive the fetched page")
	}
	if ext.seenPage == nil {
		t.Fatal("extractor did not receive a page")
	}
	if ext.seenPage == archive.page {
		t.Fatal("extractor received the archived page pointer, want a copy")
	}
	if !ext.seenPage.CapturedAt.Equal(archive.capturedAt) {
		t.Errorf("extractor CapturedAt = %v, want archive time %v", ext.seenPage.CapturedAt, archive.capturedAt)
	}
	if !archive.page.CapturedAt.IsZero() {
		t.Errorf("fetched page CapturedAt = %v, want zero", archive.page.CapturedAt)
	}
}

func TestReplayPassesCaptureTimeOnPageCopy(t *testing.T) {
	replayURL := "https://replay.example.test/" + rand.Text()
	ext := &mockExtractor{
		matchURL: replayURL,
		fields:   map[string]any{"title": "archived"},
	}
	extractor.Register(ext)

	capturedAt := time.Date(2024, 2, 29, 16, 30, 0, 0, time.UTC)
	originalCapturedAt := time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC)
	page := &model.Page{
		URL:        replayURL,
		RawHTML:    "<html></html>",
		CapturedAt: originalCapturedAt,
	}
	orch := New(nil, nil, nil)

	result, err := orch.Replay(context.Background(), page, []string{"title"}, capturedAt)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if ext.seenPage == nil {
		t.Fatal("extractor did not receive a page")
	}
	if ext.seenPage == page {
		t.Fatal("extractor received the replay page pointer, want a copy")
	}
	if !ext.seenPage.CapturedAt.Equal(capturedAt) {
		t.Errorf("extractor CapturedAt = %v, want replay time %v", ext.seenPage.CapturedAt, capturedAt)
	}
	if !page.CapturedAt.Equal(originalCapturedAt) {
		t.Errorf("replay page CapturedAt = %v, want unchanged %v", page.CapturedAt, originalCapturedAt)
	}
	if !result.Timestamp.Equal(capturedAt) {
		t.Errorf("result timestamp = %v, want %v", result.Timestamp, capturedAt)
	}
}
