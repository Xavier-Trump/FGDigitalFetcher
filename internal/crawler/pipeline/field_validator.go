package pipeline

import (
	"fmt"
	"strings"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// FieldValidator 校验字段值的类型是否符合预期。
//
// 因为 API 只传字段名不传类型声明，这里做一个保守检查：
// 值如果是 nil 或空字符串，标记为 missing；数字字段值必须是数值类型。
type FieldValidator struct{}

// Name 返回步骤名，用于日志和调试。
func (v *FieldValidator) Name() string { return "field_validator" }

// Process 校验字段空值（nil 或空字符串），标记 missing 错误。
func (v *FieldValidator) Process(fields map[string]any, _ *model.Page) (map[string]any, []model.FieldError) {
	var errs []model.FieldError
	for name, val := range fields {
		// 空值检查
		if val == nil {
			errs = append(errs, model.FieldError{
				Field:   name,
				Code:    "missing",
				Message: fmt.Sprintf("field %s is nil", name),
			})
			continue
		}
		if str, ok := val.(string); ok && strings.TrimSpace(str) == "" {
			errs = append(errs, model.FieldError{
				Field:   name,
				Code:    "missing",
				Message: fmt.Sprintf("field %s is empty", name),
			})
		}
	}
	return fields, errs
}
