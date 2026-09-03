package extractor

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Base 提供站点提取器常用的公共方法。
//
// 每个站点 Extractor 通过嵌入 Base 来继承这些方法：
//
//	type ExampleExtractor struct {
//	    extractor.Base
//	}
//
// 方法列表：
//   - ParseNumber：提取字符串中的数字→float64（也适用于价格）
//   - ParseDate：解析常见格式的日期字符串
//   - TrimSpace：去首尾空白和全角空格
//   - StripTags：剥离 HTML 标签
type Base struct{}

// 预编译的正则，避免每次调用重复编译
var (
	numberRe     = regexp.MustCompile(`[\d,.]+`)
	tagStripRe   = regexp.MustCompile(`<[^>]*>`)
	multiSpaceRe = regexp.MustCompile(`\s+`)
)

// ParseNumber 从字符串中提取数字部分并转换为 float64。
//
// 适用于价格、重量、数量等任何包含数字的字段。
// 只取字符串中第一个数字片段，多组数字不会互相干扰。
//
// 示例：ParseNumber("¥1,280")        → 1280.0
//
//	ParseNumber("$99.99")          → 99.99
//	ParseNumber("重量：3.5kg")      → 3.5
func (Base) ParseNumber(s string) float64 {
	match := numberRe.FindString(s)
	if match == "" {
		return 0
	}
	match = strings.ReplaceAll(match, ",", "")
	v, _ := strconv.ParseFloat(match, 64)
	return v
}

// ParseDate 尝试按常见格式解析日期字符串，返回 time.Time。
//
// 支持的格式：
//   - "2006-01-02"
//   - "2006/01/02"
//   - "2006年01月02日"
//
// 解析失败返回零值 time.Time。
func (Base) ParseDate(s string) time.Time {
	formats := []string{
		"2006-01-02",
		"2006/01/02",
		"2006年01月02日",
	}
	for _, f := range formats {
		if t, err := time.Parse(f, strings.TrimSpace(s)); err == nil {
			return t
		}
	}
	return time.Time{}
}

// TrimSpace 去除字符串首尾的空白字符和全角空格。
func (Base) TrimSpace(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "　") // 全角空格
	return s
}

// StripTags 去除 HTML 标签，保留纯文本。
// 多个连续空白会压缩为一个空格。
func (Base) StripTags(html string) string {
	s := tagStripRe.ReplaceAllString(html, " ")
	s = multiSpaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}
