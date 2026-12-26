// Package task 提供抓取任务的展开逻辑。
//
// 把语义化的抓取请求（站点 + 省份 + 品种）展开成具体的 URL 列表，
// 供 CLI（cmd/fetcher）和 Service 层（cmd/fetcherd）共用，避免两处重复。
package task

import (
	"strings"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// Expand 把语义化抓取请求展开成 URL 列表。
//
// 站点遍历通过 extractor.All() + 可选接口完成，新增站点无需改这里：
//   - 实现了 ProvinceURLBuilder 的站点 → 按省份遍历（默认品种）
//   - 实现了 CategoryURLBuilder 的站点 → 按中文品种/分类或关键词构造
func Expand(req model.CrawlRequest) []string {
	var urls []string
	for _, ext := range extractor.All() {
		if !siteMatches(req.Site, ext) {
			continue
		}

		// 品种维度：优先用 CategoryURLBuilder 构造
		if req.Category != "" {
			cb, ok := ext.(extractor.CategoryURLBuilder)
			if !ok {
				continue
			}
			if req.AllProv {
				pb, ok := ext.(extractor.ProvinceURLBuilder)
				if !ok {
					continue
				}
				for _, p := range pb.Provinces() {
					if u, err := cb.BuildURL(req.Category, p); err == nil {
						urls = append(urls, u)
					}
				}
			} else if u, err := cb.BuildURL(req.Category, req.Province); err == nil {
				urls = append(urls, u)
			}
			continue
		}

		// 省份维度：默认品种
		pb, ok := ext.(extractor.ProvinceURLBuilder)
		if !ok {
			continue
		}
		if req.AllProv {
			for _, p := range pb.Provinces() {
				if u, ok := pb.ProvinceURL(p); ok {
					urls = append(urls, u)
				}
			}
		} else if req.Province != "" {
			if u, ok := pb.ProvinceURL(req.Province); ok {
				urls = append(urls, u)
			}
		}
	}
	return urls
}

// siteMatches 判断 extractor 是否属于 site 筛选范围。
func siteMatches(site string, ext extractor.Extractor) bool {
	if site == "" || site == "all" {
		return true
	}
	if n, ok := ext.(extractor.SiteNamer); ok {
		return n.Name() == site
	}
	return false
}

// DefaultFields 根据 URL 返回该站点的默认提取字段。
func DefaultFields(url string) []string {
	if strings.HasPrefix(url, "https://quotes.toscrape.com/scroll") {
		return []string{"quotes", "count"}
	}
	if strings.Contains(url, "roujiaosuo.com/mall/show/") {
		return []string{"detail"}
	}
	if strings.Contains(url, "cnhnb.com") {
		return []string{"category", "avg_price", "price_list", "date"}
	}
	if strings.Contains(url, "roujiaosuo.com") {
		return []string{"item_list", "total", "pages", "warehouse", "page"}
	}
	return []string{"price_list", "avg_price", "item_list"}
}

// SiteKey 从 URL 提取站点标识，用于站点级限流错峰。
func SiteKey(url string) string {
	switch {
	case strings.HasPrefix(url, "https://quotes.toscrape.com/scroll"):
		return "quotes"
	case strings.Contains(url, "cnhnb"):
		return "cnhnb"
	case strings.Contains(url, "roujiaosuo"):
		return "roujiaosuo"
	default:
		return "other"
	}
}
