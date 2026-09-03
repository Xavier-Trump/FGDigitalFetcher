package fetcher

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// HTTPFetcher 使用标准库 net/http 进行页面抓取。
//
// 适用场景：
//   - 服务端渲染（SSR）的 HTML 页面
//   - 返回 JSON 的 REST API 接口
//
// 不适用于需要 JavaScript 执行的 SPA 页面（需 BrowserFetcher）。
//
// 并发安全：HTTPFetcher 的 *http.Client 是并发安全的，
// 多个 goroutine 可同时调用 Fetch。
type HTTPFetcher struct {
	client *http.Client // 底层 HTTP 客户端，可注入自定义 Transport 或超时
}

// NewHTTPFetcher 创建一个 HTTPFetcher 实例。
//
// 如果传入 nil，则使用默认配置：30 秒全局超时作为兜底保护。
// 单个请求的超时可通过 FetchOptions.Timeout 进一步控制。
func NewHTTPFetcher(client *http.Client) *HTTPFetcher {
	if client == nil {
		client = &http.Client{
			Timeout: 30 * time.Second,
		}
	}
	return &HTTPFetcher{client: client}
}

// Name 返回抓取器标识。
// 用于 ResultMeta.FetcherType 和日志，值为 "http"。
func (f *HTTPFetcher) Name() string {
	return "http"
}

// Fetch 对目标 URL 发起 GET 请求，返回包含响应内容的 Page 结构。
//
// 执行流程：
//  1. 构造 GET 请求，绑定传入的 context
//  2. 设置 User-Agent（默认 Fetcher/1.0，可通过 FetchOptions.Headers 覆盖）
//  3. 注入 Cookie（来自 FetchOptions.Cookies）
//  4. 如果 FetchOptions.Timeout > 0，创建子 context 控制超时
//  5. 发送请求并记录耗时
//  6. 读取响应体，上限 10MB 防止 OOM
//  7. 通过"再读 1 字节"判断是否真的超过 10MB 上限
//  8. 组装 Page 返回
//
// 错误处理：
//   - 网络错误：返回 "fetch <url>: <err>"
//   - 读取错误：返回 "read body: <err>"
//   - 超限：返回 "response body exceeds 10MB limit"
func (f *HTTPFetcher) Fetch(ctx context.Context, url string, opts FetchOptions) (*model.Page, error) {
	// 构造 GET 请求
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	// 设置自定义请求头
	if opts.Headers != nil {
		for key, values := range opts.Headers {
			for _, v := range values {
				req.Header.Add(key, v)
			}
		}
	}

	// 设置默认 User-Agent，防止被目标站点当作爬虫拒绝
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Fetcher/1.0")
	}

	// 注入 Cookie
	for _, c := range opts.Cookies {
		req.AddCookie(c)
	}

	// 按需创建超时子 context，cancel 必须调用防止 goroutine 泄漏
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
		req = req.WithContext(ctx)
	}

	// 发起请求，记录耗时供 ResultMeta 使用
	start := time.Now()
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", url, err)
	}
	defer resp.Body.Close()

	// 读取响应体，限制 10MB 防止 OOM
	lr := io.LimitReader(resp.Body, 10*1024*1024)
	body, err := io.ReadAll(lr)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	// 二次确认是否超出 10MB 上限
	// LimitReader 返回 EOF 可能是"到上限"也可能是"真的结束了"，
	// 再读 1 字节来区分：读到东西说明确实超出
	var extra [1]byte
	n, _ := resp.Body.Read(extra[:])
	if n > 0 {
		return nil, fmt.Errorf("response body exceeds 10MB limit")
	}

	_ = start // 保留，后续 ResultMeta.FetchDuration 中使用

	// 组装 Page 返回
	return &model.Page{
		URL:         url,
		StatusCode:  resp.StatusCode,
		RawHTML:     string(body),
		Headers:     resp.Header,
		Cookies:     resp.Cookies(),
		ContentType: resp.Header.Get("Content-Type"),
	}, nil
}
