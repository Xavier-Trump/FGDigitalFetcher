package roujiaosuo

import "testing"

// TestRoujiaosuoProvinceURL 验证省份简称/全称都能构造出正确的肉交所 URL。
func TestRoujiaosuoProvinceURL(t *testing.T) {
	e := &RoujiaosuoMallExtractor{}

	cases := map[string]string{
		"广西":      "https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=21&minprice=0&maxprice=0",
		"广西壮族自治区": "https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=21&minprice=0&maxprice=0", // 全称归一到广西
		"天津":      "https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=3&minprice=0&maxprice=0",
	}
	for province, want := range cases {
		got, ok := e.ProvinceURL(province)
		if !ok {
			t.Errorf("ProvinceURL(%q) not ok, want ok", province)
			continue
		}
		if got != want {
			t.Errorf("ProvinceURL(%q) = %q, want %q", province, got, want)
		}
	}

	// "全部"(0) 不是具体省份，应返回 !ok
	if _, ok := e.ProvinceURL("全部"); ok {
		t.Error("ProvinceURL(全部) = ok, want !ok")
	}
	// 未知省份 → !ok
	if _, ok := e.ProvinceURL("不存在的地方"); ok {
		t.Error("ProvinceURL(unknown) = ok, want !ok")
	}
}

// TestRoujiaosuoProvinces 验证省份列表排除「全部」、无重复、含广西。
func TestRoujiaosuoProvinces(t *testing.T) {
	e := &RoujiaosuoMallExtractor{}
	names := e.Provinces()
	if len(names) != 34 { // 1~34，共 34 个地区
		t.Fatalf("Provinces() 返回 %d 个，期望 34", len(names))
	}

	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if n == "全部" {
			t.Error("Provinces() 不应包含「全部」")
		}
		if seen[n] {
			t.Errorf("省份 %q 重复", n)
		}
		seen[n] = true
	}
	if !seen["广西"] {
		t.Error("Provinces() 缺少广西")
	}
}

// TestRoujiaosuoName 验证站点标识。
func TestRoujiaosuoName(t *testing.T) {
	if got := (&RoujiaosuoMallExtractor{}).Name(); got != "roujiaosuo" {
		t.Errorf("Name() = %q, want roujiaosuo", got)
	}
}
