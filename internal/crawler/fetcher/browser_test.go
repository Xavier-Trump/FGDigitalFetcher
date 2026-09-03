package fetcher

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestBrowserFetcherFetch 验证浏览器抓取能拿到渲染后的 HTML。
// 需要本机有 Edge/Chrome；没有则跳过。
func TestBrowserFetcherFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html><body><div id='app'>hello-browser</div></body></html>")
	}))
	defer srv.Close()

	f, err := NewBrowserFetcher(BrowserOptions{Timeout: 15 * time.Second})
	if err != nil {
		t.Skipf("本机无可用浏览器，跳过: %v", err)
	}
	defer f.Close()

	page, err := f.Fetch(context.Background(), srv.URL, FetchOptions{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if !strings.Contains(page.RawHTML, "hello-browser") {
		t.Errorf("渲染后 HTML 未包含期望内容，got %q", page.RawHTML)
	}
	if page.ContentType != "text/html" {
		t.Errorf("content type = %q, want text/html", page.ContentType)
	}
	if f.Name() != "browser" {
		t.Errorf("name = %q, want browser", f.Name())
	}
}
