package task

import (
	"testing"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"

	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/cnhnb"      // 触发自注册
	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/roujiaosuo" // 触发自注册
)

func TestExpandProvince(t *testing.T) {
	urls := Expand(model.CrawlRequest{Site: "cnhnb", Province: "广西"})
	if len(urls) == 0 {
		t.Fatal("expected at least 1 url for cnhnb+广西")
	}
	t.Logf("urls: %v", urls)
}

func TestExpandAllProvinces(t *testing.T) {
	urls := Expand(model.CrawlRequest{Site: "cnhnb", AllProv: true})
	if len(urls) == 0 {
		t.Fatal("expected urls for cnhnb all-provinces")
	}
	t.Logf("all-provinces url count: %d", len(urls))
}
