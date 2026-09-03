package cnhnb

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNuxtIIFEToJSONSynthetic 用合成 IIFE 验证解包器的核心逻辑，不依赖真实网络。
//
// 模拟 Nuxt2 的压缩 IIFE 结构：
//
//	window.__NUXT__=(function(a,b,c,d){return {layout:a,data:[{result:{market:{list:[
//	  {cateName:b,avgPrice:c,unit:"元/斤",increase:0.2,minPrice:1.2,maxPrice:1.8,addressDetail:d},
//	]}}}]}}("default","辣椒",1.5,"山东"))
func TestNuxtIIFEToJSONSynthetic(t *testing.T) {
	iife := `(function(a,b,c,d){return {layout:a,data:[{result:{market:{list:[` +
		`{cateName:b,avgPrice:c,unit:"元/斤",increase:0.2,minPrice:1.2,maxPrice:1.8,addressDetail:d}` +
		`]}}}]}}("default","辣椒",1.5,"山东"))`

	jsonStr, err := nuxtIIFEToJSON(iife)
	if err != nil {
		t.Fatalf("nuxtIIFEToJSON: %v", err)
	}

	// 验证是合法 JSON
	var root map[string]any
	if err := json.Unmarshal([]byte(jsonStr), &root); err != nil {
		t.Fatalf("result not valid JSON: %v\n%s", err, jsonStr)
	}

	// 验证关键值
	data, _ := root["data"].([]any)
	res, _ := data[0].(map[string]any)["result"].(map[string]any)
	market, _ := res["market"].(map[string]any)
	list, _ := market["list"].([]any)
	if len(list) != 1 {
		t.Fatalf("expected 1 list item, got %d", len(list))
	}
	item, _ := list[0].(map[string]any)
	if item["cateName"] != "辣椒" {
		t.Errorf("cateName = %v, want 辣椒", item["cateName"])
	}
	if item["avgPrice"] != 1.5 {
		t.Errorf("avgPrice = %v, want 1.5", item["avgPrice"])
	}
	if item["addressDetail"] != "山东" {
		t.Errorf("addressDetail = %v, want 山东", item["addressDetail"])
	}
}

// TestParseNuxtRealPage 用真实抓取的惠农网行情页验证集成后的 parseNuxt。
//
// fixture 从 testdata/ 目录读取。如果文件不存在（例如 CI 环境抓不到），
// 跳过而不是失败——合成单测已经覆盖了解包器的核心逻辑。
func TestParseNuxtRealPage(t *testing.T) {
	// 相对本测试文件目录读取 fixture，避免依赖运行时的 cwd
	fixture := filepath.Join("testdata", "cnhnb-lajiao.html")
	html, err := os.ReadFile(fixture)
	if err != nil {
		t.Skipf("fixture %s 不存在（真实页面抓取被反爬拦截时会出现），跳过集成测试: %v", fixture, err)
	}

	nuxt, err := parseNuxt(string(html))
	if err != nil {
		t.Fatalf("parseNuxt: %v", err)
	}

	if len(nuxt.Data) == 0 {
		t.Fatalf("no data in parsed nuxt")
	}
	list := nuxt.Data[0].Result.Market.List
	if len(list) == 0 {
		t.Fatalf("market.list empty")
	}

	t.Logf("SUCCESS — items: %d", len(list))
	for i := 0; i < len(list) && i < 3; i++ {
		item := list[i]
		t.Logf("  item[%d]: cateName=%q avgPrice=%v unit=%q addr=%q",
			i, item.CateName, item.AvgPrice, item.Unit, item.AddressDetail)
	}

	// 验证 category 字段
	cat := extractCategoryName(list)
	t.Logf("category: %q", cat)
	if !strings.Contains(cat, "辣椒") {
		t.Errorf("unexpected category: %q", cat)
	}

	// 验证 avg_price
	avg := calcAvgPrice(list)
	t.Logf("avg_price: %.2f", avg)
	if avg <= 0 {
		t.Errorf("avg_price should be > 0, got %v", avg)
	}
}
