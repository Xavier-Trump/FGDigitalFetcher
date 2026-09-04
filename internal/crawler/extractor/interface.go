// Package extractor 提供站点级数据提取的抽象。
//
// 核心概念：
//   - Extractor：每个目标网站对应一个实现，通过 init() 自注册到全局注册表
//   - Registry：Register 注册、Match 按 URL 路由到对应的提取器
//   - Base：嵌入到站点实现中的公共工具方法（ParseNumber、StripTags 等）
//
// 新增站点流程：在 sites/ 下新建文件，实现 Extractor 接口并 init() 注册，
// 无需改动本包任何代码。
package extractor

import (
	"context"
	"net/http"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// FetcherType 表示站点推荐的抓取方式。
type FetcherType int

const (
	FetcherHTTP    FetcherType = iota // 普通 HTTP 抓取（net/http）
	FetcherBrowser                    // Headless 浏览器抓取（chromedp）
)

// AuthProvider 提供站点登录认证。
//
// 实现方自己负责管理 cookie 生命周期：
//   - GetCookies 内部判断是否过期、是否需要重新登录
//   - Invalidate 强制失效，下次 GetCookies 重新认证
type AuthProvider interface {
	GetCookies(ctx context.Context) ([]*http.Cookie, error)
	Invalidate()
}

// Extractor 是站点级数据提取器的统一接口。
//
// 每个目标网站对应一个 Extractor 实现，放在 sites/ 目录下。
// 通过 init() 调用 Register 完成自注册，新增站点零侵入。
//
// 调用约定：
//  1. Match 先判断 URL 是否由此提取器负责
//  2. 调用方根据 FetcherType 选择对应的 Fetcher
//  3. Extract 接收语义字段名列表，返回提取到的 key-value
//  4. RateLimit 告知调用方该站点的请求间隔
//  5. 如需要登录，AuthProvider 返回非 nil
type Extractor interface {
	// Match 判断此提取器是否负责该 URL。
	// 典型实现：url.Host == "www.example.com" 或正则匹配域名。
	Match(rawURL string) bool

	// FetcherType 返回该站点的推荐抓取方式
	FetcherType() FetcherType

	// Extract 执行字段提取。
	// fields 是 API 传入的语义字段名列表（如 ["title","price"]），
	// Extractor 内部维护字段名到 CSS 选择器的映射。
	Extract(page *model.Page, field []string) (map[string]any, error)

	// RateLimit 返回该站点的请求间隔。
	// Orchestrator 在每次请求前等待此时长。
	RateLimit() time.Duration

	// AuthProvider 返回登录认证方式。
	// 不需要登录的站点返回 nil。
	AuthProvider() AuthProvider
}

// SiteNamer 是站点提取器可选实现的「站点标识」能力。
//
// 驱动层（CLI / Scheduler）用它做 --site 筛选和日志，不参与核心提取流程。
// 命名约定为小写站点名，如 "cnhnb"、"roujiaosuo"。
type SiteNamer interface {
	Name() string
}

// ProvinceURLBuilder 是站点可选实现的「按省份构造抓取 URL」能力。
//
// 并非所有站点都按省份维度组织数据，因此它独立于核心 Extractor 接口；
// 实现了该接口的站点，驱动层可用类型断言探测并按省遍历（爬全国）。
type ProvinceURLBuilder interface {
	// ProvinceURL 返回该省份对应的抓取 URL。
	// province 是省份规范短名（如 "广西"）；站点不覆盖该省份时返回 ok=false。
	ProvinceURL(province string) (url string, ok bool)

	// Provinces 返回该站点支持遍历的省份短名列表。
	// 它是「爬全国各省」的遍历来源——每张站点映射表天然就是该站的覆盖范围。
	Provinces() []string
}

// CategoryURLBuilder 是站点可选实现的「按中文品种名构造 URL」能力。
//
// 是否支持取决于该站点的品类 ID 能否离线获得：惠农网品类的 cateId 内嵌在
// 页面里可静态提取，肉交所的商品分类 catid 是 JS 动态加载、离线不可得，
// 因此只有前者实现本接口。
type CategoryURLBuilder interface {
	// BuildURL 构造抓取 URL。category 是中文品种名（大类或子类），
	// province 是省份短名，空串表示全国/不限。
	BuildURL(category, province string) (url string, err error)

	// SearchCategories 按子串模糊匹配品种名，返回命中的规范名列表。
	// 用于「中文搜索品种」：用户输入「椒」可命中 辣椒/朝天椒/彩椒 等。
	SearchCategories(query string) []string

	// AllCategories 返回该站点收录的全部品种名（排序后）。
	// 与 SearchCategories 不同：即使空查询也返回完整列表，供前端品种选择器使用。
	AllCategories() []string
}
