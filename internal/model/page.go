// Package model 定义抓取流程中共享的数据模型。
//
// 这些结构在 Crawler 层、Service 层和 Store 层之间传递，
// 是模块间通信的"通用语言"，不隶属于任何一个子包。
package model

import (
	"net/http"
	"time"
)

// Page 是 Fetcher 抓取完成后返回的统一数据容器。
//
// 无论使用 HTTP 直取还是 Headless 浏览器渲染，
// 最终都汇入此结构。下游的 Extractor 和 Pipeline 只与 Page 交互，
// 不需要关心数据来源。
//
// 字段说明：
//   - URL: 实际抓取的 URL（可能经过重定向）
//   - StatusCode: HTTP 状态码
//   - RawHTML: 原始响应体，统一存为 string 供 goquery 解析
//   - Headers: 响应头，用于调试和元信息提取
//   - Cookies: 服务端下发的 Cookie，认证流程中需要回传
//   - ContentType: Content-Type 响应头，用于判断走 HTML 还是 JSON 解析
//   - CapturedAt: 页面归档时刻，仅供本地提取使用，不写入页面 JSON
type Page struct {
	URL         string
	StatusCode  int
	RawHTML     string
	Headers     http.Header
	Cookies     []*http.Cookie
	ContentType string
	RetryCount  int
	CapturedAt  time.Time `json:"-"`
}
