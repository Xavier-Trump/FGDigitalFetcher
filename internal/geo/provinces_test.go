package geo

import "testing"

// TestCanonical 验证全称、简称、带空白都能归一到规范短名。
func TestCanonical(t *testing.T) {
	cases := map[string]string{
		// 简称 → 短名（恒等）
		"广西": "广西", "内蒙古": "内蒙古", "北京": "北京", "香港": "香港",
		// 官方全称 → 短名
		"广西壮族自治区":  "广西",
		"内蒙古自治区":   "内蒙古",
		"新疆维吾尔自治区": "新疆",
		"西藏自治区":    "西藏",
		"宁夏回族自治区":  "宁夏",
		"北京市":      "北京",
		"上海市":      "上海",
		"香港特别行政区":  "香港",
		"澳门特别行政区":  "澳门",
		"台湾省":      "台湾",
		"河北省":      "河北",
		"四川省":      "四川",
		// 带空白 → 剥除后归一
		" 广西 ":     "广西",
		" 广东壮族自治区": "广东壮族自治区", // 无法识别 → 原样返回
	}

	for in, want := range cases {
		if got := Canonical(in); got != want {
			t.Errorf("Canonical(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestCanonicalUnknown 验证未知输入原样返回（交由调用方判断）。
func TestCanonicalUnknown(t *testing.T) {
	if got := Canonical("不存在的地方"); got != "不存在的地方" {
		t.Errorf("Canonical(unknown) = %q, want 原样返回", got)
	}
}
