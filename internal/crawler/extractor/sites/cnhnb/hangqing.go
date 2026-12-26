// Package cnhnb 提供惠农网（cnhnb.com）行情页的 Extractor 实现。
//
// 通过 init() 调用 extractor.Register 自注册，职责分三块：
//   - 行情页数据提取：从 Nuxt2 SSR 的 window.__NUXT__ 还原 JSON
//   - 省份维度：省份名 → 惠农网地区 ID 映射（provinces.go）
//   - 品种维度：品种中文名 → 品类 ID 映射（categories.go）
package cnhnb

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func init() {
	extractor.Register(&CnhnbHangqingExtractor{})
}

// CnhnbHangqingExtractor 从惠农网行情页提取当天价格数据。
//
// 数据来源：行情页是 Nuxt 2 SSR，当天行情已在服务端渲染时
// 序列化到 HTML 中的 window.__NUXT__ 全局变量。
//
// 用法示例：
//  1. 用 Fetcher 抓取 https://www.cnhnb.com/hangqing/lajiao/
//  2. ext.Extract(page, []string{"price_list", "date"})
//
// 注意：站点有反爬保护，RateLimit 返回 9.85s 基础间隔，
// Orchestrator 会加 [-21%, +100%) 随机抖动，实际等待约 7.78s~19.6s。
type CnhnbHangqingExtractor struct {
	extractor.Base
}

// Match 判断 URL 是否属于惠农网行情页。
// 覆盖 /hangqing/ 下的所有页面（拼音路由、cdlist 地区筛选、详情页）。
func (e *CnhnbHangqingExtractor) Match(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	host := strings.ToLower(u.Host)
	return (host == "www.cnhnb.com" || host == "cnhnb.com") && (u.Path == "/hangqing" || strings.HasPrefix(u.Path, "/hangqing/"))
}

// FetcherType 返回推荐抓取方式。
// 惠农网行情页是 Nuxt SSR，数据内嵌 HTML，HTTP 直取即可。
func (e *CnhnbHangqingExtractor) FetcherType() extractor.FetcherType {
	return extractor.FetcherHTTP
}

// RateLimit 返回站点请求间隔。
// 基础间隔 9.85s。Orchestrator 的 waitRateLimit 会在此基础上加
// [-21%, +100%) 随机抖动，实际等待约 7.78s ~ 19.6s。
// 惠农网反爬严格：连续固定间隔访问会触发 503，慢速 + 抖动是必要防御。
func (e *CnhnbHangqingExtractor) RateLimit() time.Duration {
	return 9850 * time.Millisecond // 9.85s
}

// AuthProvider 返回登录认证方式。
// 惠农网行情页公开可访问，无需登录，返回 nil。
func (e *CnhnbHangqingExtractor) AuthProvider() extractor.AuthProvider {
	return nil
}

// Extract 从 HTML 中提取行情数据。
//
// 支持的字段：
//   - "price_list"   → 各产地的当天价格明细
//   - "date"         → 数据日期（"2006-01-02" 格式）
//   - "category"     → 当前品类名（如"辣椒"，取自第一条行情记录的 cateName）
//   - "avg_price"    → 全国均价（元/斤）
func (e *CnhnbHangqingExtractor) Extract(page *model.Page, fields []string) (map[string]any, error) {
	nuxt, err := parseNuxt(page.RawHTML)
	if err != nil {
		return nil, fmt.Errorf("parse __NUXT__: %w", err)
	}

	if len(nuxt.Data) == 0 {
		return nil, fmt.Errorf("empty __NUXT__ data")
	}
	r := nuxt.Data[0].Result

	// 检查是否被反爬——页面不含 market 数据
	if r.Market.List == nil {
		return nil, fmt.Errorf("no market data in page (possibly anti-crawl block)")
	}

	result := make(map[string]any, len(fields))
	for _, name := range fields {
		switch name {
		case "price_list":
			result["price_list"] = buildPriceList(r.Market.List)
		case "date":
			result["date"] = extractDateAt(r.Market.List, page.CapturedAt.Local())
		case "category":
			result["category"] = extractCategoryName(r.Market.List)
		case "avg_price":
			result["avg_price"] = calcAvgPrice(r.Market.List)
		}
	}
	return result, nil
}

// --- Nuxt 数据结构（只解析需要的字段） ---

// cnhnbNuxtData 映射惠农网 window.__NUXT__ 的顶层 JSON 结构。
//
// 实际 __NUXT__ 数据量很大（数百 KB），这里只定义提取当天行情所需的字段路径：
//
//	data[0].result.market.list[]           → 各产地行情列表
//	data[0].result.market.list[].collectDate → 行情采集日期（Unix 毫秒时间戳）
//	data[0].result.market.total            → 行情总数
//	data[0].result.marketDetail[]          → 单品类的详情（含价格走势）
//
// 注意：惠农网的 avgPrice 在不同路径下类型不同：
//   - market.list[] 中 avgPrice 是 JSON 数字    → 不加 ,string
//   - marketDetail[] 中 avgPrice 是 JSON 字符串 → 加 ,string
//
// 这是因为前后端共享同一 Schema，但后端序列化时做了类型转换。
// 两个路径各自用独立的 struct，互不干扰。
type cnhnbNuxtData struct {
	Data []struct {
		Result struct {
			Market struct {
				List []cnhnbMarketItem `json:"list"`
			} `json:"market"`
		} `json:"result"`
	} `json:"data"`
}

// cnhnbMarketItem 是一条产地行情记录。
// avgPrice 在 JSON 里是数字，所以不用 ,string 标签。
type cnhnbMarketItem struct {
	CateName      string          `json:"cateName"`
	AvgPrice      float64         `json:"avgPrice"`
	Unit          string          `json:"unit"`
	Increase      float64         `json:"increase"` // 涨跌幅百分比
	MinPrice      float64         `json:"minPrice"`
	MaxPrice      float64         `json:"maxPrice"`
	AddressDetail string          `json:"addressDetail"`
	CollectDate   json.RawMessage `json:"collectDate"`
}

// --- 内部函数 ---

// parseNuxt 从 HTML 中定位 window.__NUXT__= 并反序列化为 Go 结构。
//
// 背景：惠农网是 Nuxt 2，__NUXT__ 不是纯 JSON，而是压缩过的 IIFE：
//
//	window.__NUXT__=(function(a,b,c,...){return {...}}("值1","值2",...));
//
// 对象里的字段值被抽成参数变量（a,b,c,...），函数体里以裸标识符引用。
// 因此不能直接 json.Unmarshal，需要先做"变量替换"还原成纯 JSON。
func parseNuxt(html string) (*cnhnbNuxtData, error) {
	const prefix = "window.__NUXT__="

	idx := strings.Index(html, prefix)
	if idx < 0 {
		return nil, fmt.Errorf("__NUXT__ not found in html (%d bytes)", len(html))
	}
	start := idx + len(prefix)
	end := strings.Index(html[start:], "</script>")
	if end < 0 {
		return nil, fmt.Errorf("closing </script> not found after __NUXT__")
	}
	iife := strings.TrimSpace(html[start : start+end])

	jsonStr, err := nuxtIIFEToJSON(iife)
	if err != nil {
		return nil, fmt.Errorf("decode __NUXT__ iife: %w", err)
	}

	var nuxt cnhnbNuxtData
	if err := json.Unmarshal([]byte(jsonStr), &nuxt); err != nil {
		return nil, fmt.Errorf("unmarshal __NUXT__ json: %w", err)
	}
	return &nuxt, nil
}

// nuxtIIFEToJSON 把 Nuxt2 的 IIFE 表达式还原成纯 JSON 字符串。
//
// 入参形如：
//
//	(function(a,b,c,...){return {...}}("值1","值2",...))
//
// 返回形如：
//
//	{"layout":"default","data":[...]}
func nuxtIIFEToJSON(iife string) (string, error) {
	body := iife

	// ① 提取函数签名参数名。结构是 (function(a,b,...){...}(args))，
	// 找 "function(" 内层的 '('，最外层 '(' 是包裹 IIFE 的。
	fnIdx := strings.Index(body, "function(")
	if fnIdx < 0 {
		return "", fmt.Errorf("no function( in iife")
	}
	openParen := fnIdx + len("function")
	sigEnd := strings.Index(body[openParen:], ")")
	if sigEnd < 0 {
		return "", fmt.Errorf("no ) in iife signature")
	}
	sigEnd += openParen
	paramNames := splitParams(body[openParen+1 : sigEnd])
	if len(paramNames) == 0 {
		return "", fmt.Errorf("no params in iife signature")
	}

	// ② 定位函数体：从签名后第一个 '{' 开始，跳过字符串扫描配对 '}'。
	bodyOpen := strings.Index(body[sigEnd:], "{")
	if bodyOpen < 0 {
		return "", fmt.Errorf("no { after signature")
	}
	bodyOpen += sigEnd
	bodyEnd, err := matchBraceRespectStrings(body, bodyOpen)
	if err != nil {
		return "", err
	}
	inner := body[bodyOpen+1 : bodyEnd] // return {...}
	inner = strings.TrimSpace(inner)
	inner = strings.TrimPrefix(inner, "return")
	inner = strings.TrimSpace(inner)

	// ③ 提取调用参数数组：函数体 '}' 后紧跟 '(0,1,"值",...)'
	callParen := bodyEnd + 1
	if callParen >= len(body) || body[callParen] != '(' {
		return "", fmt.Errorf("missing ( for args after body")
	}
	// 参数数组结束 ')'：整个表达式以 '))' 或 '));' 结尾，
	// 倒数第二个 ')' 是 args 闭合，最后一个是 IIFE 闭合。
	lastParen := -1
	for i := len(body) - 1; i >= 0; i-- {
		if body[i] == ')' {
			lastParen = i
			break
		}
	}
	if lastParen < 0 {
		return "", fmt.Errorf("no closing paren for IIFE")
	}
	callEnd := lastParen - 1
	for callEnd > callParen && (body[callEnd] == ' ' || body[callEnd] == '\n' || body[callEnd] == '\t' || body[callEnd] == '\r') {
		callEnd--
	}
	if callEnd <= callParen || body[callEnd] != ')' {
		return "", fmt.Errorf("args not terminated by )")
	}
	argsRaw := body[callParen+1 : callEnd]

	argVals, err := parseJSArray(argsRaw)
	if err != nil {
		return "", fmt.Errorf("parse iife args: %w", err)
	}

	// ④ 裸标识符替换为参数值
	replaced := replaceIdentifiers(inner, paramNames, argVals)

	// ⑤ JS 数字归一：.98 → 0.98（参数值已处理，函数体里写死的也要补）
	replaced = normalizeJSNumbers(replaced)

	// ⑥ 对象键加引号：{layout:...} → {"layout":...}
	return quoteObjectKeys(replaced), nil
}

// splitParams 拆分函数签名参数名列表 "a,b,c" → ["a","b","c"]。
func splitParams(sig string) []string {
	parts := strings.Split(sig, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// matchBraceRespectStrings 从 pos（指向 '{'）找到配对的 '}'，跳过字符串字面量。
// 嵌套对象里的 '{' 深度递增，字符串里的 '{' '}' 不参与计数。
func matchBraceRespectStrings(s string, pos int) (int, error) {
	depth := 0
	inStr := false
	escaped := false
	for i := pos; i < len(s); i++ {
		c := s[i]
		if inStr {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, nil
			}
		}
	}
	return -1, fmt.Errorf("unbalanced braces")
}

// parseJSArray 解析 JavaScript 数组字面量（值1,值2,...）为 []string。
//
// 数组值有四种形态：字符串 "xxx"（含转义）、数字 0.8、布尔 true/false、
// undefined（void 0）。返回每个元素的字符串表示。
func parseJSArray(s string) ([]string, error) {
	var out []string
	i := 0
	for {
		for i < len(s) && (s[i] == ' ' || s[i] == '\n' || s[i] == '\t' || s[i] == '\r') {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '"' {
			j := i + 1
			for j < len(s) {
				if s[j] == '\\' {
					j += 2
					continue
				}
				if s[j] == '"' {
					break
				}
				j++
			}
			if j >= len(s) {
				return nil, fmt.Errorf("unterminated string at %d", i)
			}
			out = append(out, s[i:j+1]) // 含引号
			i = j + 1
		} else {
			j := i
			for j < len(s) && s[j] != ',' {
				j++
			}
			out = append(out, strings.TrimSpace(s[i:j]))
			i = j
		}
		if i < len(s) && s[i] == ',' {
			i++
			continue
		}
		if i >= len(s) {
			break
		}
	}
	return out, nil
}

// replaceIdentifiers 把 objBody 里的参数名（裸标识符）替换为 JSON 值。
// 用状态机逐字符扫描，只在字符串外替换，不误伤字符串字面量。
func replaceIdentifiers(objBody string, names []string, vals []string) string {
	valMap := make(map[string]string, len(names))
	for i, n := range names {
		v := ""
		if i < len(vals) {
			v = normalizeJSValue(vals[i])
		} else {
			v = "null"
		}
		valMap[n] = v
	}

	var out strings.Builder
	inStr, escaped := false, false
	var ident []byte
	flush := func() {
		if len(ident) == 0 {
			return
		}
		name := string(ident)
		ident = ident[:0]
		if v, ok := valMap[name]; ok {
			out.WriteString(v)
		} else {
			out.WriteString(name)
		}
	}
	for i := 0; i < len(objBody); i++ {
		c := objBody[i]
		if inStr {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			flush()
			inStr = true
			out.WriteByte(c)
			continue
		}
		if isIdentChar(c) {
			ident = append(ident, c)
			continue
		}
		flush()
		out.WriteByte(c)
	}
	flush()
	return out.String()
}

// normalizeJSValue 把参数数组元素转成合法的 JSON 值字符串。
func normalizeJSValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || v == "void 0" || v == "undefined" {
		return "null"
	}
	// JS 数字字面量 .8 → 0.8
	if strings.HasPrefix(v, ".") {
		return "0" + v
	}
	return v
}

// normalizeJSNumbers 把 JS 的 .98 这种小数补成 0.98（只在字符串外处理）。
func normalizeJSNumbers(s string) string {
	var out strings.Builder
	inStr, escaped := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out.WriteByte(c)
			continue
		}
		if c == '.' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9' && (i == 0 || !isIdentChar(s[i-1])) {
			out.WriteByte('0')
			out.WriteByte('.')
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

// quoteObjectKeys 把 JS 对象字面量的裸键名加上双引号：
// {layout:"default"} → {"layout":"default"}
func quoteObjectKeys(s string) string {
	var out strings.Builder
	inStr, escaped := false, false
	i := 0
	for i < len(s) {
		c := s[i]
		if inStr {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			i++
			continue
		}
		if c == '"' {
			inStr = true
			out.WriteByte(c)
			i++
			continue
		}
		if c == ':' {
			outStr := out.String()
			start := len(outStr) - 1
			for start >= 0 && isIdentChar(outStr[start]) {
				start--
			}
			keyStart := start + 1
			key := outStr[keyStart:]
			if key != "" && !strings.HasPrefix(key, "\"") {
				before := outStr[:keyStart]
				out.Reset()
				out.WriteString(before)
				out.WriteString("\"")
				out.WriteString(key)
				out.WriteString("\"")
			}
			out.WriteByte(':')
			i++
			continue
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}

// isIdentChar 判断字节是否为 JS 标识符字符。
func isIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '$' || c == '_'
}

// buildPriceList 将行情列表转为 []map[string]any，方便外部消费。
func buildPriceList(list []cnhnbMarketItem) []map[string]any {
	result := make([]map[string]any, 0, len(list))

	// 按均价降序排列（JS 版不需要，但 Go 里统一排序方便测试验证）
	sorted := make([]cnhnbMarketItem, len(list))
	copy(sorted, list)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].AvgPrice > sorted[j].AvgPrice
	})

	for _, item := range sorted {
		result = append(result, map[string]any{
			"cate_name":      item.CateName,
			"avg_price":      item.AvgPrice,
			"unit":           item.Unit,
			"increase":       item.Increase,
			"min_price":      item.MinPrice,
			"max_price":      item.MaxPrice,
			"address_detail": item.AddressDetail,
		})
	}
	return result
}

const cnhnbDateLayout = "2006-01-02"

var cnhnbMarketLocation = time.FixedZone("CST", 8*60*60)

// extractDateAt 优先取行情记录携带的来源日期；缺失或不合法时使用传入时刻的时区，
// 仅在时刻为零时回退到当前时间。
func extractDateAt(list []cnhnbMarketItem, capturedAt time.Time) string {
	if len(list) == 0 {
		return ""
	}
	for _, item := range list {
		if date, ok := marketDateFromCollectDate(item.CollectDate); ok {
			return date
		}
	}
	if capturedAt.IsZero() {
		capturedAt = time.Now()
	}
	return capturedAt.Format(cnhnbDateLayout)
}

// marketDateFromCollectDate 解析行情记录中的 13 位 Unix 毫秒时间戳。
// 惠农网按中国标准时间生成行情日期，直接按 UTC 格式化会偏移到前一天。
func marketDateFromCollectDate(raw json.RawMessage) (string, bool) {
	value := strings.TrimSpace(string(raw))
	if len(value) != 13 {
		return "", false
	}
	milliseconds, err := strconv.ParseInt(value, 10, 64)
	if err != nil || milliseconds < 1_000_000_000_000 {
		return "", false
	}
	return time.UnixMilli(milliseconds).In(cnhnbMarketLocation).Format(cnhnbDateLayout), true
}

// extractCategoryName 从行情列表取品类名（所有记录同品类，取第一条）。
func extractCategoryName(list []cnhnbMarketItem) string {
	if len(list) == 0 {
		return ""
	}
	return list[0].CateName
}

// calcAvgPrice 计算所有产地的算术均价。
func calcAvgPrice(list []cnhnbMarketItem) float64 {
	if len(list) == 0 {
		return 0
	}
	var sum float64
	for _, item := range list {
		sum += item.AvgPrice
	}
	return sum / float64(len(list))
}
