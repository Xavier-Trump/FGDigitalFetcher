package cnhnb

import (
	"os"
	"strings"
	"testing"
)

// TestExtractGuangxiPage 验证地区筛选 URL 的页面能被现有 Extractor 直接解析。
// fixture: test-gx.html 是广西辣椒行情页（cdlist-2000586-0-20-0-0-1）。
func TestExtractGuangxiPage(t *testing.T) {
	html, err := os.ReadFile("test-gx.html")
	if err != nil {
		t.Skipf("fixture test-gx.html 缺失，跳过: %v", err)
	}

	nuxt, err := parseNuxt(string(html))
	if err != nil {
		t.Fatalf("parseNuxt: %v", err)
	}
	if len(nuxt.Data) == 0 {
		t.Fatal("no data")
	}
	list := nuxt.Data[0].Result.Market.List
	if len(list) == 0 {
		t.Fatal("market.list empty")
	}

	t.Logf("解析成功，%d 条行情", len(list))
	allGuangxi := true
	for _, item := range list {
		t.Logf("  %s: %.2f元/%s", item.AddressDetail, item.AvgPrice, item.Unit)
		if !strings.Contains(item.AddressDetail, "广西") {
			allGuangxi = false
		}
	}
	if !allGuangxi {
		t.Error("存在非广西产地——URL 筛选未生效？")
	}
}
