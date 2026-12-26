// Package fetcher 提供页面抓取的统一抽象。
//
// 当前实现：
//   - HTTPFetcher：基于 net/http 的轻量抓取，适用于服务端渲染页面和 JSON API
//   - BrowserFetcher（chromedp）用于 SPA/JS 渲染页面
package fetcher

import (
	"context"
	"net/http"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// FetchOptions 是单次抓取的可选配置。
type FetchOptions struct {
	Timeout      time.Duration  // 0 沿用抓取器默认超时
	Headers      http.Header    // HTTPFetcher 附加请求头
	Cookies      []*http.Cookie // HTTPFetcher 附加 Cookie
	WaitSelector string         // BrowserFetcher 等待的选择器；非空时覆盖默认值
}

// Fetcher 定义页面抓取器的统一接口。
//
// 抓取器需要实现两个方法：
//   - Fetch：对目标 URL 发起请求，返回 Page
//   - Name：返回抓取器标识，用于日志和 ResultMeta
//
// 调用约定：
//  1. ctx 由调用方控制生命周期，取消 ctx 会中断正在进行的请求
//  2. 每次 Fetch 发起一次抓取，失败时返回错误
//  3. 返回的 Page 中 RawHTML 可能为空（非 2xx 响应或网络错误）
type Fetcher interface {
	Fetch(ctx context.Context, url string, opts FetchOptions) (*model.Page, error)
	Name() string
}
