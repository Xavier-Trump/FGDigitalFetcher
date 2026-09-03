package pipeline

import (
	"strings"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// NormalizerStep 归一化字符串字段的格式。
//
// 当前实现：
//   - 价格字段：货币符号统一为 "元"（如 "$99.9" → "99.9 元"）
type NormalizerStep struct{}

// Name 返回步骤名，用于日志和调试。
func (s *NormalizerStep) Name() string { return "normalizer" }

// Process 归一化字段格式：价格字段的货币符号统一为"元"。
func (s *NormalizerStep) Process(fields map[string]any, _ *model.Page) (map[string]any, []model.FieldError) {
	for name, val := range fields {
		str, ok := val.(string)
		if !ok {
			continue
		}
		if strings.Contains(strings.ToLower(name), "price") {
			fields[name] = normalizeCurrency(str)
		}
	}
	return fields, nil
}

// normalizeCurrency 把货币符号统一为 "元"。
func normalizeCurrency(s string) string {
	s = strings.TrimSpace(s)
	for _, sym := range []string{"$", "￥", "¥"} {
		if strings.HasPrefix(s, sym) {
			return strings.TrimSpace(s[len(sym):]) + " 元"
		}
	}
	return s
}
