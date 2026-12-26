package cnhnb

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func TestExtractDateAt(t *testing.T) {
	fallbackNow := time.Date(2026, 12, 26, 23, 30, 0, 0, time.FixedZone("UTC-5", -5*60*60))
	const fallbackDate = "2026-12-26"

	tests := []struct {
		name string
		list []cnhnbMarketItem
		want string
	}{
		{
			name: "empty list preserves legacy result",
			want: "",
		},
		{
			name: "source collectDate in UTC+8",
			list: []cnhnbMarketItem{{CollectDate: json.RawMessage("1786204800000")}},
			want: "2026-08-09",
		},
		{
			name: "first valid source date wins",
			list: []cnhnbMarketItem{
				{CollectDate: json.RawMessage("null")},
				{CollectDate: json.RawMessage("1786204800000")},
				{CollectDate: json.RawMessage("1786291200000")},
			},
			want: "2026-08-09",
		},
		{
			name: "missing collectDate falls back",
			list: []cnhnbMarketItem{{}},
			want: fallbackDate,
		},
		{
			name: "null collectDate falls back",
			list: []cnhnbMarketItem{{CollectDate: json.RawMessage("null")}},
			want: fallbackDate,
		},
		{
			name: "non-numeric collectDate falls back",
			list: []cnhnbMarketItem{{CollectDate: json.RawMessage(`"2026-08-09"`)}},
			want: fallbackDate,
		},
		{
			name: "seconds timestamp falls back",
			list: []cnhnbMarketItem{{CollectDate: json.RawMessage("1786204800")}},
			want: fallbackDate,
		},
		{
			name: "fractional timestamp falls back",
			list: []cnhnbMarketItem{{CollectDate: json.RawMessage("1786204800000.5")}},
			want: fallbackDate,
		},
		{
			name: "negative timestamp falls back",
			list: []cnhnbMarketItem{{CollectDate: json.RawMessage("-1786204800000")}},
			want: fallbackDate,
		},
		{
			name: "overflow timestamp falls back",
			list: []cnhnbMarketItem{{CollectDate: json.RawMessage("999999999999999999999")}},
			want: fallbackDate,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractDateAt(tt.list, fallbackNow); got != tt.want {
				t.Fatalf("extractDateAt() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractDateFromRealSamples(t *testing.T) {
	t.Run("lajiao uses source collectDate", func(t *testing.T) {
		html, err := os.ReadFile("testdata/cnhnb-lajiao.html")
		if err != nil {
			t.Fatal(err)
		}
		ext := &CnhnbHangqingExtractor{}
		fields, err := ext.Extract(&model.Page{RawHTML: string(html)}, []string{"date"})
		if err != nil {
			t.Fatal(err)
		}
		if got := fields["date"]; got != "2026-08-09" {
			t.Fatalf("date = %v, want %q", got, "2026-08-09")
		}
	})

	t.Run("guangxi snapshot without collectDate uses fallback", func(t *testing.T) {
		html, err := os.ReadFile("testdata/cnhnb-guangxi.html")
		if err != nil {
			t.Fatal(err)
		}
		nuxt, err := parseNuxt(string(html))
		if err != nil {
			t.Fatal(err)
		}
		if len(nuxt.Data) == 0 || len(nuxt.Data[0].Result.Market.List) == 0 {
			t.Fatal("fixture has no market list")
		}

		fallbackNow := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
		got := extractDateAt(nuxt.Data[0].Result.Market.List, fallbackNow)
		if got != "2026-12-26" {
			t.Fatalf("extractDateAt() = %q, want fallback %q", got, "2026-12-26")
		}
	})
}
