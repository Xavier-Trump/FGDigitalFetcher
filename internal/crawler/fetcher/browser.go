package fetcher

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// BrowserFetcher 使用 chromedp 驱动 Headless Chrome 抓取需要 JS 渲染的页面（SPA）。
//
// 与 HTTPFetcher 实现同一个 Fetcher 接口，Orchestrator 通过 Extractor 声明的
// FetcherType 选择它，下游 Extractor/Pipeline 无需感知差异。
//
// 生命周期：NewBrowserFetcher 时创建（但延迟启动）Chrome 进程并复用，
// 避免每次抓取都冷启动的秒级开销；用完调用 Close 释放。
type BrowserFetcher struct {
	mu            sync.Mutex     // chromedp 同一浏览器 context 不能并发 Run，串行化
	browserCtx    context.Context // 浏览器上下文（附着 Chrome 连接）
	browserCancel context.CancelFunc
	allocCancel   context.CancelFunc
	waitSelector  string        // 渲染完成判定：等待该选择器可见；空则等 body 就绪
	timeout       time.Duration // 单次抓取超时
	userDataDir   string        // 独立浏览器 profile 目录，Close 时清理
}

// BrowserOptions 是 BrowserFetcher 的配置。
type BrowserOptions struct {
	Headless     bool          // 无头模式（默认 true）
	ExecPath     string        // 浏览器可执行文件路径，空则自动探测（Windows 上常用 Edge/Chrome 显式指定）
	WaitSelector string        // 渲染完成判定：等待该选择器可见；空则等 body 就绪
	Timeout      time.Duration // 单次抓取超时，0 用默认 30s
}

// NewBrowserFetcher 创建一个 BrowserFetcher。
//
// Chrome 进程延迟到首次 Fetch 才真正启动，因此本函数不会因未装 Chrome 而报错。
func NewBrowserFetcher(opts BrowserOptions) *BrowserFetcher {
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}

	// 独立 user-data-dir，避免与本机已运行的 Edge/Chrome 抢默认 profile 导致启动失败
	userDataDir, _ := os.MkdirTemp("", "fetcher-browser-*")

	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.UserAgent("Fetcher/1.0"),
		chromedp.UserDataDir(userDataDir),
	)
	if opts.ExecPath != "" {
		allocOpts = append(allocOpts, chromedp.ExecPath(opts.ExecPath))
	}
	if opts.Headless {
		// 新版 Chrome/Edge 已移除旧 --headless，需显式用 --headless=new
		allocOpts = append(allocOpts, chromedp.Flag("headless", "new"))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), allocOpts...)
	browserCtx, browserCancel := chromedp.NewContext(allocCtx)

	return &BrowserFetcher{
		browserCtx:    browserCtx,
		browserCancel: browserCancel,
		allocCancel:   allocCancel,
		waitSelector:  opts.WaitSelector,
		timeout:       opts.Timeout,
		userDataDir:   userDataDir,
	}
}

// Name 返回抓取器标识 "browser"。
func (f *BrowserFetcher) Name() string { return "browser" }

// Fetch 用浏览器加载 URL 并返回渲染后的页面。
//
// 渲染完成判定：WaitSelector 非空则等它可见，否则等 body 就绪。
// 单次超时取 opts.Timeout 与构造时的默认值中的有效者；调用方 ctx 取消会中断抓取。
func (f *BrowserFetcher) Fetch(ctx context.Context, url string, opts FetchOptions) (*model.Page, error) {
	timeout := f.timeout
	if opts.Timeout > 0 {
		timeout = opts.Timeout
	}

	// 从浏览器上下文派生带超时的 runCtx，并把调用方的取消也接进来
	runCtx, cancel := context.WithTimeout(f.browserCtx, timeout)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()

	actions := []chromedp.Action{chromedp.Navigate(url)}
	if f.waitSelector != "" {
		actions = append(actions, chromedp.WaitVisible(f.waitSelector, chromedp.ByQuery))
	} else {
		actions = append(actions, chromedp.WaitReady("body", chromedp.ByQuery))
	}
	var html string
	actions = append(actions, chromedp.OuterHTML("html", &html, chromedp.ByQuery))

	// chromedp 同一浏览器 context 不能并发 Run，串行化
	f.mu.Lock()
	err := chromedp.Run(runCtx, actions...)
	f.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("browser fetch %s: %w", url, err)
	}

	// chromedp 拿不到 HTTP 状态码，统一按 200 近似；真正的内容校验交给 Pipeline
	return &model.Page{
		URL:         url,
		StatusCode:  http.StatusOK,
		RawHTML:     html,
		ContentType: "text/html",
	}, nil
}

// Close 关闭浏览器并释放资源。
func (f *BrowserFetcher) Close() error {
	f.browserCancel()
	f.allocCancel()
	if f.userDataDir != "" {
		_ = os.RemoveAll(f.userDataDir)
	}
	return nil
}
