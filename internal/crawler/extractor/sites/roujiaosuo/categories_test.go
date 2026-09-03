package roujiaosuo

import (
	"strconv"
	"testing"
)

// TestRoujiaosuoBuildURL 验证分类（catid）与关键词（kw）两种 URL 构造。
func TestRoujiaosuoBuildURL(t *testing.T) {
	e := &RoujiaosuoMallExtractor{}

	cases := []struct {
		category, province, want string
	}{
		// 已知分类 → catid
		{"猪产品", "", "https://www.roujiaosuo.com/mall/search.php?catid=2293&chandi=0&cangku=0&minprice=0&maxprice=0"},
		// 子分类 → catid
		{"猪段类", "", "https://www.roujiaosuo.com/mall/search.php?catid=2346&chandi=0&cangku=0&minprice=0&maxprice=0"},
		// 分类 + 省份（广西=21）
		{"猪产品", "广西", "https://www.roujiaosuo.com/mall/search.php?catid=2293&chandi=0&cangku=21&minprice=0&maxprice=0"},
		// 分类 + 全称省份（广西壮族自治区 → 广西）
		{"牛产品", "广西壮族自治区", "https://www.roujiaosuo.com/mall/search.php?catid=2237&chandi=0&cangku=21&minprice=0&maxprice=0"},
		// 未知关键词 → kw（URL 编码）
		{"猪肉", "", "https://www.roujiaosuo.com/mall/search.php?kw=%E7%8C%AA%E8%82%89&chandi=0&cangku=0&minprice=0&maxprice=0"},
		// 关键词 + 省份（天津=3）
		{"五花肉", "天津", "https://www.roujiaosuo.com/mall/search.php?kw=%E4%BA%94%E8%8A%B1%E8%82%89&chandi=0&cangku=3&minprice=0&maxprice=0"},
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

	// 空分类 → 报错
	if _, err := e.BuildURL("", ""); err == nil {
		t.Error("BuildURL(空) = nil err, want err")
	}
	// 未知省份 → 报错
	if _, err := e.BuildURL("猪产品", "不存在的地方"); err == nil {
		t.Error("BuildURL(未知省份) = nil err, want err")
	}
}

// TestRoujiaosuoSearchCategories 验证分类中文搜索。
func TestRoujiaosuoSearchCategories(t *testing.T) {
	e := &RoujiaosuoMallExtractor{}

	hits := e.SearchCategories("猪")
	if len(hits) < 5 {
		t.Fatalf("SearchCategories(猪) = %v, 期望命中 猪产品 及多个子分类", hits)
	}
	// 顶级「猪产品」必须在列
	found := false
	for _, h := range hits {
		if h == "猪产品" {
			found = true
		}
	}
	if !found {
		t.Errorf("SearchCategories(猪) 应含 猪产品, got %v", hits)
	}

	// 精确子分类
	if got := e.SearchCategories("猪段类"); len(got) != 1 || got[0] != "猪段类" {
		t.Errorf("SearchCategories(猪段类) = %v, want [猪段类]", got)
	}

	// 空 / 无命中
	if got := e.SearchCategories(""); len(got) != 0 {
		t.Errorf("SearchCategories(空) = %v, want 空", got)
	}
	if got := e.SearchCategories("苹果"); len(got) != 0 {
		t.Errorf("SearchCategories(苹果) = %v, want 空", got)
	}
}

// TestRoujiaosuoCategoryIDs 验证分类表的完整性：ID 全为数字、无重复值、名称非空。
func TestRoujiaosuoCategoryIDs(t *testing.T) {
	if len(roujiaosuoCategoryIDs) < 100 {
		t.Errorf("分类数 = %d, 期望 ≥100（顶级 8 + 各子分类）", len(roujiaosuoCategoryIDs))
	}

	seen := make(map[string]string, len(roujiaosuoCategoryIDs)) // catid → 名称，查重
	for name, id := range roujiaosuoCategoryIDs {
		if name == "" {
			t.Error("存在空分类名")
		}
		if _, err := strconv.Atoi(id); err != nil {
			t.Errorf("分类 %q 的 catid %q 非数字", name, id)
		}
		if prev, dup := seen[id]; dup {
			t.Errorf("catid %q 重复: %q 与 %q", id, prev, name)
		}
		seen[id] = name
	}
}
