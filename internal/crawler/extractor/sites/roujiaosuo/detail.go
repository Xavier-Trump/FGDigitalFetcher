package roujiaosuo

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func init() {
	extractor.Register(&RoujiaosuoDetailExtractor{})
}

// RoujiaosuoDetailExtractor 从肉交所商品详情页提取商品自身信息。
type RoujiaosuoDetailExtractor struct {
	extractor.Base
}

var (
	detailPriceRe     = regexp.MustCompile(`(?:价格|单价)?\s*[:：]?\s*([0-9]+(?:\.[0-9]+)?)\s*(元\s*/\s*[^\s，,；;（）()]+)`)
	detailQuantityRe  = regexp.MustCompile(`(?:库存|数量)\s*[:：]?\s*([0-9]+(?:\.[0-9]+)?)\s*([^\s，,；;（）()]+)`)
	detailWarehouseRe = regexp.MustCompile(`(?:仓库位置|仓库)\s*[:：]\s*([^\s（()]+)`)
	detailOriginRe    = regexp.MustCompile(`(?:产地国家|产地)\s*[:：]\s*([^\s，,；;（()]+)`)
	detailPlaceholder = regexp.MustCompile(`\s*[（(]\s*--\s*[）)]\s*$`)
	detailAttributeRe = regexp.MustCompile(`^([^:：]{1,16})\s*[:：]\s*(.+)$`)
)

var roujiaosuoDetailAttributeKeys = map[string]string{
	"产地国家": "origin",
	"产地":   "origin",
	"仓库位置": "warehouse",
	"仓库":   "warehouse",
	"规格":   "specification",
	"包装":   "packaging",
	"包装方式": "packaging",
	"储存条件": "storage",
	"存储条件": "storage",
	"贮存条件": "storage",
	"保质期":  "shelf_life",
	"等级":   "grade",
	"产品等级": "grade",
}

// Match 只匹配肉交所本站的合法商品详情路径。
func (e *RoujiaosuoDetailExtractor) Match(rawURL string) bool {
	u, err := parseRoujiaosuoPublicURL(rawURL)
	return err == nil && roujiaosuoProductPathRe.MatchString(u.EscapedPath())
}

// FetcherType 返回推荐抓取方式。
func (e *RoujiaosuoDetailExtractor) FetcherType() extractor.FetcherType {
	return extractor.FetcherHTTP
}

// RateLimit 返回站点请求间隔。
func (e *RoujiaosuoDetailExtractor) RateLimit() time.Duration {
	return 3 * time.Second
}

// AuthProvider 返回登录认证方式。商品详情页公开可访问。
func (e *RoujiaosuoDetailExtractor) AuthProvider() extractor.AuthProvider {
	return nil
}

// Extract 从商品详情页提取 detail 字段。
func (e *RoujiaosuoDetailExtractor) Extract(page *model.Page, fields []string) (map[string]any, error) {
	if page == nil {
		return nil, fmt.Errorf("page 不能为空")
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page.RawHTML))
	if err != nil {
		return nil, fmt.Errorf("parse html: %w", err)
	}

	result := make(map[string]any, len(fields))
	for _, name := range fields {
		if name != "detail" {
			continue
		}
		detail, err := extractRoujiaosuoDetail(doc)
		if err != nil {
			return nil, err
		}
		result["detail"] = detail
	}
	return result, nil
}

func extractRoujiaosuoDetail(doc *goquery.Document) (map[string]any, error) {
	title := normalizeDetailText(doc.Find("div.product-show span.title.ft26").First().Text())
	if title == "" {
		return nil, fmt.Errorf("商品详情页缺少标题")
	}

	detail := map[string]any{"title": title}
	summary := doc.Find("div.product-show li.relative").Has("span.pro-price").First()
	summaryText := normalizeDetailText(summary.Text())

	if price, unit, ok := parseRoujiaosuoDetailPrice(summary, summaryText); ok {
		detail["price"] = price
		detail["unit"] = unit
	}
	if match := detailQuantityRe.FindStringSubmatch(summaryText); len(match) == 3 {
		detail["quantity"] = match[1] + " " + match[2]
	}
	if match := detailWarehouseRe.FindStringSubmatch(summaryText); len(match) == 2 {
		if value := cleanDetailValue(match[1]); value != "" {
			detail["warehouse"] = value
		}
	}

	doc.Find("div.new-con-text table td, div.new-con-text table th").Each(func(_ int, cell *goquery.Selection) {
		text := normalizeDetailText(cell.Text())
		match := detailAttributeRe.FindStringSubmatch(text)
		if len(match) != 3 {
			return
		}
		key, ok := roujiaosuoDetailAttributeKeys[strings.TrimSpace(match[1])]
		if !ok {
			return
		}
		value := cleanDetailValue(match[2])
		if value != "" {
			setRoujiaosuoDetailAttribute(detail, key, value)
		}
	})

	if _, ok := detail["origin"]; !ok {
		if match := detailOriginRe.FindStringSubmatch(summaryText); len(match) == 2 {
			if value := cleanDetailValue(match[1]); value != "" {
				detail["origin"] = value
			}
		}
	}
	return detail, nil
}

func parseRoujiaosuoDetailPrice(summary *goquery.Selection, summaryText string) (float64, string, bool) {
	label := summary.Find("span.pro-price").First()
	if label.Length() > 0 {
		valueText := normalizeDetailText(label.NextAllFiltered("span").First().Text())
		if price, unit, ok := parseDetailPriceMatch(valueText); ok {
			return price, unit, true
		}
	}
	return parseDetailPriceMatch(summaryText)
}

func parseDetailPriceMatch(text string) (float64, string, bool) {
	match := detailPriceRe.FindStringSubmatch(text)
	if len(match) != 3 {
		return 0, "", false
	}
	price, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, "", false
	}
	unit := strings.Join(strings.Fields(match[2]), "")
	if unit == "" {
		return 0, "", false
	}
	return price, unit, true
}

func setRoujiaosuoDetailAttribute(detail map[string]any, key, value string) {
	if key == "specification" || key == "packaging" {
		if existing, ok := detail[key].(string); ok && existing != "" && existing != value {
			detail[key] = existing + "；" + value
			return
		}
	}
	detail[key] = value
}

func normalizeDetailText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func cleanDetailValue(s string) string {
	s = normalizeDetailText(s)
	s = detailPlaceholder.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}
