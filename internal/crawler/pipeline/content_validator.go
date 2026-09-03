package pipeline

import (
	"fmt"
	"strings"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// ContentValidator 检查抓取到的内容质量。
//
// 防止以下情况污染数据：
//   - 响应体过小（可能是反爬拦截页或错误页）
//   - 命中屏蔽关键词（如 "Internal Server Error"）
type ContentValidator struct {
	MinHTMLSize   int      // 有效 HTML 最小字节数，低于此值视为无效
	BlockPatterns []string // 内容中不应出现的关键词
}

// Name 返回步骤名，用于日志和调试。
func (v *ContentValidator) Name() string { return "content_validator" }

// Process 检查响应内容质量，标记 content_invalid 错误但不阻断管线。
func (v *ContentValidator) Process(fields map[string]any, page *model.Page) (map[string]any, []model.FieldError) {
	if page == nil {
		return fields, nil
	}
	var errs []model.FieldError

	// 响应体过小
	if v.MinHTMLSize > 0 && len(page.RawHTML) > 0 && len(page.RawHTML) < v.MinHTMLSize {
		errs = append(errs, model.FieldError{
			Code:    "content_invalid",
			Message: fmt.Sprintf("html body too small (%d bytes), likely an error page", len(page.RawHTML)),
		})
	}

	// 命中屏蔽关键词
	for _, pattern := range v.BlockPatterns {
		if page.RawHTML != "" && strings.Contains(page.RawHTML, pattern) {
			errs = append(errs, model.FieldError{
				Code:    "content_invalid",
				Message: fmt.Sprintf("response contains blocked pattern: %q", pattern),
			})
		}
	}

	return fields, errs
}
