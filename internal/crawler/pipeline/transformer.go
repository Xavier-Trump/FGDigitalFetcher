package pipeline

import (
	"fmt"
	"strings"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// TransformerStep 把字符串类型的数值字段转换为数字。
//
// 惠农网 Extractor 已经返回 float64，这个 Step 主要处理
// 其他站点可能返回的 "1,280" 或 "$99.9" 这类字符串数字。
// 规则：字段名含 price/count/amount/num 的字符串，尝试转 float64。
type TransformerStep struct{}

// Name 返回步骤名，用于日志和调试。
func (s *TransformerStep) Name() string { return "transformer" }

// Process 把名称含 price/count 等关键词的字符串字段转换为 float64。
func (s *TransformerStep) Process(fields map[string]any, _ *model.Page) (map[string]any, []model.FieldError) {
	var errs []model.FieldError
	for name, val := range fields {
		str, ok := val.(string)
		if !ok || !isNumericField(name) {
			continue
		}
		num, err := parseNumber(str)
		if err != nil {
			errs = append(errs, model.FieldError{
				Field:   name,
				Code:    "parse_error",
				Message: fmt.Sprintf("field %s: cannot parse %q as number", name, str),
			})
			continue
		}
		fields[name] = num
	}
	return fields, errs
}

// isNumericField 判断字段名是否暗示数值。
func isNumericField(name string) bool {
	lower := strings.ToLower(name)
	for _, kw := range []string{"price", "count", "amount", "num", "weight", "qty"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// parseNumber 解析字符串数字：支持 "1,280"、"99.9"、"0.5元"。
func parseNumber(s string) (float64, error) {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, ",", "")
	for _, prefix := range []string{"RMB", "￥", "¥", "$"} {
		s = strings.TrimPrefix(s, prefix)
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	var n float64
	if _, err := fmt.Sscanf(s, "%f", &n); err != nil {
		return 0, err
	}
	return n, nil
}
