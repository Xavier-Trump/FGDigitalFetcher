package extractor

import (
	"reflect"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func TestQuotesExtractorMatch(t *testing.T) {
	ext := &QuotesExtractor{}
	tests := []struct {
		rawURL string
		want   bool
	}{
		{rawURL: "https://quotes.toscrape.com/scroll", want: true},
		{rawURL: "https://quotes.toscrape.com/scroll/", want: true},
		{rawURL: "http://quotes.toscrape.com/scroll", want: false},
		{rawURL: "https://www.quotes.toscrape.com/scroll", want: false},
		{rawURL: "https://quotes.toscrape.com/scroll?page=2", want: false},
		{rawURL: "https://user@quotes.toscrape.com/scroll", want: false},
		{rawURL: "https://quotes.toscrape.com:443/scroll", want: false},
		{rawURL: "https://quotes.toscrape.com/scroll/more", want: false},
		{rawURL: "https://quotes.toscrape.com/", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.rawURL, func(t *testing.T) {
			if got := ext.Match(tt.rawURL); got != tt.want {
				t.Fatalf("Match(%q) = %v, want %v", tt.rawURL, got, tt.want)
			}
		})
	}
}

func TestQuotesExtractorRegistrationAndMetadata(t *testing.T) {
	matched := Match("https://quotes.toscrape.com/scroll/")
	ext, ok := matched.(*QuotesExtractor)
	if !ok {
		t.Fatalf("Match() = %T, want *QuotesExtractor", matched)
	}
	if _, ok := any(ext).(SiteNamer); ok {
		t.Fatal("QuotesExtractor must not implement SiteNamer")
	}
	if got := ext.FetcherType(); got != FetcherBrowser {
		t.Fatalf("FetcherType() = %v, want FetcherBrowser", got)
	}
	if got := ext.WaitSelector(); got != ".quotes .quote .text" {
		t.Fatalf("WaitSelector() = %q, want .quotes .quote .text", got)
	}
	if got := ext.RateLimit(); got != time.Second {
		t.Fatalf("RateLimit() = %v, want %v", got, time.Second)
	}
	if got := ext.AuthProvider(); got != nil {
		t.Fatalf("AuthProvider() = %T, want nil", got)
	}
}

func TestQuotesExtractorExtract(t *testing.T) {
	ext := &QuotesExtractor{}
	page := &model.Page{RawHTML: `
<html><body><div class="quotes">
  <div class="quote">
    <span class="text"> “First quote.” </span>
    <small class="author"> Author One </small>
    <div class="tags"><a class="tag">life</a><a class="tag"> wisdom </a></div>
  </div>
  <div class="quote">
    <span class="text">Second quote.</span>
    <small class="author">Author Two</small>
    <div class="tags"></div>
  </div>
</div></body></html>`}

	got, err := ext.Extract(page, []string{"quotes", "count", "ignored"})
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	wantQuotes := []map[string]any{
		{
			"text":   "“First quote.”",
			"author": "Author One",
			"tags":   []string{"life", "wisdom"},
		},
		{
			"text":   "Second quote.",
			"author": "Author Two",
			"tags":   []string{},
		},
	}
	if !reflect.DeepEqual(got["quotes"], wantQuotes) {
		t.Fatalf("quotes = %#v, want %#v", got["quotes"], wantQuotes)
	}
	if got["count"] != 2 {
		t.Fatalf("count = %v, want 2", got["count"])
	}
	if _, ok := got["ignored"]; ok {
		t.Fatal("unknown field should not be returned")
	}
}

func TestQuotesExtractorExtractRejectsUnrenderedPages(t *testing.T) {
	ext := &QuotesExtractor{}
	tests := []struct {
		name string
		page *model.Page
	}{
		{name: "nil page"},
		{name: "empty html", page: &model.Page{}},
		{name: "empty container", page: &model.Page{RawHTML: `<div class="quotes"></div>`}},
		{
			name: "incomplete quote",
			page: &model.Page{RawHTML: `<div class="quotes"><div class="quote"><small class="author">Author</small></div></div>`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ext.Extract(tt.page, []string{"quotes", "count"}); err == nil {
				t.Fatal("Extract() error = nil, want error")
			}
		})
	}
}
