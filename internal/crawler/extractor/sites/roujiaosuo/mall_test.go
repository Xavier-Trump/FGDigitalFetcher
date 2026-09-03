package roujiaosuo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// TestRoujiaosuoExtractTianjin 用真实肉交所天津页 fixture 验证提取逻辑。
func TestRoujiaosuoExtractTianjin(t *testing.T) {
	fixture := filepath.Join("testdata", "roujiaosuo-tianjin.html")
	html, err := os.ReadFile(fixture)
	if err != nil {
		t.Skipf("fixture %s 缺失，跳过: %v", fixture, err)
	}

	ext := &RoujiaosuoMallExtractor{}
	page := &model.Page{
		URL:     "https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=3&minprice=0&maxprice=0",
		RawHTML: string(html),
	}

	result, err := ext.Extract(page, []string{"item_list", "total", "pages", "warehouse", "page"})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}

	// 商品列表
	list, ok := result["item_list"].([]map[string]any)
	if !ok {
		t.Fatalf("item_list type = %T, want []map[string]any", result["item_list"])
	}
	if len(list) == 0 {
		t.Fatal("item_list 为空——未提取到商品")
	}
	t.Logf("提取到 %d 个商品", len(list))

	// 打印前 3 个验证字段完整性
	for i, item := range list {
		if i >= 3 {
			break
		}
		t.Logf("商品[%d]: name=%v price=%v unit=%v quantity=%v warehouse=%v origin=%v",
			i, item["name"], item["price"], item["unit"], item["quantity"], item["warehouse"], item["origin"])
	}

	// 验证第一个商品字段齐全
	first := list[0]
	if first["name"] == "" {
		t.Error("name 为空")
	}
	if p, ok := first["price"].(float64); !ok || p <= 0 {
		t.Errorf("price 异常: %v (type %T)", first["price"], first["price"])
	}
	if first["unit"] != "元/吨" {
		t.Errorf("unit = %v, want 元/吨", first["unit"])
	}
	if first["warehouse"] != "天津" {
		t.Errorf("warehouse = %v, want 天津", first["warehouse"])
	}
	if first["origin"] == "" {
		t.Error("origin 为空")
	}
	if u, ok := first["url"].(string); !ok || !strings.Contains(u, "/mall/show/") {
		t.Errorf("url 异常: %v", first["url"])
	}

	// 仓库名
	if w, ok := result["warehouse"].(string); !ok || w != "天津" {
		t.Errorf("warehouse = %v, want 天津", result["warehouse"])
	}

	// 当前页
	if p, ok := result["page"].(int); !ok || p != 1 {
		t.Errorf("page = %v, want 1", result["page"])
	}
}

// TestWarehouseName 验证仓库 ID 映射。
func TestWarehouseName(t *testing.T) {
	cases := map[string]string{
		"0":  "全部",
		"3":  "天津",
		"21": "广西",
		"99": "仓库99",
	}
	for id, want := range cases {
		if got := WarehouseName(id); got != want {
			t.Errorf("WarehouseName(%q) = %q, want %q", id, got, want)
		}
	}
}
