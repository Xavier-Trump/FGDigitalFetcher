package model

import "time"

// ScrapeResult 是 Orchestrator 完成一次抓取的输出。
// 无论成功、部分成功还是失败，都会组装成一个 ScrapeResult 返回。
type ScrapeResult struct {
	URL       string                 // 目标 URL
	Fields    map[string]FieldResult // 字段名 → 提取结果
	Metadata  ResultMeta             // 抓取元信息（耗时、类型等）
	Errors    []FieldError           // 字段级错误，不影响其他字段
	Timestamp time.Time              // 抓取完成时间
}

// FieldResult 是一个字段的提取结果。
type FieldResult struct {
	Name  string // 字段名
	Value any    // 实际值（string/float64/bool 等）
	Type  string // "string" | "number" | "bool" | "date" | "html"
	Raw   string // 原始提取文本（调试用）
}

// FieldError 描述一个字段级错误。
type FieldError struct {
	Field   string // 哪个字段出错，"" 表示整体错误
	Code    string // "missing" | "type_mismatch" | "parse_error" | "content_invalid"
	Message string // 人类可读描述
}

// ResultMeta 记录本次抓取的元信息，用于调试和监控。
type ResultMeta struct {
	PagesFetched    int           `json:"PagesFetched,omitempty"`
	DetailsFetched  int           `json:"DetailsFetched,omitempty"`
	FetcherType     string        // "http" | "browser"
	FetchDuration   time.Duration // 抓取耗时
	ExtractDuration time.Duration // 提取耗时
	RetryCount      int           // 重试次数
	Cached          bool          // 是否命中缓存
}
