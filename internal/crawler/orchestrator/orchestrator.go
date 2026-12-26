// Package orchestrator 提供抓取流程的编排能力。
//
// Orchestrator 把 Fetcher（抓取页面）、Extractor（提取字段）和
// Pipeline（清洗校验）串成一条完整的流水线，是 Crawler 层的调度中枢。
//
// 核心流程（Execute）：
//
//	validateURL → Match Extractor → 限流（含随机抖动）→ 认证
//	→ 抓取 → 提取 → Pipeline 清洗 → 组装 ScrapeResult
//
// 调用方（Scheduler/测试/手工）只需提供 URL 和字段列表，
// 即可拿到结构化的 ScrapeResult。
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/pipeline"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// ErrNoExtractor 表示没有 Extractor 匹配该 URL。
// 用哨兵错误（sentinel error）便于调用方用 errors.Is 判断。
var ErrNoExtractor = errors.New("no extractor for url")

// Orchestrator 是抓取流程的编排中心。
//
// 它把 Fetcher（拿页面）、Extractor（提字段）和 Pipeline（清洗校验）串成一条流水线：
//
//	validateURL → Match Extractor → 限流 → 认证 → 抓取 → 提取 → Pipeline → 组装结果
//
// Orchestrator 不关心任务从哪来（Scheduler/测试/手工），只负责"给一个 URL
// 和字段列表，返回结构化结果"。
type Orchestrator struct {
	httpFetcher    fetcher.Fetcher // HTTP 直取
	browserFetcher fetcher.Fetcher // 浏览器渲染（可 nil）
	pipeline       *pipeline.Pipeline
}

// New 创建一个 Orchestrator。
//
// httpFetcher 必须非 nil；browserFetcher 可为 nil（例如浏览器初始化失败或仅抓取 HTTP 站点），
// 此时遇到需要浏览器渲染的站点会返回明确错误而不是 panic。
// pipe 可为 nil——传 nil 时跳过 Pipeline 处理（用于纯提取场景或测试）。
func New(httpFetcher fetcher.Fetcher, browserFetcher fetcher.Fetcher, pipe *pipeline.Pipeline) *Orchestrator {
	return &Orchestrator{
		httpFetcher:    httpFetcher,
		browserFetcher: browserFetcher,
		pipeline:       pipe,
	}
}

// Execute 对指定 URL 执行一次完整抓取。
//
// fields 是要提取的语义字段名列表（如 ["price_list","category"]）。
// result 永远非 nil。URL 校验、无匹配 Extractor、限流取消、认证、Fetcher 选择或抓取失败时，
// 返回非 nil error；提取整体失败时返回 nil error，并将错误写入 result.Errors；
// Pipeline 错误也只写入 result.Errors。
func (o *Orchestrator) Execute(ctx context.Context, url string, fields []string) (*model.ScrapeResult, error) {
	options, _ := ctx.Value(traversalKey{}).(model.Traversal)
	if err := options.Validate(url, fields); err != nil {
		return &model.ScrapeResult{URL: url, Timestamp: time.Now()}, err
	}
	if options.Enabled() {
		return o.traverse(ctx, url, fields, options)
	}
	return o.executePage(ctx, url, fields)
}

func (o *Orchestrator) executePage(ctx context.Context, url string, fields []string) (*model.ScrapeResult, error) {
	result := &model.ScrapeResult{
		URL:    url,
		Fields: map[string]model.FieldResult{},
	}

	defer func() { result.Timestamp = time.Now() }()

	// Step 1: URL 基本校验
	if err := validateURL(url); err != nil {
		return result, fmt.Errorf("url rejected: %w", err)
	}

	// Step 2: 路由——找到匹配的 Extractor
	ext := extractor.Match(url)
	if ext == nil {
		return result, fmt.Errorf("%w: %s", ErrNoExtractor, url)
	}

	// Step 3: 站点级限流——每次请求前等待该站点要求的间隔
	if err := o.waitRateLimit(ctx, ext.RateLimit()); err != nil {
		return result, fmt.Errorf("rate limit: %w", err)
	}

	// Step 4: 认证（如需要登录）
	var cookies []*http.Cookie
	if auth := ext.AuthProvider(); auth != nil {
		c, err := auth.GetCookies(ctx)
		if err != nil {
			return result, fmt.Errorf("auth failed: %w", err)
		}
		cookies = c
	}

	// Step 5: 选择 Fetcher 并抓取
	f, err := o.selectFetcher(ext.FetcherType())
	if err != nil {
		return result, err
	}
	fetchStart := time.Now()
	opts := fetcher.FetchOptions{Cookies: cookies}
	if dynamic, ok := ext.(interface{ WaitSelector() string }); ok {
		opts.WaitSelector = dynamic.WaitSelector()
	}
	page, err := f.Fetch(ctx, url, opts)
	result.Metadata.FetchDuration = time.Since(fetchStart)
	result.Metadata.FetcherType = f.Name()
	if err != nil {
		return result, fmt.Errorf("fetch failed: %w", err)
	}

	result.Metadata.RetryCount = page.RetryCount

	capturedAt := time.Now().UTC()
	if archive, ok := ctx.Value(archiveKey{}).(pageArchive); ok {
		if _, err := archive.Save(page, capturedAt); err != nil {
			return result, fmt.Errorf("archive page: %w", err)
		}
	}
	extractPage := *page
	extractPage.CapturedAt = capturedAt
	return o.extract(ctx, ext, &extractPage, fields, result)
}

type archiveKey struct{}
type pageArchive interface {
	Save(*model.Page, time.Time) (string, error)
}

// WithArchive 让本次任务的所有列表页和详情页都在提取前归档。
func WithArchive(ctx context.Context, archive pageArchive) context.Context {
	return context.WithValue(ctx, archiveKey{}, archive)
}

// Replay 仅运行路由、提取和清洗，保留归档时间，不访问网络或任务队列。
func (o *Orchestrator) Replay(ctx context.Context, page *model.Page, fields []string, capturedAt time.Time) (*model.ScrapeResult, error) {
	if page == nil || capturedAt.IsZero() {
		return nil, errors.New("invalid archived page")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ext := extractor.Match(page.URL)
	if ext == nil {
		return nil, ErrNoExtractor
	}
	result := &model.ScrapeResult{URL: page.URL, Timestamp: capturedAt, Metadata: model.ResultMeta{FetcherType: "archive"}}
	extractPage := *page
	extractPage.CapturedAt = capturedAt
	return o.extract(ctx, ext, &extractPage, fields, result)
}

func (o *Orchestrator) extract(ctx context.Context, ext extractor.Extractor, page *model.Page, fields []string, result *model.ScrapeResult) (*model.ScrapeResult, error) {
	// Step 6: 提取字段
	extractStart := time.Now()
	rawFields, err := ext.Extract(page, fields)
	result.Metadata.ExtractDuration = time.Since(extractStart)
	if err != nil {
		// 整体提取失败——记录为整体错误，不丢弃已拿到的页面信息
		result.Errors = append(result.Errors, model.FieldError{
			Code:    "extract_error",
			Message: err.Error(),
		})
		return result, nil
	}

	// Step 7: Pipeline 清洗校验（可跳过——New 传 nil 时）
	if o.pipeline != nil {
		var pipeErrors []model.FieldError
		rawFields, pipeErrors = o.pipeline.Process(ctx, rawFields, page)
		result.Errors = append(result.Errors, pipeErrors...)
	}

	// Step 8: 组装结果
	result.Fields = toFieldResults(rawFields)
	return result, nil
}

// waitRateLimit 在抓取前等待站点要求的请求间隔。
//
// 等待时间 = 基础间隔 × [79%, 199%)，即抖动范围 [-21%, +100%)。
// 固定间隔的请求模式容易被反爬识别，加随机抖动后时序更接近真人。
// 惠农网实测：连续固定间隔访问省份筛选页会触发 503，大抖动可显著降低频率特征。
func (o *Orchestrator) waitRateLimit(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		return nil
	}
	// 抖动因子：[-21%, +100%)，即最终等待为基础间隔的 0.79 ~ 1.99 倍。
	// 整数运算避免浮点误差：factor ∈ [79, 199]。
	factor := 79 + rand.Int63n(121)
	wait := interval * time.Duration(factor) / 100

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// selectFetcher 根据 Extractor 声明的抓取方式选择对应的 Fetcher。
func (o *Orchestrator) selectFetcher(t extractor.FetcherType) (fetcher.Fetcher, error) {
	switch t {
	case extractor.FetcherHTTP:
		return o.httpFetcher, nil
	case extractor.FetcherBrowser:
		if o.browserFetcher == nil {
			return nil, fmt.Errorf("browser fetcher not configured")
		}
		return o.browserFetcher, nil
	default:
		return nil, fmt.Errorf("unknown fetcher type: %d", t)
	}
}

// toFieldResults 把 Extractor 返回的 map[string]any 包装成 FieldResult。
func toFieldResults(fields map[string]any) map[string]model.FieldResult {
	out := make(map[string]model.FieldResult, len(fields))
	for k, v := range fields {
		out[k] = model.FieldResult{
			Name:  k,
			Value: v,
			Type:  inferType(v),
		}
	}
	return out
}

// inferType 根据值类型推断字段类型。
//
// 用类型断言而非 reflect.TypeOf——避免对 nil 值调用 TypeOf 触发 panic。
// nil 会落入 default 返回 "string"（空字段，后续由 Pipeline 标记 missing）。
func inferType(v any) string {
	switch v.(type) {
	case float32, float64:
		return "number"
	case int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr:
		return "number"
	case bool:
		return "bool"
	case string:
		return "string"
	case []string:
		return "array"
	case []map[string]any, []any, map[string]any:
		return "array"
	default:
		return "string"
	}
}
