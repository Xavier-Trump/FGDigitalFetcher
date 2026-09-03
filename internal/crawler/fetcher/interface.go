// Package fetcher 提供页面抓取的统一抽象。
//
// 当前实现：
//   - HTTPFetcher：基于 net/http 的轻量抓取，适用于服务端渲染页面和 JSON API
//   - 预留：BrowserFetcher（chromedp）用于 SPA/JS 渲染页面
//   - 预留：CachedFetcher 装饰器，用于先查缓存后抓取
package fetcher

import (
	"context"
	"net/http"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// FetchOptions 是单次抓取的可选配置。
//
// 使用值类型而非指针——调用方不传即为零值，语义清晰：
//   - Timeout == 0 表示不设超时（由 context 控制）
//   - Headers == nil 表示不附加额外请求头
//   - Cookies == nil 表示不携带 Cookie
type FetchOptions struct {
	Timeout time.Duration  // 单次请求超时，0 = 不限制
	Headers http.Header    // 附加的 HTTP 请求头
	Cookies []*http.Cookie // 请求携带的 Cookie
}

// Fetcher 定义页面抓取器的统一接口。
//
// 所有抓取器实现（HTTP、Browser、Cached）只需实现两个方法：
//   - Fetch：对目标 URL 发起请求，返回 Page
//   - Name：返回抓取器标识，用于日志和 ResultMeta
//
// 调用约定：
//  1. ctx 由调用方控制生命周期，取消 ctx 会中断正在进行的请求
//  2. Fetch 不负责重试——重试逻辑在 Orchestrator 层统一处理
//  3. 返回的 Page 中 RawHTML 可能为空（非 2xx 响应或网络错误）
type Fetcher interface {
	Fetch(ctx context.Context, url string, opts FetchOptions) (*model.Page, error)
	Name() string
}
