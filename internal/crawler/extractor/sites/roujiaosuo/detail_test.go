package roujiaosuo

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func TestRoujiaosuoMallNextPage(t *testing.T) {
	ext := &RoujiaosuoMallExtractor{}
	fields := map[string]model.FieldResult{
		"pages": {Name: "pages", Value: int(3), Type: "number"},
	}

	got, err := ext.NextPage(
		"https://www.roujiaosuo.com/mall/search.php?catid=2293&chandi=7&cangku=3&minprice=10&maxprice=20#list",
		fields,
	)
	if err != nil {
		t.Fatalf("NextPage(first): %v", err)
	}
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse next URL %q: %v", got, err)
	}
	if parsed.Fragment != "" {
		t.Errorf("fragment = %q, want empty", parsed.Fragment)
	}
	query := parsed.Query()
	if query.Get("page") != "2" {
		t.Errorf("page = %q, want 2", query.Get("page"))
	}
	for key, want := range map[string]string{
		"catid": "2293", "chandi": "7", "cangku": "3", "minprice": "10", "maxprice": "20",
	} {
		if query.Get(key) != want {
			t.Errorf("%s = %q, want %q", key, query.Get(key), want)
		}
	}

	cases := []struct {
		name   string
		rawURL string
		pages  any
		want   string
	}{
		{
			name:   "middle page",
			rawURL: "https://www.roujiaosuo.com/mall/search.php?catid=0&cangku=3&page=2",
			pages:  int64(3),
			want:   "https://www.roujiaosuo.com/mall/search.php?cangku=3&catid=0&page=3",
		},
		{
			name:   "last page",
			rawURL: "https://www.roujiaosuo.com/mall/search.php?catid=0&cangku=3&page=3",
			pages:  float64(3),
			want:   "",
		},
		{
			name:   "no pages",
			rawURL: "https://www.roujiaosuo.com/mall/search.php",
			pages:  "0",
			want:   "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pageFields := map[string]model.FieldResult{
				"pages": {Name: "pages", Value: tc.pages, Type: "number"},
			}
			got, err := ext.NextPage(tc.rawURL, pageFields)
			if err != nil {
				t.Fatalf("NextPage: %v", err)
			}
			if got != tc.want {
				t.Errorf("NextPage = %q, want %q", got, tc.want)
			}
		})
	}

	invalid := []struct {
		name   string
		rawURL string
		fields map[string]model.FieldResult
	}{
		{
			name:   "missing pages",
			rawURL: "https://www.roujiaosuo.com/mall/search.php",
			fields: map[string]model.FieldResult{},
		},
		{
			name:   "negative pages",
			rawURL: "https://www.roujiaosuo.com/mall/search.php",
			fields: map[string]model.FieldResult{"pages": {Value: -1}},
		},
		{
			name:   "fractional pages",
			rawURL: "https://www.roujiaosuo.com/mall/search.php",
			fields: map[string]model.FieldResult{"pages": {Value: 2.5}},
		},
		{
			name:   "invalid current page",
			rawURL: "https://www.roujiaosuo.com/mall/search.php?page=abc",
			fields: map[string]model.FieldResult{"pages": {Value: 3}},
		},
		{
			name:   "wrong path",
			rawURL: "https://www.roujiaosuo.com/mall/show/18181/",
			fields: map[string]model.FieldResult{"pages": {Value: 3}},
		},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ext.NextPage(tc.rawURL, tc.fields); err == nil {
				t.Errorf("NextPage = %q, want error", got)
			}
		})
	}
}

func TestRoujiaosuoMallMatchTightened(t *testing.T) {
	ext := &RoujiaosuoMallExtractor{}
	valid := []string{
		"https://www.roujiaosuo.com/mall/search.php",
		"http://roujiaosuo.com/mall/search.php?catid=0&cangku=3",
		"https://WWW.ROUJIAOSUO.COM/mall/search.php?kw=%E7%89%9B",
	}
	for _, rawURL := range valid {
		if !ext.Match(rawURL) {
			t.Errorf("Match(%q) = false, want true", rawURL)
		}
	}

	invalid := []string{
		"https://evil.test/roujiaosuo.com/mall/search.php",
		"https://www.roujiaosuo.com.evil.test/mall/search.php",
		"https://evil.roujiaosuo.com/mall/search.php",
		"https://notroujiaosuo.com/mall/search.php",
		"https://www.roujiaosuo.com/mall/search",
		"https://www.roujiaosuo.com/mall/search.php/extra",
		"https://www.roujiaosuo.com/mall/show/18181/",
		"https://user:pass@www.roujiaosuo.com/mall/search.php",
		"https://www.roujiaosuo.com:8443/mall/search.php",
		"javascript://www.roujiaosuo.com/mall/search.php",
	}
	for _, rawURL := range invalid {
		if ext.Match(rawURL) {
			t.Errorf("Match(%q) = true, want false", rawURL)
		}
	}
}

func TestRoujiaosuoDetailURL(t *testing.T) {
	ext := &RoujiaosuoMallExtractor{}
	baseURL := "https://www.roujiaosuo.com/mall/search.php?catid=0&cangku=3"

	cases := []struct {
		name string
		href string
		want string
	}{
		{
			name: "real absolute sample",
			href: "https://www.roujiaosuo.com/mall/show/18181/",
			want: "https://www.roujiaosuo.com/mall/show/18181/",
		},
		{
			name: "relative product path",
			href: "/mall/show/18181/#seller",
			want: "https://www.roujiaosuo.com/mall/show/18181/",
		},
		{
			name: "protocol relative same site",
			href: "//www.roujiaosuo.com/mall/show/18181/",
			want: "https://www.roujiaosuo.com/mall/show/18181/",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ext.DetailURL(baseURL, tc.href)
			if err != nil {
				t.Fatalf("DetailURL: %v", err)
			}
			if got != tc.want {
				t.Errorf("DetailURL = %q, want %q", got, tc.want)
			}
		})
	}

	invalidHrefs := []string{
		"https://evil.test/mall/show/18181/",
		"//evil.test/mall/show/18181/",
		"https://www.roujiaosuo.com@evil.test/mall/show/18181/",
		"https://user:pass@www.roujiaosuo.com/mall/show/18181/",
		"//user@www.roujiaosuo.com/mall/show/18181/",
		"https://www.roujiaosuo.com.evil.test/mall/show/18181/",
		"https://evil.roujiaosuo.com/mall/show/18181/",
		"https://www.roujiaosuo.com/mall/show/abc/",
		"https://www.roujiaosuo.com/mall/show/18181/extra",
		"https://www.roujiaosuo.com/mall/show/18181",
		"https://www.roujiaosuo.com/mall/search.php",
		"javascript:alert(1)",
		`https://www.roujiaosuo.com\@evil.test/mall/show/18181/`,
		"",
	}
	for _, href := range invalidHrefs {
		if got, err := ext.DetailURL(baseURL, href); err == nil {
			t.Errorf("DetailURL(%q) = %q, want error", href, got)
		}
	}

	for _, badBase := range []string{
		"https://evil.test/mall/search.php",
		"https://user@www.roujiaosuo.com/mall/search.php",
	} {
		if got, err := ext.DetailURL(badBase, "/mall/show/18181/"); err == nil {
			t.Errorf("DetailURL(base=%q) = %q, want error", badBase, got)
		}
	}
}

func TestRoujiaosuoDetailExtractor(t *testing.T) {
	const sanitizedFragment = `<!doctype html>
<html><body>
  <div class="product-show">
    <div class="fl pro-data">
      <ul>
        <li class="relative">
          <span class="title ft26">  脱敏绵羊拐骨 686厂  </span>
          <span class="pro-price span-w-c">价格</span>
          <span class="span-w-c">16666 元/ 吨</span>
          <span class="span-w-c">库存：0 吨</span>
          <span class="fr last-s-w-c">仓库位置：天津 (--) </span>
        </li>
        <div class="cg-info">
          <table class="cg-table-con">
            <tr><th class="PurchaseNum">采购量</th><td>1 吨</td><td>16666</td></tr>
          </table>
        </div>
      </ul>
    </div>
  </div>
  <div class="show-con">
    <div class="con-box"><div class="con-text"><div class="new-con-text">
      <table>
        <tr><td>产地国家：中国</td></tr>
        <tr><td>规格：抄码</td></tr>
        <tr><td>包装：箱装</td></tr>
        <tr><td>联系人：占位内容</td></tr>
      </table>
    </div></div></div>
  </div>
  <div class="seller-info">
    <p>联系人：占位商家</p>
    <p>电话：000-0000-0000</p>
  </div>
</body></html>`

	ext := &RoujiaosuoDetailExtractor{}
	result, err := ext.Extract(&model.Page{
		URL:     "https://www.roujiaosuo.com/mall/show/18181/",
		RawHTML: sanitizedFragment,
	}, []string{"detail"})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	detail, ok := result["detail"].(map[string]any)
	if !ok {
		t.Fatalf("detail type = %T, want map[string]any", result["detail"])
	}
	want := map[string]any{
		"title":         "脱敏绵羊拐骨 686厂",
		"price":         float64(16666),
		"unit":          "元/吨",
		"quantity":      "0 吨",
		"warehouse":     "天津",
		"origin":        "中国",
		"specification": "抄码",
		"packaging":     "箱装",
	}
	for key, wantValue := range want {
		if got := detail[key]; got != wantValue {
			t.Errorf("%s = %#v, want %#v", key, got, wantValue)
		}
	}
	rendered := fmt.Sprint(detail)
	for _, forbidden := range []string{"占位内容", "占位商家", "000-0000-0000", "联系人", "电话"} {
		if strings.Contains(rendered, forbidden) {
			t.Errorf("detail 包含联系信息片段 %q: %s", forbidden, rendered)
		}
	}
}

func TestRoujiaosuoDetailRegistration(t *testing.T) {
	matched := extractor.Match("https://www.roujiaosuo.com/mall/show/18181/")
	if _, ok := matched.(*RoujiaosuoDetailExtractor); !ok {
		t.Fatalf("Match(detail URL) = %T, want *RoujiaosuoDetailExtractor", matched)
	}
	if _, ok := any(matched).(extractor.SiteNamer); ok {
		t.Fatal("详情 Extractor 不应实现 SiteNamer")
	}
}
