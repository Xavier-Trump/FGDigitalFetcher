package fetcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

const (
	defaultMaxRetries   = 2
	defaultRetryDelay   = 2 * time.Second
	maxRetryDelay       = 30 * time.Second
	maxResponseBodySize = 10 * 1024 * 1024
)

var errResponseBodyTooLarge = errors.New("response body exceeds 10MB limit")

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
	client         *http.Client // 底层 HTTP 客户端，可注入自定义 Transport 或超时
	maxRetries     int          // 首次请求失败后最多重试的次数，0 表示禁用重试
	retryBaseDelay time.Duration
}

// NewHTTPFetcher 创建一个 HTTPFetcher 实例。
//
// 如果传入 nil，则使用默认配置：30 秒全局超时作为兜底保护。
// 单个请求的超时可通过 FetchOptions.Timeout 进一步控制。
// 默认对临时网络错误及 408/429/500/502/503/504 重试 2 次，首次退避 2 秒。
func NewHTTPFetcher(client *http.Client) *HTTPFetcher {
	if client == nil {
		client = &http.Client{
			Timeout: 30 * time.Second,
		}
	}
	return &HTTPFetcher{
		client:         client,
		maxRetries:     defaultMaxRetries,
		retryBaseDelay: defaultRetryDelay,
	}
}

// SetRetryPolicy 设置失败后的最大重试次数和指数退避的起始延迟。
//
// maxRetries 为 0（或负数）时禁用重试；baseDelay 为负数时按 0 处理。
// 该方法只应在启动阶段、并发调用 Fetch 之前配置一次。
func (f *HTTPFetcher) SetRetryPolicy(maxRetries int, baseDelay time.Duration) {
	if maxRetries < 0 {
		maxRetries = 0
	}
	if baseDelay < 0 {
		baseDelay = 0
	}
	f.maxRetries = maxRetries
	f.retryBaseDelay = baseDelay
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
//  4. 如果 FetchOptions.Timeout > 0，创建子 context 控制整个抓取的总超时
//  5. 发送请求；临时网络错误及 408/429/500/502/503/504 按策略重试
//  6. 重试等待采用指数退避，且不短于响应中的 Retry-After
//  7. 读取成功响应体，上限 10MB 防止 OOM
//  8. 通过"再读 1 字节"判断是否真的超过 10MB 上限
//  9. 组装 Page 返回，并记录实际重试次数
//
// 错误处理：
//   - 网络错误：返回 "fetch <url>: <err>"
//   - 非 2xx 状态：不重试的状态立即报错；可重试状态在次数耗尽后报错
//   - 读取错误：返回 "read body: <err>"
//   - 超限：返回 "response body exceeds 10MB limit"
func (f *HTTPFetcher) Fetch(ctx context.Context, url string, opts FetchOptions) (*model.Page, error) {
	// 按需创建超时子 context，cancel 必须调用防止 goroutine 泄漏
	if opts.Timeout <= 0 {
		opts.Timeout = f.client.Timeout
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	// 构造 GET 请求
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	// 设置自定义请求头
	if opts.Headers != nil {
		for key, values := range opts.Headers {
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
	}

	// 设置默认 User-Agent，防止被目标站点当作爬虫拒绝
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Fetcher/1.0")
	}

	// 注入 Cookie
	for _, cookie := range opts.Cookies {
		req.AddCookie(cookie)
	}

	maxRetries := f.maxRetries
	baseDelay := f.retryBaseDelay
	retryCount := 0

	for {
		outcome := f.fetchAttempt(ctx, req, url)
		if outcome.page != nil {
			outcome.page.RetryCount = retryCount
			return outcome.page, nil
		}

		if ctx.Err() != nil {
			return nil, fmt.Errorf("fetch %s: %w", url, ctx.Err())
		}
		if !outcome.retryable || retryCount >= maxRetries {
			return nil, outcome.err
		}

		delay := retryDelay(baseDelay, retryCount, outcome.retryAfter)
		if delay > maxRetryDelay {
			return nil, outcome.err
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return nil, outcome.err
		}
		if err := waitForRetry(ctx, delay); err != nil {
			return nil, fmt.Errorf("fetch %s: %w", url, err)
		}
		retryCount++
	}
}

type fetchAttemptOutcome struct {
	page       *model.Page
	err        error
	retryable  bool
	retryAfter time.Duration
}

func (f *HTTPFetcher) fetchAttempt(ctx context.Context, req *http.Request, url string) fetchAttemptOutcome {
	resp, err := f.client.Do(req.Clone(ctx))
	if err != nil {
		return fetchAttemptOutcome{
			err:       fmt.Errorf("fetch %s: %w", url, err),
			retryable: isTransientTransportError(err),
		}
	}
	defer resp.Body.Close()

	if isRetryableStatus(resp.StatusCode) {
		return fetchAttemptOutcome{
			err:        fmt.Errorf("fetch %s: unexpected HTTP status %s", url, resp.Status),
			retryable:  true,
			retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
		}
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fetchAttemptOutcome{
			err: fmt.Errorf("fetch %s: unexpected HTTP status %s", url, resp.Status),
		}
	}

	body, err := readLimitedBody(resp.Body)
	if err != nil {
		return fetchAttemptOutcome{
			err:       err,
			retryable: isTransientTransportError(err),
		}
	}

	return fetchAttemptOutcome{
		page: &model.Page{
			URL:         url,
			StatusCode:  resp.StatusCode,
			RawHTML:     string(body),
			Headers:     resp.Header,
			Cookies:     resp.Cookies(),
			ContentType: resp.Header.Get("Content-Type"),
		},
	}
}

func readLimitedBody(body io.Reader) ([]byte, error) {
	limited := io.LimitReader(body, maxResponseBodySize)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	// LimitReader 返回 EOF 可能是"到上限"也可能是"真的结束了"，
	// 再从原响应体读 1 字节来区分。
	var extra [1]byte
	n, readErr := body.Read(extra[:])
	if n > 0 {
		return nil, errResponseBodyTooLarge
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return nil, fmt.Errorf("read body: %w", readErr)
	}
	return data, nil
}

func isRetryableStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func isTransientTransportError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary()) {
		return true
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return !dnsErr.IsNotFound
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}

	return errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ETIMEDOUT)
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}

	seconds, err := strconv.ParseInt(value, 10, 64)
	if err == nil {
		if seconds <= 0 {
			return 0
		}
		if seconds > int64(maxRetryDelay/time.Second) {
			return maxRetryDelay + time.Second
		}
		return time.Duration(seconds) * time.Second
	}
	if errors.Is(err, strconv.ErrRange) {
		return maxRetryDelay + time.Second
	}

	retryAt, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	delay := retryAt.Sub(now)
	if delay < 0 {
		return 0
	}
	return delay
}

func retryDelay(baseDelay time.Duration, retryCount int, retryAfter time.Duration) time.Duration {
	return max(retryAfter, exponentialRetryDelay(baseDelay, retryCount))
}

func exponentialRetryDelay(baseDelay time.Duration, retryCount int) time.Duration {
	if baseDelay <= 0 {
		return 0
	}
	if baseDelay > maxRetryDelay {
		return baseDelay
	}

	delay := baseDelay
	for i := 0; i < retryCount; i++ {
		if delay > maxRetryDelay/2 {
			return maxRetryDelay + time.Second
		}
		delay *= 2
	}
	return delay
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay <= 0 {
		return nil
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
