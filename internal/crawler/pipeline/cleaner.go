package pipeline

import (
	"strings"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// CleanerStep 清洗字段值：
//   - 字符串去首尾空白
//   - 全角空格转半角
//   - 连续空白压缩为单个空格
type CleanerStep struct{}

// Name 返回步骤名，用于日志和调试。
func (s *CleanerStep) Name() string {
	return "cleaner"
}

// Process 清洗字符串字段：去首尾空白、全角空格转半角、压缩连续空白。
func (s *CleanerStep) Process(fields map[string]any, _ *model.Page) (map[string]any, []model.FieldError) {
	for k, v := range fields {
		if str, ok := v.(string); ok {
			fields[k] = cleanString(str)
		}
	}
	return fields, nil
}

// cleanString 去除首尾空白、压缩连续空白。
func cleanString(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\u3000", " ")    // 全角空格 → 半角
	return strings.Join(strings.Fields(s), " ") // 压缩连续空白
}
