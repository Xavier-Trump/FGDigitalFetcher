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

func newBrowserTestFetcher(t *testing.T, waitSelector string) *BrowserFetcher {
	t.Helper()
	browserPath, err := resolveBrowser("")
	if err != nil {
		t.Skipf("本机无可用浏览器，跳过: %v", err)
	}
	f, err := NewBrowserFetcher(BrowserOptions{
		Headless:     true,
		ExecPath:     browserPath,
		WaitSelector: waitSelector,
		Timeout:      15 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewBrowserFetcher: %v", err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return f
}

// TestBrowserFetcherFetch 验证无头浏览器会等待延迟 JavaScript 填充并显示 DOM。
// 请求中的等待选择器会覆盖一个不存在的默认值。
func TestBrowserFetcherFetch(t *testing.T) {
	const wantText = "hello-browser"
	if strings.Contains(browserTestHTML, wantText) {
		t.Fatal("test html 必须在 JavaScript 拼接后才出现预期文本")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(browserTestHTML))
	}))
	defer srv.Close()

	f := newBrowserTestFetcher(t, "#missing-default")

	page, err := f.Fetch(context.Background(), srv.URL, FetchOptions{WaitSelector: "#js-result"})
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

func TestBrowserFetcherCancelAndTimeoutReuse(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	released := false
	releasePage := func() {
		if !released {
			close(release)
			released = true
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hang" {
			close(started)
			<-release
			return
		}
		if r.URL.Path == "/slow" {
			time.Sleep(300 * time.Millisecond)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(browserTestHTML))
	}))
	defer srv.Close()
	defer releasePage()

	f := newBrowserTestFetcher(t, "#js-result")
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() {
		_, err := f.Fetch(firstCtx, srv.URL+"/hang", FetchOptions{Timeout: 5 * time.Second})
		firstDone <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("首次抓取未进入等待")
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if _, err := f.Fetch(canceledCtx, srv.URL+"/never", FetchOptions{}); err == nil {
		t.Fatal("等待互斥时取消应返回错误")
	}
	if time.Since(start) > time.Second {
		t.Fatal("等待互斥时取消未及时返回")
	}

	cancelFirst()
	select {
	case err := <-firstDone:
		if err == nil {
			t.Fatal("取消首次抓取应返回错误")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("取消首次抓取未及时返回")
	}
	releasePage()

	if _, err := f.Fetch(context.Background(), srv.URL+"/slow", FetchOptions{
		Timeout:      100 * time.Millisecond,
		WaitSelector: "#js-result",
	}); err == nil {
		t.Fatal("超时抓取应返回错误")
	}

	page, err := f.Fetch(context.Background(), srv.URL+"/fast", FetchOptions{
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("失败后复用: %v", err)
	}
	if !strings.Contains(page.RawHTML, "hello-browser") {
		t.Fatalf("复用后的 HTML 未包含渲染结果: %q", page.RawHTML)
	}
}
