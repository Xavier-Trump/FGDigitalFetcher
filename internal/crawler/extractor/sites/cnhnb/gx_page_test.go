package cnhnb

import (
	"math"
	"os"
	"strings"
	"testing"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// TestExtractGuangxiPage 使用广西行情页的精简快照验证省份 URL 和完整提取流程。
func TestExtractGuangxiPage(t *testing.T) {
	ext := &CnhnbHangqingExtractor{}
	url, err := ext.BuildURL("辣椒", "广西")
	if err != nil {
		t.Fatal(err)
	}
	if url != "https://www.cnhnb.com/hangqing/cdlist-2000586-0-20-0-0-1/" {
		t.Fatalf("unexpected Guangxi URL: %s", url)
	}
	html, err := os.ReadFile("testdata/cnhnb-guangxi.html")
	if err != nil {
		t.Fatal(err)
	}
	page := &model.Page{URL: url, RawHTML: string(html)}
	fields, err := ext.Extract(page, []string{"price_list", "category", "avg_price"})
	if err != nil {
		t.Fatal(err)
	}
	prices, ok := fields["price_list"].([]map[string]any)
	if !ok || len(prices) != 15 {
		t.Fatalf("expected 15 Guangxi records, got %d", len(prices))
	}
	for i, item := range prices {
		address, _ := item["address_detail"].(string)
		if !strings.Contains(address, "广西") {
			t.Errorf("price_list[%d] unexpected origin: %q", i, address)
		}
	}
	if prices[0]["avg_price"] != 2.0 || prices[0]["address_detail"] != "广西南宁市横州市" {
		t.Errorf("unexpected highest price: %v", prices[0])
	}
	avg, ok := fields["avg_price"].(float64)
	if fields["category"] != "辣椒" || !ok || math.Abs(avg-1.142) > 1e-9 {
		t.Errorf("unexpected summary: %v, %v", fields["category"], fields["avg_price"])
	}
}
