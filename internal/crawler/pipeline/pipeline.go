// Package pipeline 提供数据清洗和校验的管线。
//
// 把提取后的原始字段按顺序经过多个 Step 处理，产出质量可控的数据。
// 每个 Step 只做一件事，可插拔组合；字段错误不阻断管线，
// 累积为 FieldError 由调用方统一处理。
//
// 内置步骤（见 DefaultPipeline）：
//
//	Cleaner → ContentValidator → FieldValidator → Transformer → Normalizer
//
// 使用方式：
//
//	pipe := pipeline.DefaultPipeline()
//	cleaned, errs := pipe.Process(ctx, rawFields, page)
package pipeline

import (
	"context"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// Step 是管线中的一个处理步骤。
//
// 实现约定：
//   - Process 返回的 fields 是清洗后的字段（可以修改值、增删键）
//   - 返回的 errors 追加到最终结果的 Errors，不阻断管线继续执行
//   - 管线按注册顺序依次调用每个 Step
type Step interface {
	// Name 返回步骤名，用于日志和调试
	Name() string

	// Process 处理字段，返回处理后的字段和发现的错误
	Process(fields map[string]any, page *model.Page) (map[string]any, []model.FieldError)
}

// Pipeline 是一组有序的 Step
type Pipeline struct {
	steps []Step
}

// New 创建一个 Pipeline
func New(steps ...Step) *Pipeline {
	return &Pipeline{steps: steps}
}

// DefaultPipeline 返回开箱即用的默认管线：
// 清洗 → 内容校验 → 字段校验 → 类型转换 → 归一化。
func DefaultPipeline() *Pipeline {
	return New(
		&CleanerStep{},
		&ContentValidator{MinHTMLSize: 100},
		&FieldValidator{},
		&TransformerStep{},
		&NormalizerStep{},
	)
}

// Process 按顺序执行所有 Step。
//
// ctx 供未来支持可取消的 Step 使用（当前所有内置 Step 都是纯函数）。
func (p *Pipeline) Process(ctx context.Context, fields map[string]any, page *model.Page) (map[string]any, []model.FieldError) {
	var errs []model.FieldError
	for _, step := range p.steps {
		var stepErrs []model.FieldError
		fields, stepErrs = step.Process(fields, page)
		errs = append(errs, stepErrs...)
	}
	return fields, errs
}
