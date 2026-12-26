package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/roujiaosuo"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

const (
	traversalStartURL = "https://www.roujiaosuo.com/mall/search.php?cangku=3"
	traversalRate     = 3 * time.Second
)

func traversalPageURL(page int) string {
	return fmt.Sprintf("https://www.roujiaosuo.com/mall/search.php?cangku=3&page=%d", page)
}

func traversalProductURL(id string) string {
	return fmt.Sprintf("https://www.roujiaosuo.com/mall/show/%s/", id)
}

type traversalCall struct {
	url string
	at  time.Time
}

type traversalResponse struct {
	html string
	err  error
}

type traversalFetcher struct {
	responses map[string]traversalResponse
	calls     []traversalCall
}

func newTraversalFetcher() *traversalFetcher {
	return &traversalFetcher{responses: make(map[string]traversalResponse)}
}

func (f *traversalFetcher) addHTML(rawURL, html string) {
	f.responses[rawURL] = traversalResponse{html: html}
}

func (f *traversalFetcher) addError(rawURL string, err error) {
	f.responses[rawURL] = traversalResponse{err: err}
}

func (f *traversalFetcher) Fetch(ctx context.Context, rawURL string, _ fetcher.FetchOptions) (*model.Page, error) {
	f.calls = append(f.calls, traversalCall{url: rawURL, at: time.Now()})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	response, ok := f.responses[rawURL]
	if !ok {
		return nil, fmt.Errorf("unexpected fetch: %s", rawURL)
	}
	if response.err != nil {
		return nil, response.err
	}
	return &model.Page{
		URL:         rawURL,
		StatusCode:  200,
		RawHTML:     response.html,
		ContentType: "text/html; charset=utf-8",
	}, nil
}

func (f *traversalFetcher) Name() string {
	return "traversal-fake"
}

func (f *traversalFetcher) calledURLs() []string {
	urls := make([]string, len(f.calls))
	for i, call := range f.calls {
		urls[i] = call.url
	}
	return urls
}

func (f *traversalFetcher) callsFor(rawURL string) int {
	count := 0
	for _, call := range f.calls {
		if call.url == rawURL {
			count++
		}
	}
	return count
}

type memoryCheckpointStore struct {
	data  map[int64][]byte
	saves int
	loads int
}

func (s *memoryCheckpointStore) LoadCheckpoint(ctx context.Context, id int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.loads++
	return append([]byte(nil), s.data[id]...), nil
}

func (s *memoryCheckpointStore) SaveCheckpoint(ctx context.Context, id int64, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.data == nil {
		s.data = make(map[int64][]byte)
	}
	s.data[id] = append([]byte(nil), data...)
	s.saves++
	return nil
}

type traversalProduct struct {
	id        string
	name      string
	href      string
	price     string
	quantity  string
	warehouse string
	origin    string
}

func traversalMallHTML(total, pages int, products []traversalProduct) string {
	var html strings.Builder
	fmt.Fprintf(&html, `<!doctype html><html><body><p class="oreder-search-shuju">共搜到<span>%d</span>条数据</p><cite>共%d条/%d页</cite><ul class="meat-list-ul">`, total, total, pages)
	for _, product := range products {
		name := product.name
		if name == "" {
			name = "商品" + product.id
		}
		href := product.href
		if href == "" {
			href = "/mall/show/" + product.id + "/"
		}
		price := product.price
		if price == "" {
			price = "16600 元/吨"
		}
		quantity := product.quantity
		if quantity == "" {
			quantity = "10 吨"
		}
		warehouse := product.warehouse
		if warehouse == "" {
			warehouse = "天津"
		}
		origin := product.origin
		if origin == "" {
			origin = "中国"
		}
		fmt.Fprintf(&html, `<li><p class="title"><a href="%s">%s</a></p><p><span class="price">%s</span></p><p><span class="fr">数量：%s</span></p><p><img src="/static/product-%s.jpg" alt=""></p><p>仓库：%s 产地：%s<span class="fr">产地：%s</span></p></li>`,
			href, name, price, quantity, product.id, warehouse, origin, origin)
	}
	html.WriteString(`</ul></body></html>`)
	return html.String()
}

func traversalDetailHTML(title, price, quantity string) string {
	return fmt.Sprintf(`<!doctype html><html><body><div class="product-show"><ul><li class="relative"><span class="title ft26">%s</span><span class="pro-price">价格</span><span>%s</span><span>库存：%s</span><span class="fr last-s-w-c">仓库位置：天津 (--) </span></li></ul></div><div class="new-con-text"><table><tr><td>产地国家：中国</td></tr><tr><td>规格：标准</td></tr><tr><td>包装：箱装</td></tr></table></div></body></html>`,
		title, price, quantity)
}

func TestTraversalPagesInOrderAndHonorsPageLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newTraversalFetcher()
		fake.addHTML(traversalStartURL, traversalMallHTML(9, 5, []traversalProduct{{id: "101"}}))
		fake.addHTML(traversalPageURL(2), traversalMallHTML(9, 5, []traversalProduct{{id: "201"}}))
		fake.addHTML(traversalPageURL(3), traversalMallHTML(9, 5, []traversalProduct{{id: "301"}}))
		orch := New(fake, nil, nil)
		startedAt := time.Now()
		ctx := WithTraversal(context.Background(), model.Traversal{MaxPages: 3})

		result, err := orch.Execute(ctx, traversalStartURL, []string{"item_list", "total"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}

		wantCalls := []string{traversalStartURL, traversalPageURL(2), traversalPageURL(3)}
		if got := fake.calledURLs(); !slices.Equal(got, wantCalls) {
			t.Fatalf("fetched URLs = %v, want %v", got, wantCalls)
		}
		if result.Metadata.PagesFetched != 3 {
			t.Errorf("PagesFetched = %d, want 3", result.Metadata.PagesFetched)
		}
		if result.Metadata.DetailsFetched != 0 {
			t.Errorf("DetailsFetched = %d, want 0", result.Metadata.DetailsFetched)
		}

		items, ok := result.Fields["item_list"].Value.([]map[string]any)
		if !ok {
			t.Fatalf("item_list type = %T, want []map[string]any", result.Fields["item_list"].Value)
		}
		gotNames := make([]string, len(items))
		for i, item := range items {
			gotNames[i], _ = item["name"].(string)
		}
		wantNames := []string{"商品101", "商品201", "商品301"}
		if !slices.Equal(gotNames, wantNames) {
			t.Errorf("item names = %v, want %v", gotNames, wantNames)
		}
		if got := result.Fields["total"].Value; got != 9 {
			t.Errorf("total = %#v, want 9", got)
		}
		if _, exists := result.Fields["pages"]; exists {
			t.Error("pages field leaked into caller-visible result")
		}

		const minGap = traversalRate * 79 / 100
		const maxGap = traversalRate * 199 / 100
		previous := startedAt
		for i, call := range fake.calls {
			gap := call.at.Sub(previous)
			if gap < minGap || gap > maxGap {
				t.Errorf("fetch %d virtual gap = %v, want within [%v, %v]", i+1, gap, minGap, maxGap)
			}
			previous = call.at
		}
	})
}

func TestTraversalStopsAtEndEmptyAndDuplicatePages(t *testing.T) {
	cases := []struct {
		name      string
		pages     [][]traversalProduct
		pageCount []int
		wantURLs  []string
	}{
		{
			name:      "next page empty",
			pages:     [][]traversalProduct{{{id: "101"}}},
			pageCount: []int{1},
			wantURLs:  []string{traversalStartURL},
		},
		{
			name:      "empty item page",
			pages:     [][]traversalProduct{{{id: "101"}}, {}},
			pageCount: []int{4, 4},
			wantURLs:  []string{traversalStartURL, traversalPageURL(2)},
		},
		{
			name: "duplicate-only page",
			pages: [][]traversalProduct{
				{{id: "101"}},
				{{id: "101", href: traversalProductURL("101")}},
			},
			pageCount: []int{4, 4},
			wantURLs:  []string{traversalStartURL, traversalPageURL(2)},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake := newTraversalFetcher()
				for i, products := range tc.pages {
					pageURL := traversalStartURL
					if i > 0 {
						pageURL = traversalPageURL(i + 1)
					}
					fake.addHTML(pageURL, traversalMallHTML(6, tc.pageCount[i], products))
				}
				orch := New(fake, nil, nil)
				ctx := WithTraversal(context.Background(), model.Traversal{MaxPages: 5})

				result, err := orch.Execute(ctx, traversalStartURL, []string{"item_list"})
				if err != nil {
					t.Fatalf("Execute: %v", err)
				}
				if got := fake.calledURLs(); !slices.Equal(got, tc.wantURLs) {
					t.Errorf("fetched URLs = %v, want %v", got, tc.wantURLs)
				}
				if result.Metadata.PagesFetched != len(tc.wantURLs) {
					t.Errorf("PagesFetched = %d, want %d", result.Metadata.PagesFetched, len(tc.wantURLs))
				}
				items, ok := result.Fields["item_list"].Value.([]map[string]any)
				if !ok {
					t.Fatalf("item_list type = %T, want []map[string]any", result.Fields["item_list"].Value)
				}
				if len(items) != 1 || items[0]["name"] != "商品101" {
					t.Errorf("items = %#v, want only 商品101", items)
				}
			})
		})
	}
}

func TestTraversalDeduplicatesCanonicalProductURLs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newTraversalFetcher()
		fake.addHTML(traversalStartURL, traversalMallHTML(4, 2, []traversalProduct{
			{id: "101"},
			{id: "101"},
		}))
		fake.addHTML(traversalPageURL(2), traversalMallHTML(4, 2, []traversalProduct{
			{id: "101", href: traversalProductURL("101")},
			{id: "202"},
		}))
		orch := New(fake, nil, nil)
		ctx := WithTraversal(context.Background(), model.Traversal{MaxPages: 4})

		result, err := orch.Execute(ctx, traversalStartURL, []string{"item_list"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		items, ok := result.Fields["item_list"].Value.([]map[string]any)
		if !ok {
			t.Fatalf("item_list type = %T, want []map[string]any", result.Fields["item_list"].Value)
		}
		if len(items) != 2 {
			t.Fatalf("items length = %d, want 2", len(items))
		}
		if got := []any{items[0]["name"], items[1]["name"]}; !slices.Equal(got, []any{"商品101", "商品202"}) {
			t.Errorf("item names = %v, want [商品101 商品202]", got)
		}
		for i, wantURL := range []string{traversalProductURL("101"), traversalProductURL("202")} {
			if got := items[i]["url"]; got != wantURL {
				t.Errorf("items[%d].url = %v, want %s", i, got, wantURL)
			}
		}
	})
}

func TestTraversalMergesDetailsAndHonorsDetailLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newTraversalFetcher()
		fake.addHTML(traversalStartURL, traversalMallHTML(6, 3, []traversalProduct{
			{id: "101"},
			{id: "102"},
			{id: "103"},
		}))
		fake.addHTML(traversalPageURL(2), traversalMallHTML(6, 3, []traversalProduct{
			{id: "201"},
		}))
		fake.addHTML(traversalProductURL("101"), traversalDetailHTML("详情101", "16600 元/吨", "10 吨"))
		fake.addHTML(traversalProductURL("102"), traversalDetailHTML("详情102", "17200 元/吨", "8 吨"))
		orch := New(fake, nil, nil)
		ctx := WithTraversal(context.Background(), model.Traversal{MaxPages: 2, MaxDetails: 2})

		result, err := orch.Execute(ctx, traversalStartURL, []string{"item_list", "total"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}

		wantCalls := []string{
			traversalStartURL,
			traversalPageURL(2),
			traversalProductURL("101"),
			traversalProductURL("102"),
		}
		if got := fake.calledURLs(); !slices.Equal(got, wantCalls) {
			t.Errorf("fetched URLs = %v, want %v", got, wantCalls)
		}
		if result.Metadata.PagesFetched != 2 || result.Metadata.DetailsFetched != 2 {
			t.Errorf("metadata = %+v, want PagesFetched=2 DetailsFetched=2", result.Metadata)
		}

		items, ok := result.Fields["item_list"].Value.([]map[string]any)
		if !ok {
			t.Fatalf("item_list type = %T, want []map[string]any", result.Fields["item_list"].Value)
		}
		if len(items) != 4 {
			t.Fatalf("items length = %d, want 4", len(items))
		}
		for i, want := range []struct {
			title string
			price float64
		}{
			{title: "详情101", price: 16600},
			{title: "详情102", price: 17200},
		} {
			detail, ok := items[i]["detail"].(map[string]any)
			if !ok {
				t.Fatalf("items[%d].detail type = %T, want map[string]any", i, items[i]["detail"])
			}
			if detail["title"] != want.title {
				t.Errorf("items[%d].detail.title = %#v, want %q", i, detail["title"], want.title)
			}
			if detail["price"] != want.price {
				t.Errorf("items[%d].detail.price = %#v, want %v", i, detail["price"], want.price)
			}
			if detail["unit"] != "元/吨" || detail["warehouse"] != "天津" || detail["origin"] != "中国" {
				t.Errorf("items[%d].detail = %#v, missing expected parsed values", i, detail)
			}
		}
		for _, i := range []int{2, 3} {
			if _, exists := items[i]["detail"]; exists {
				t.Errorf("items[%d].detail = %#v, want absent under MaxDetails=2", i, items[i]["detail"])
			}
		}
	})
}

func TestTraversalZeroPagesStillAllowsOnePageForDetails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newTraversalFetcher()
		fake.addHTML(traversalStartURL, traversalMallHTML(1, 5, []traversalProduct{{id: "101"}}))
		fake.addHTML(traversalProductURL("101"), traversalDetailHTML("详情101", "16600 元/吨", "10 吨"))
		orch := New(fake, nil, nil)
		ctx := WithTraversal(context.Background(), model.Traversal{MaxPages: 0, MaxDetails: 1})

		result, err := orch.Execute(ctx, traversalStartURL, []string{"item_list"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if result.Metadata.PagesFetched != 1 || result.Metadata.DetailsFetched != 1 {
			t.Errorf("metadata = %+v, want PagesFetched=1 DetailsFetched=1", result.Metadata)
		}
		if got, want := fake.calledURLs(), []string{traversalStartURL, traversalProductURL("101")}; !slices.Equal(got, want) {
			t.Errorf("fetched URLs = %v, want %v", got, want)
		}
	})
}

func TestTraversalRejectsInvalidLimits(t *testing.T) {
	cases := []struct {
		name   string
		limits model.Traversal
	}{
		{name: "negative pages", limits: model.Traversal{MaxPages: -1}},
		{name: "pages over maximum", limits: model.Traversal{MaxPages: 101}},
		{name: "negative details", limits: model.Traversal{MaxDetails: -1}},
		{name: "details over maximum", limits: model.Traversal{MaxDetails: 101}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newTraversalFetcher()
			orch := New(fake, nil, nil)
			ctx := WithTraversal(context.Background(), tc.limits)

			result, err := orch.Execute(ctx, traversalStartURL, []string{"item_list"})
			if err == nil {
				t.Fatal("Execute succeeded with out-of-range limits")
			}
			if result == nil {
				t.Fatal("result is nil")
			}
			if !strings.Contains(err.Error(), "between 0 and 100") {
				t.Errorf("error = %q, want range validation error", err)
			}
			if len(fake.calls) != 0 {
				t.Errorf("Fetch called %d times, want 0", len(fake.calls))
			}
		})
	}
}

func TestTraversalSurfacesFetchFailures(t *testing.T) {
	errInjected := errors.New("injected fetch failure")

	t.Run("list page", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newTraversalFetcher()
			fake.addError(traversalStartURL, errInjected)
			orch := New(fake, nil, nil)
			ctx := WithTraversal(context.Background(), model.Traversal{MaxPages: 2})

			result, err := orch.Execute(ctx, traversalStartURL, []string{"item_list"})
			if !errors.Is(err, errInjected) {
				t.Fatalf("error = %v, want wrapped injected failure", err)
			}
			if result == nil {
				t.Fatal("result is nil")
			}
			if result.Metadata.PagesFetched != 0 {
				t.Errorf("PagesFetched = %d, want 0", result.Metadata.PagesFetched)
			}
			if got, want := fake.calledURLs(), []string{traversalStartURL}; !slices.Equal(got, want) {
				t.Errorf("fetched URLs = %v, want %v", got, want)
			}
		})
	})

	t.Run("detail page", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newTraversalFetcher()
			fake.addHTML(traversalStartURL, traversalMallHTML(1, 1, []traversalProduct{{id: "101"}}))
			fake.addError(traversalProductURL("101"), errInjected)
			orch := New(fake, nil, nil)
			ctx := WithTraversal(context.Background(), model.Traversal{MaxPages: 1, MaxDetails: 1})

			result, err := orch.Execute(ctx, traversalStartURL, []string{"item_list"})
			if !errors.Is(err, errInjected) {
				t.Fatalf("error = %v, want wrapped injected failure", err)
			}
			if result == nil {
				t.Fatal("result is nil")
			}
			if result.Metadata.PagesFetched != 1 || result.Metadata.DetailsFetched != 0 {
				t.Errorf("metadata = %+v, want PagesFetched=1 DetailsFetched=0", result.Metadata)
			}
			if got, want := fake.calledURLs(), []string{traversalStartURL, traversalProductURL("101")}; !slices.Equal(got, want) {
				t.Errorf("fetched URLs = %v, want %v", got, want)
			}
		})
	})
}

func TestTraversalCheckpointResumesWithoutRefetchingCompletedPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		errPage := errors.New("page 2 unavailable")
		store := &memoryCheckpointStore{}
		fake := newTraversalFetcher()
		fake.addHTML(traversalStartURL, traversalMallHTML(2, 3, []traversalProduct{{id: "101"}}))
		fake.addError(traversalPageURL(2), errPage)
		orch := New(fake, nil, nil)
		ctx := WithTraversal(
			WithCheckpoint(context.Background(), store, 42),
			model.Traversal{MaxPages: 2},
		)

		first, err := orch.Execute(ctx, traversalStartURL, []string{"item_list", "total"})
		if !errors.Is(err, errPage) {
			t.Fatalf("first Execute error = %v, want wrapped page failure", err)
		}
		if first == nil || first.Metadata.PagesFetched != 1 {
			t.Fatalf("first result = %#v, want PagesFetched=1", first)
		}
		if store.saves == 0 {
			t.Fatal("checkpoint was not saved after first page")
		}
		if got, want := fake.calledURLs(), []string{traversalStartURL, traversalPageURL(2)}; !slices.Equal(got, want) {
			t.Fatalf("first fetches = %v, want %v", got, want)
		}

		fake.addHTML(traversalPageURL(2), traversalMallHTML(2, 3, []traversalProduct{{id: "202"}}))
		resumed, err := orch.Execute(ctx, traversalStartURL, []string{"item_list", "total"})
		if err != nil {
			t.Fatalf("resumed Execute: %v", err)
		}
		wantAllCalls := []string{
			traversalStartURL,
			traversalPageURL(2),
			traversalPageURL(2),
		}
		if got := fake.calledURLs(); !slices.Equal(got, wantAllCalls) {
			t.Errorf("all fetches = %v, want %v", got, wantAllCalls)
		}
		if got := fake.callsFor(traversalStartURL); got != 1 {
			t.Errorf("completed page refetched %d times, want 1 total call", got)
		}
		if resumed.Metadata.PagesFetched != 2 {
			t.Errorf("PagesFetched = %d, want 2", resumed.Metadata.PagesFetched)
		}
		items, ok := resumed.Fields["item_list"].Value.([]map[string]any)
		if !ok {
			t.Fatalf("item_list type = %T, want []map[string]any", resumed.Fields["item_list"].Value)
		}
		if got := []any{items[0]["name"], items[1]["name"]}; len(items) != 2 || !slices.Equal(got, []any{"商品101", "商品202"}) {
			t.Errorf("resumed items = %#v, want [商品101 商品202]", items)
		}
		if store.loads < 2 {
			t.Errorf("checkpoint loads = %d, want at least 2", store.loads)
		}
	})
}

func TestTraversalCheckpointResumesAfterDetailFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		errDetail := errors.New("detail 102 unavailable")
		store := &memoryCheckpointStore{}
		fake := newTraversalFetcher()
		fake.addHTML(traversalStartURL, traversalMallHTML(2, 1, []traversalProduct{
			{id: "101"},
			{id: "102"},
		}))
		fake.addHTML(traversalProductURL("101"), traversalDetailHTML("详情101", "16600 元/吨", "10 吨"))
		fake.addError(traversalProductURL("102"), errDetail)
		orch := New(fake, nil, nil)
		ctx := WithTraversal(
			WithCheckpoint(context.Background(), store, 77),
			model.Traversal{MaxPages: 3, MaxDetails: 2},
		)

		first, err := orch.Execute(ctx, traversalStartURL, []string{"item_list"})
		if !errors.Is(err, errDetail) {
			t.Fatalf("first Execute error = %v, want wrapped detail failure", err)
		}
		if first == nil || first.Metadata.PagesFetched != 1 || first.Metadata.DetailsFetched != 1 {
			t.Fatalf("first metadata = %+v, want PagesFetched=1 DetailsFetched=1", first.Metadata)
		}
		wantFirstCalls := []string{
			traversalStartURL,
			traversalProductURL("101"),
			traversalProductURL("102"),
		}
		if got := fake.calledURLs(); !slices.Equal(got, wantFirstCalls) {
			t.Fatalf("first fetches = %v, want %v", got, wantFirstCalls)
		}

		fake.addHTML(traversalProductURL("102"), traversalDetailHTML("详情102", "17200 元/吨", "8 吨"))
		resumed, err := orch.Execute(ctx, traversalStartURL, []string{"item_list"})
		if err != nil {
			t.Fatalf("resumed Execute: %v", err)
		}
		wantAllCalls := []string{
			traversalStartURL,
			traversalProductURL("101"),
			traversalProductURL("102"),
			traversalProductURL("102"),
		}
		if got := fake.calledURLs(); !slices.Equal(got, wantAllCalls) {
			t.Errorf("all fetches = %v, want %v", got, wantAllCalls)
		}
		if got := fake.callsFor(traversalStartURL); got != 1 {
			t.Errorf("completed page refetched %d times, want 1 total call", got)
		}
		if got := fake.callsFor(traversalProductURL("101")); got != 1 {
			t.Errorf("completed detail refetched %d times, want 1 total call", got)
		}
		if resumed.Metadata.PagesFetched != 1 || resumed.Metadata.DetailsFetched != 2 {
			t.Errorf("metadata = %+v, want PagesFetched=1 DetailsFetched=2", resumed.Metadata)
		}
		items, ok := resumed.Fields["item_list"].Value.([]map[string]any)
		if !ok {
			t.Fatalf("item_list type = %T, want []map[string]any", resumed.Fields["item_list"].Value)
		}
		if len(items) != 2 {
			t.Fatalf("items length = %d, want 2", len(items))
		}
		for i, wantTitle := range []string{"详情101", "详情102"} {
			detail, ok := items[i]["detail"].(map[string]any)
			if !ok {
				t.Fatalf("items[%d].detail type = %T, want map[string]any", i, items[i]["detail"])
			}
			if detail["title"] != wantTitle {
				t.Errorf("items[%d].detail.title = %#v, want %q", i, detail["title"], wantTitle)
			}
		}
	})
}
