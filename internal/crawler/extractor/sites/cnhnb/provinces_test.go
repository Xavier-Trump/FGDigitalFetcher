package cnhnb

import (
	"strconv"
	"testing"
)

// TestCnhnbProvinceURL 验证省份简称/全称都能构造出正确的惠农网 URL。
func TestCnhnbProvinceURL(t *testing.T) {
	e := &CnhnbHangqingExtractor{}

	cases := map[string]string{
		"广西":      "https://www.cnhnb.com/hangqing/cdlist-2000586-0-20-0-0-1/",
		"广西壮族自治区": "https://www.cnhnb.com/hangqing/cdlist-2000586-0-20-0-0-1/", // 全称 → 归一到广西
		"北京":      "https://www.cnhnb.com/hangqing/cdlist-2000586-0-45081-0-0-1/",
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

	// 未知省份 → ok=false
	if _, ok := e.ProvinceURL("不存在的地方"); ok {
		t.Error("ProvinceURL(unknown) = ok, want !ok")
	}
}

// TestCnhnbProvinces 验证省份列表非空、无重复、含广西。
func TestCnhnbProvinces(t *testing.T) {
	e := &CnhnbHangqingExtractor{}
	names := e.Provinces()
	if len(names) < 30 {
		t.Fatalf("Provinces() 返回 %d 个，期望 ≥30（覆盖全国）", len(names))
	}

	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if seen[n] {
			t.Errorf("省份 %q 重复", n)
		}
		seen[n] = true
	}
	if !seen["广西"] {
		t.Error("Provinces() 缺少广西")
	}
}

// TestCnhnbBuildURL 验证大类/子类 × 省份/全国 的 URL 组合。
func TestCnhnbBuildURL(t *testing.T) {
	e := &CnhnbHangqingExtractor{}

	cases := []struct {
		category, province, want string
	}{
		{"辣椒", "广西", "https://www.cnhnb.com/hangqing/cdlist-2000586-0-20-0-0-1/"},
		{"辣椒", "", "https://www.cnhnb.com/hangqing/cdlist-2000586-0-0-0-0-1/"},
		{"朝天椒", "", "https://www.cnhnb.com/hangqing/cdlist-2000586-582-0-0-0-1/"},
		{"朝天椒", "广西", "https://www.cnhnb.com/hangqing/cdlist-2000586-582-20-0-0-1/"},
		// 新扩展的顶级品类：有 cateID 走 cdlist
		{"苹果", "", "https://www.cnhnb.com/hangqing/cdlist-2001636-0-0-0-0-1/"},
		{"苹果", "广西", "https://www.cnhnb.com/hangqing/cdlist-2001636-0-20-0-0-1/"},
		// 缺 cateID 的品类：全国走 slug 路由
		{"花生", "", "https://www.cnhnb.com/hangqing/huasheng/"},
	}
	for _, c := range cases {
		got, err := e.BuildURL(c.category, c.province)
		if err != nil {
			t.Errorf("BuildURL(%q, %q) err: %v", c.category, c.province, err)
			continue
		}
		if got != c.want {
			t.Errorf("BuildURL(%q, %q) = %q, want %q", c.category, c.province, got, c.want)
		}
	}

	// 未知品种 / 未知省份 → 报错
	if _, err := e.BuildURL("不存在的品种", ""); err == nil {
		t.Error("BuildURL(unknown category) = nil err, want err")
	}
	if _, err := e.BuildURL("辣椒", "不存在的地方"); err == nil {
		t.Error("BuildURL(unknown province) = nil err, want err")
	}
	// 缺 cateID 的品类按省筛选 → 报错
	if _, err := e.BuildURL("花生", "广西"); err == nil {
		t.Error("BuildURL(缺 cateID 的品类 + 省份) = nil err, want err")
	}
}

// TestCnhnbSearchCategories 验证中文模糊搜索品种。
func TestCnhnbSearchCategories(t *testing.T) {
	e := &CnhnbHangqingExtractor{}

	hits := e.SearchCategories("朝天")
	if len(hits) != 1 || hits[0] != "朝天椒" {
		t.Errorf("SearchCategories(朝天) = %v, want [朝天椒]", hits)
	}

	hits = e.SearchCategories("椒")
	found := false
	for _, h := range hits {
		if h == "辣椒" {
			found = true
		}
	}
	if !found || len(hits) < 5 {
		t.Errorf("SearchCategories(椒) 应命中 辣椒 及多个子品种，got %v", hits)
	}

	// 空查询 / 无命中 → 空
	if got := e.SearchCategories(""); len(got) != 0 {
		t.Errorf("SearchCategories(空) = %v, want 空", got)
	}
	if got := e.SearchCategories("苹果"); len(got) != 1 || got[0] != "苹果" {
		t.Errorf("SearchCategories(苹果) = %v, want [苹果]", got)
	}
}

// TestCnhnbName 验证站点标识。
func TestCnhnbName(t *testing.T) {
	if got := (&CnhnbHangqingExtractor{}).Name(); got != "cnhnb" {
		t.Errorf("Name() = %q, want cnhnb", got)
	}
}

// TestCnhnbCategoryIDs 验证品类映射的完整性。
//
// subCateID 恒为非空数字；cateID 可为空（41 个品类因反爬暂缺），非空时必须是数字。
func TestCnhnbCategoryIDs(t *testing.T) {
	if len(cnhnbCategories) < 90 {
		t.Errorf("品类数 = %d, 期望 ≥90（63 顶级 + 29 辣椒子品种）", len(cnhnbCategories))
	}
	for name, cat := range cnhnbCategories {
		if cat.subCateID == "" {
			t.Errorf("品类 %q 的 subCateID 为空", name)
		} else if _, err := strconv.Atoi(cat.subCateID); err != nil {
			t.Errorf("品类 %q 的 subCateID %q 非数字", name, cat.subCateID)
		}
		if cat.cateID != "" {
			if _, err := strconv.Atoi(cat.cateID); err != nil {
				t.Errorf("品类 %q 的 cateID %q 非数字", name, cat.cateID)
			}
		}
	}
	// 辣椒大类必须存在，且有 cateID 与 slug 路由
	if cat, ok := cnhnbCategories["辣椒"]; !ok || cat.cateID != cnhnbCateLajiao || cat.slug != "lajiao" {
		t.Errorf("cnhnbCategories 中「辣椒」异常: %+v", cat)
	}
}
