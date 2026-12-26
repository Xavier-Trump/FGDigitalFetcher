package fetcher

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const browserTestHTML = `<!doctype html>
<html><body>
<div id="js-result" style="display:none"></div>
<script>
setTimeout(function () {
  var el = document.getElementById("js-result");
  el.textContent = ["hello", "browser"].join("-");
  el.style.display = "block";
}, 300);
</script>
</body></html>`

// TestBrowserFetcherFetch 验证无头浏览器会等待延迟 JavaScript 填充并显示 DOM。
// 需要本机有 Edge/Chrome；resolveBrowser 找不到浏览器时跳过，其余初始化错误直接失败。
func TestBrowserFetcherFetch(t *testing.T) {
	const wantText = "hello-browser"
	if strings.Contains(browserTestHTML, wantText) {
		t.Fatal("test html 必须在 JavaScript 拼接后才出现预期文本")
	}

	browserPath, err := resolveBrowser("")
	if err != nil {
		t.Skipf("本机无可用浏览器，跳过: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(browserTestHTML))
	}))
	defer srv.Close()

	f, err := NewBrowserFetcher(BrowserOptions{
		Headless:     true,
		ExecPath:     browserPath,
		WaitSelector: "#js-result",
		Timeout:      15 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewBrowserFetcher: %v", err)
	}
	defer f.Close()

	page, err := f.Fetch(context.Background(), srv.URL, FetchOptions{})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if page == nil {
		t.Fatal("page is nil")
	}
	if !strings.Contains(page.RawHTML, wantText) {
		t.Errorf("渲染后 HTML 未包含期望内容，got %q", page.RawHTML)
	}
	if !strings.Contains(page.RawHTML, `id="js-result"`) || !strings.Contains(page.RawHTML, "display: block") {
		t.Errorf("渲染后 HTML 未包含 JavaScript 显示的 DOM 元素，got %q", page.RawHTML)
	}
	if page.ContentType != "text/html" {
		t.Errorf("content type = %q, want text/html", page.ContentType)
	}
	if f.Name() != "browser" {
		t.Errorf("name = %q, want browser", f.Name())
	}
}
