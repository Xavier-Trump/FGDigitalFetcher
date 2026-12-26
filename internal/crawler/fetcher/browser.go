package fetcher

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/chromedp/chromedp"
)

// BrowserFetcher 使用 chromedp 驱动浏览器抓取需要 JS 渲染的页面（SPA）。
//
// 与 HTTPFetcher 实现同一个 Fetcher 接口，Orchestrator 通过 Extractor 声明的
// FetcherType 选择它，下游 Extractor/Pipeline 无需感知差异。
//
// 实现要点：chromedp 自带的 ExecAllocator 依赖「浏览器把 DevTools 地址打到 stdout」，
// 但 Edge 在 Windows 上不这么干（父进程秒退、不打印、也不写 DevToolsActivePort 文件），
// 导致 "chrome failed to start"。因此这里改为手动启动浏览器 + 轮询 /json/version
// 拿到 WebSocket 地址，再用 chromedp.NewRemoteAllocator 连接，Edge/Chrome 通用。
type BrowserFetcher struct {
	fetchSem      chan struct{}   // 单槽信号量：串行抓取，等待时可响应取消
	browserCtx    context.Context // 浏览器上下文（附着远端连接）
	browserCancel context.CancelFunc
	allocCancel   context.CancelFunc
	cmd           *exec.Cmd     // 浏览器进程，Close 时杀掉
	job           *jobObject    // Windows Job Object：整棵进程树随 Close 一起被杀
	userDataDir   string        // 独立 profile 目录，Close 时清理
	waitSelector  string        // 渲染完成判定：等待该选择器可见；空则等 body 就绪
	timeout       time.Duration // 单次抓取超时
}

// BrowserOptions 是 BrowserFetcher 的配置。
type BrowserOptions struct {
	Headless     bool          // 无头模式（config.Default() 默认 true；BrowserOptions 零值为 false）
	ExecPath     string        // 浏览器可执行文件路径，空则自动探测 Edge/Chrome
	WaitSelector string        // 渲染完成判定：等待该选择器可见；空则等 body 就绪
	Timeout      time.Duration // 单次抓取超时，0 用默认 30s
}

// NewBrowserFetcher 创建并启动一个浏览器实例，复用进程避免每次抓取冷启动。
// 找不到可用浏览器、或 DevTools 就绪超时时返回错误。
func NewBrowserFetcher(opts BrowserOptions) (*BrowserFetcher, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}

	execPath, err := resolveBrowser(opts.ExecPath)
	if err != nil {
		return nil, err
	}

	port, err := freePort()
	if err != nil {
		return nil, fmt.Errorf("分配调试端口: %w", err)
	}

	userDataDir, err := os.MkdirTemp("", "fetcher-browser-*")
	if err != nil {
		return nil, fmt.Errorf("创建浏览器 profile 目录: %w", err)
	}

	args := []string{
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		fmt.Sprintf("--remote-debugging-port=%d", port),
		fmt.Sprintf("--user-data-dir=%s", userDataDir),
	}
	if opts.Headless {
		args = append([]string{"--headless=new"}, args...)
	}
	args = append(args, "about:blank")

	job, err := newJobObject()
	if err != nil {
		os.RemoveAll(userDataDir)
		return nil, err
	}

	cmd := exec.Command(execPath, args...)
	if err := cmd.Start(); err != nil {
		job.close()
		os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("启动浏览器失败: %w", err)
	}
	// 立刻挂进 Job：Edge 的初始进程会秒退并派生子进程，挂进 Job 后子进程都归 Job 管
	_ = job.assign(cmd.Process.Pid)

	wsURL, err := waitForDevTools(port, opts.Timeout)
	if err != nil {
		job.close()
		os.RemoveAll(userDataDir)
		return nil, err
	}

	allocCtx, allocCancel := chromedp.NewRemoteAllocator(context.Background(), wsURL)
	browserCtx, browserCancel := chromedp.NewContext(allocCtx)

	f := &BrowserFetcher{
		fetchSem:      make(chan struct{}, 1),
		browserCtx:    browserCtx,
		browserCancel: browserCancel,
		allocCancel:   allocCancel,
		cmd:           cmd,
		job:           job,
		userDataDir:   userDataDir,
		waitSelector:  opts.WaitSelector,
		timeout:       opts.Timeout,
	}
	initTimer := time.AfterFunc(opts.Timeout, browserCancel)
	err = chromedp.Run(browserCtx)
	if !initTimer.Stop() && err == nil {
		err = fmt.Errorf("初始化浏览器上下文超时（%v）", opts.Timeout)
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("初始化浏览器上下文: %w", err)
	}
	return f, nil
}

// Name 返回抓取器标识 "browser"。
func (f *BrowserFetcher) Name() string { return "browser" }

// Fetch 用浏览器加载 URL 并返回渲染后的页面。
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

	select {
	case f.fetchSem <- struct{}{}:
		defer func() { <-f.fetchSem }()
	case <-runCtx.Done():
		return nil, fmt.Errorf("browser fetch %s: %w", url, runCtx.Err())
	}

	tabCtx, tabCancel := chromedp.NewContext(runCtx)
	defer tabCancel()

	selector := opts.WaitSelector
	if selector == "" {
		selector = f.waitSelector
	}
	actions := []chromedp.Action{chromedp.Navigate(url)}
	if selector != "" {
		actions = append(actions, chromedp.WaitVisible(selector, chromedp.ByQuery))
	} else {
		actions = append(actions, chromedp.WaitReady("body", chromedp.ByQuery))
	}
	var html string
	actions = append(actions, chromedp.OuterHTML("html", &html, chromedp.ByQuery))

	err := chromedp.Run(tabCtx, actions...)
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

// Close 关闭浏览器、释放进程与临时目录。
func (f *BrowserFetcher) Close() error {
	f.browserCancel()
	f.allocCancel()
	// Windows：关闭 Job 句柄触发 KILL_ON_JOB_CLOSE，杀掉整棵进程树（含孤儿子进程）
	if f.job != nil {
		f.job.close()
	}
	// 非 Windows 兜底：杀父进程
	if f.cmd != nil && f.cmd.Process != nil {
		_ = f.cmd.Process.Kill()
	}
	// 进程终止是异步的，文件句柄可能尚未释放，重试删除 user-data-dir
	if f.userDataDir != "" {
		for i := 0; i < 10; i++ {
			if err := os.RemoveAll(f.userDataDir); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return nil
}

// resolveBrowser 返回浏览器可执行文件路径：优先用显式指定的 execPath，
// 否则按平台探测常见 Edge/Chrome 安装位置，最后用 PATH 查找。
func resolveBrowser(execPath string) (string, error) {
	if execPath != "" {
		if _, err := os.Stat(execPath); err != nil {
			return "", fmt.Errorf("浏览器路径 %q 不可用: %w", execPath, err)
		}
		return execPath, nil
	}

	var paths []string
	switch runtime.GOOS {
	case "windows":
		paths = []string{
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		}
		if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
			paths = append(paths, filepath.Join(lad, "Google", "Chrome", "Application", "chrome.exe"))
		}
	case "darwin":
		paths = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}

	for _, name := range []string{"msedge", "microsoft-edge", "google-chrome", "chromium", "chromium-browser", "chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("未找到可用的浏览器（Edge/Chrome），请在配置里用 exec_path 显式指定")
}

// freePort 分配一个本机空闲的 TCP 端口。
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// waitForDevTools 轮询 http://127.0.0.1:<port>/json/version 直到拿到 WebSocket 地址。
func waitForDevTools(port int, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/json/version", port)
	client := &http.Client{Timeout: 2 * time.Second}

	for time.Now().Before(deadline) {
		resp, err := client.Get(endpoint)
		if err == nil {
			var v struct {
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&v)
			resp.Body.Close()
			if v.WebSocketDebuggerURL != "" {
				return v.WebSocketDebuggerURL, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", fmt.Errorf("等待浏览器 DevTools 就绪超时（%v）", timeout)
}
