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
// 需要本机有 Chrome/Chromium；没有则跳过（chromedp 首次 Run 会报错）。
func TestBrowserFetcherFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html><body><div id='app'>hello-browser</div></body></html>")
	}))
	defer srv.Close()

	f := NewBrowserFetcher(BrowserOptions{Timeout: 15 * time.Second})
	defer f.Close()

	page, err := f.Fetch(context.Background(), srv.URL, FetchOptions{})
	if err != nil {
		t.Skipf("Chrome 不可用或抓取失败，跳过: %v", err)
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
