// Package roujiaosuo 提供肉交所（roujiaosuo.com）商城的 Extractor 实现。
//
// 通过 init() 调用 extractor.Register 自注册，职责分三块：
//   - 商城列表页数据提取：goquery 解析服务端渲染的商品表格
//   - 省份维度：省份名 → 仓库 ID（cangku）映射（provinces.go）
//   - 品种维度：分类名 → catid 映射 + kw 关键词搜索（categories.go）
package roujiaosuo

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func init() {
	extractor.Register(&RoujiaosuoMallExtractor{})
}

// RoujiaosuoMallExtractor 从肉交所商城搜索页提取商品挂牌价。
//
// 数据来源：肉交所商城列表页是服务端渲染的 HTML 表格，
// 商品条目在 ul.meat-list-ul 里，每条含名称/价格/数量/仓库/产地。
//
// URL 结构（仓库地区由 cangku 参数控制）：
//
//	全部:   /mall/search.php?catid=0&chandi=0&cangku=0&minprice=0&maxprice=0
//	按仓:   /mall/search.php?catid=0&chandi=0&cangku=3&minprice=0&maxprice=0   (天津)
//	按仓:   /mall/search.php?catid=0&chandi=0&cangku=21&minprice=0&maxprice=0  (广西)
//	分页:   以上 URL + &page=N
//
// 注意：广西仓库（cangku=21）当前无商品，测试用有货的地区（如天津=3）。
// 价格单位是元/吨，与惠农网的元/斤不同。
//
// 支持的字段：
//   - "item_list" → 商品列表 [{name, price, unit, quantity, warehouse, origin, url, image}]
//   - "total"     → 商品总数（如 357）
//   - "pages"     → 总页数（如 18）
//   - "warehouse" → 当前仓库地区名（从 cangku 映射，未知返回原数字）
//   - "page"      → 当前页码
type RoujiaosuoMallExtractor struct {
	extractor.Base
}

// Match 判断 URL 是否属于肉交所商城搜索页。
// 精确匹配 /mall/search，覆盖所有 cangku（仓库地区）筛选组合。
func (e *RoujiaosuoMallExtractor) Match(rawURL string) bool {
	u, err := parseRoujiaosuoPublicURL(rawURL)
	return err == nil && u.EscapedPath() == "/mall/search.php"
}

const (
	roujiaosuoCanonicalHost = "www.roujiaosuo.com"
	roujiaosuoApexHost      = "roujiaosuo.com"
)

var roujiaosuoProductPathRe = regexp.MustCompile(`^/mall/show/[0-9]+/$`)

// parseRoujiaosuoPublicURL 只接受肉交所公开页面的规范 URL。
func parseRoujiaosuoPublicURL(rawURL string) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, fmt.Errorf("URL 不能为空")
	}
	if strings.ContainsAny(rawURL, "\\\r\n\t") {
		return nil, fmt.Errorf("URL 包含非法字符")
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("解析 URL %q: %w", rawURL, err)
	}
	if !u.IsAbs() || u.Opaque != "" {
		return nil, fmt.Errorf("URL 必须是完整地址")
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return nil, fmt.Errorf("不支持的 URL scheme %q", u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("URL 不允许包含用户信息")
	}
	if u.Port() != "" {
		return nil, fmt.Errorf("URL 不允许指定端口")
	}

	switch strings.ToLower(u.Hostname()) {
	case roujiaosuoCanonicalHost, roujiaosuoApexHost:
		return u, nil
	default:
		return nil, fmt.Errorf("非肉交所域名 %q", u.Host)
	}
}

// NextPage 按页面字段中的总页数和当前页码构造下一页 URL。
func (e *RoujiaosuoMallExtractor) NextPage(rawURL string, fields map[string]model.FieldResult) (string, error) {
	u, err := parseRoujiaosuoPublicURL(rawURL)
	if err != nil {
		return "", err
	}
	if u.EscapedPath() != "/mall/search.php" {
		return "", fmt.Errorf("不是肉交所商城搜索页: %s", u.EscapedPath())
	}

	totalPages, err := roujiaosuoPageCount(fields)
	if err != nil {
		return "", err
	}

	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", fmt.Errorf("解析查询参数: %w", err)
	}
	currentPage := 1
	if rawPage, ok := query["page"]; ok {
		if len(rawPage) != 1 {
			return "", fmt.Errorf("page 参数必须且只能出现一次")
		}
		currentPage, err = strconv.Atoi(strings.TrimSpace(rawPage[0]))
		if err != nil || currentPage < 1 {
			return "", fmt.Errorf("无效页码 %q", rawPage[0])
		}
	}
	if currentPage >= totalPages {
		return "", nil
	}

	query.Set("page", strconv.Itoa(currentPage+1))
	u.RawQuery = query.Encode()
	u.Fragment = ""
	u.RawFragment = ""
	return u.String(), nil
}

func roujiaosuoPageCount(fields map[string]model.FieldResult) (int, error) {
	field, ok := fields["pages"]
	if !ok || field.Value == nil {
		return 0, fmt.Errorf("缺少 pages 字段")
	}

	var pages int
	switch value := field.Value.(type) {
	case int:
		pages = value
	case int64:
		if value > int64(^uint(0)>>1) || value < -int64(^uint(0)>>1)-1 {
			return 0, fmt.Errorf("pages 超出整数范围: %v", value)
		}
		pages = int(value)
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) ||
			value < 0 || value > float64(int(^uint(0)>>1)) {
			return 0, fmt.Errorf("无效 pages 字段: %v", value)
		}
		pages = int(value)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return 0, fmt.Errorf("无效 pages 字段 %q: %w", value, err)
		}
		pages = parsed
	default:
		return 0, fmt.Errorf("无效 pages 字段类型 %T", value)
	}
	if pages < 0 {
		return 0, fmt.Errorf("pages 不能为负数: %d", pages)
	}
	return pages, nil
}

// DetailURL 将同站商品链接解析为规范 URL，并拒绝外域、用户信息及非商品路径。
func (e *RoujiaosuoMallExtractor) DetailURL(baseURL, href string) (string, error) {
	base, err := parseRoujiaosuoPublicURL(baseURL)
	if err != nil {
		return "", fmt.Errorf("无效 baseURL: %w", err)
	}
	href = strings.TrimSpace(href)
	if href == "" {
		return "", fmt.Errorf("商品链接不能为空")
	}
	if strings.ContainsAny(href, "\\\r\n\t") {
		return "", fmt.Errorf("商品链接包含非法字符")
	}

	ref, err := url.Parse(href)
	if err != nil {
		return "", fmt.Errorf("解析商品链接 %q: %w", href, err)
	}
	resolved := base.ResolveReference(ref)
	if _, err := parseRoujiaosuoPublicURL(resolved.String()); err != nil {
		return "", fmt.Errorf("无效商品链接: %w", err)
	}
	if !roujiaosuoProductPathRe.MatchString(resolved.EscapedPath()) {
		return "", fmt.Errorf("不是肉交所商品路径: %s", resolved.EscapedPath())
	}

	resolved.Fragment = ""
	resolved.RawFragment = ""
	return resolved.String(), nil
}

// FetcherType 返回推荐抓取方式。
// 商城列表页是服务端渲染 HTML，HTTP 直取即可。
func (e *RoujiaosuoMallExtractor) FetcherType() extractor.FetcherType {
	return extractor.FetcherHTTP
}

// RateLimit 返回站点请求间隔。
// 肉交所反爬相对宽松，但保持一定间隔避免被封。
// Orchestrator 会加 [-21%, +100%) 随机抖动，实际等待约 2.4s~6s。
func (e *RoujiaosuoMallExtractor) RateLimit() time.Duration {
	return 3 * time.Second
}

// AuthProvider 返回登录认证方式。
// 商城公开可访问，无需登录，返回 nil。
func (e *RoujiaosuoMallExtractor) AuthProvider() extractor.AuthProvider {
	return nil
}

// Extract 从肉交所商城搜索页提取商品挂牌数据。
func (e *RoujiaosuoMallExtractor) Extract(page *model.Page, fields []string) (map[string]any, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page.RawHTML))
	if err != nil {
		return nil, fmt.Errorf("parse html: %w", err)
	}

	// 解析当前 URL 的查询参数（cangku、page）
	u, err := url.Parse(page.URL)
	if err != nil {
		return nil, fmt.Errorf("parse url %s: %w", page.URL, err)
	}
	q := u.Query()
	cangku := q.Get("cangku")
	pageNum := q.Get("page")
	if pageNum == "" {
		pageNum = "1"
	}

	// 提取商品条目
	items := e.extractItems(doc)

	// 提取总数和总页数
	total := extractTotal(doc)
	pages := extractPages(doc)

	result := make(map[string]any, len(fields))
	for _, name := range fields {
		switch name {
		case "item_list":
			result["item_list"] = items
		case "total":
			result["total"] = total
		case "pages":
			result["pages"] = pages
		case "warehouse":
			result["warehouse"] = WarehouseName(cangku)
		case "page":
			if n, err := strconv.Atoi(pageNum); err == nil {
				result["page"] = n
			} else {
				result["page"] = 1
			}
		}
	}
	return result, nil
}

// extractItems 解析商品列表。
func (e *RoujiaosuoMallExtractor) extractItems(doc *goquery.Document) []map[string]any {
	var items []map[string]any
	doc.Find("ul.meat-list-ul > li").Each(func(_ int, sel *goquery.Selection) {
		item := map[string]any{}

		// 名称：p.title
		item["name"] = strings.TrimSpace(sel.Find("p.title").Text())

		// 价格：span.price，如 "16500 元/吨"
		priceText := strings.TrimSpace(sel.Find("span.price").Text())
		price, unit := parsePriceAndUnit(priceText)
		item["price"] = price
		item["unit"] = unit

		// 数量：span.fr 里 "数量：10 吨"
		qtyText := strings.TrimSpace(sel.Find("p:nth-child(3) span.fr").Text())
		item["quantity"] = parseQuantity(qtyText)

		// 仓库和产地：最后一行 p
		lastP := strings.TrimSpace(sel.Find("p:last-child").Text())
		item["warehouse"] = parseWarehouse(lastP)
		origin := strings.TrimSpace(sel.Find("p:last-child span.fr").Text())
		item["origin"] = parseOrigin(origin)

		// 链接和图片
		href, _ := sel.Find("a").Attr("href")
		item["url"] = href
		src, _ := sel.Find("img").Attr("src")
		item["image"] = src

		// 只保留有名称的条目（空列表项跳过）
		if item["name"] != "" {
			items = append(items, item)
		}
	})
	return items
}

// --- 字段解析 ---

var (
	priceRe = regexp.MustCompile(`^([\d.]+)\s*(.*)$`)
	pagesRe = regexp.MustCompile(`/(\d+)\s*页`)
)

// parsePriceAndUnit 解析 "16500 元/吨" → (16500, "元/吨")。
func parsePriceAndUnit(s string) (float64, string) {
	m := priceRe.FindStringSubmatch(s)
	if len(m) < 3 {
		return 0, s
	}
	price, _ := strconv.ParseFloat(m[1], 64)
	return price, strings.TrimSpace(m[2])
}

// parseQuantity 解析 "数量：10 吨" → "10 吨"。
func parseQuantity(s string) string {
	s = strings.TrimPrefix(s, "数量：")
	s = strings.TrimPrefix(s, "数量:")
	return strings.TrimSpace(s)
}

// parseWarehouse 从 "仓库：天津 产地：中国" 提取 "天津"。
func parseWarehouse(s string) string {
	// 移除产地部分
	if idx := strings.Index(s, "产地"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimPrefix(s, "仓库：")
	s = strings.TrimPrefix(s, "仓库:")
	return strings.TrimSpace(s)
}

// parseOrigin 从 "产地：中国" 提取 "中国"。
func parseOrigin(s string) string {
	s = strings.TrimPrefix(s, "产地：")
	s = strings.TrimPrefix(s, "产地:")
	return strings.TrimSpace(s)
}

// extractTotal 从 "共搜到357条数据" 提取总数。
func extractTotal(doc *goquery.Document) int {
	text := doc.Find("p.oreder-search-shuju span").First().Text()
	n, _ := strconv.Atoi(strings.TrimSpace(text))
	return n
}

// extractPages 从 "共357条/18页" 提取总页数。
func extractPages(doc *goquery.Document) int {
	text := doc.Find("cite").First().Text() // 如 "共357条/18页"
	// 匹配 "/N页"
	m := pagesRe.FindStringSubmatch(text)
	if len(m) < 2 {
		return 1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}
