package extractor

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

const (
	quotesHost       = "quotes.toscrape.com"
	quotesScrollPath = "/scroll"
)

func init() {
	Register(&QuotesExtractor{})
}

// QuotesExtractor 从 quotes.toscrape.com 的动态滚动练习页提取名言。
type QuotesExtractor struct {
	Base
}

// Match 仅匹配该公开练习页的 HTTPS 规范地址，路径可带尾斜杠。
func (e *QuotesExtractor) Match(rawURL string) bool {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || strings.ContainsAny(rawURL, "\\\r\n\t") {
		return false
	}

	u, err := url.Parse(rawURL)
	if err != nil || !u.IsAbs() || u.Opaque != "" {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Port() != "" {
		return false
	}
	if !strings.EqualFold(u.Host, quotesHost) {
		return false
	}
	if u.RawQuery != "" || u.ForceQuery {
		return false
	}
	return u.EscapedPath() == quotesScrollPath || u.EscapedPath() == quotesScrollPath+"/"
}

// FetcherType 返回浏览器渲染抓取方式。
func (e *QuotesExtractor) FetcherType() FetcherType {
	return FetcherBrowser
}

// WaitSelector 返回动态名言列表渲染完成的等待选择器。
func (e *QuotesExtractor) WaitSelector() string {
	return ".quotes .quote .text"
}

// RateLimit 返回站点请求间隔。
func (e *QuotesExtractor) RateLimit() time.Duration {
	return time.Second
}

// AuthProvider 返回 nil，因为该练习页无需登录。
func (e *QuotesExtractor) AuthProvider() AuthProvider {
	return nil
}

// Extract 提取 "quotes" 和 "count" 字段。
//
// "quotes" 是 []map[string]any，每条包含 text、author、tags。
// "count" 是提取到的名言数量。
func (e *QuotesExtractor) Extract(page *model.Page, fields []string) (map[string]any, error) {
	if page == nil {
		return nil, fmt.Errorf("page is nil")
	}

	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page.RawHTML))
	if err != nil {
		return nil, fmt.Errorf("parse html: %w", err)
	}

	containers := doc.Find(".quotes > .quote")
	if containers.Length() == 0 {
		return nil, fmt.Errorf("quotes are not rendered or empty")
	}

	quotes := make([]map[string]any, 0, containers.Length())
	var itemErr error
	containers.EachWithBreak(func(i int, container *goquery.Selection) bool {
		text := strings.TrimSpace(container.Find("span.text").First().Text())
		author := strings.TrimSpace(container.Find("small.author").First().Text())
		if text == "" || author == "" {
			itemErr = fmt.Errorf("quote %d is incomplete: text or author is empty", i)
			return false
		}

		tags := make([]string, 0)
		container.Find("div.tags a.tag").Each(func(_ int, tag *goquery.Selection) {
			value := strings.TrimSpace(tag.Text())
			if value != "" {
				tags = append(tags, value)
			}
		})
		quotes = append(quotes, map[string]any{
			"text":   text,
			"author": author,
			"tags":   tags,
		})
		return true
	})
	if itemErr != nil {
		return nil, itemErr
	}
	if len(quotes) == 0 {
		return nil, fmt.Errorf("quotes are empty")
	}

	result := make(map[string]any, len(fields))
	for _, field := range fields {
		switch field {
		case "quotes":
			result["quotes"] = quotes
		case "count":
			result["count"] = len(quotes)
		}
	}
	return result, nil
}
