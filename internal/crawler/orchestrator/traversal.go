package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

type traversalKey struct{}
type checkpointKey struct{}
type limitKey struct{}

// WithPageLimiter 让后续列表页和详情页共享入口使用的站点限流器。
func WithPageLimiter(ctx context.Context, wait func(context.Context, string) error) context.Context {
	return context.WithValue(ctx, limitKey{}, wait)
}

// WithTraversal 指定当前请求的遍历上限；未设置时保持单页行为。
func WithTraversal(ctx context.Context, options model.Traversal) context.Context {
	return context.WithValue(ctx, traversalKey{}, options)
}

type checkpointStore interface {
	LoadCheckpoint(context.Context, int64) ([]byte, error)
	SaveCheckpoint(context.Context, int64, []byte) error
}
type checkpoint struct {
	store checkpointStore
	id    int64
}

func WithCheckpoint(ctx context.Context, store checkpointStore, id int64) context.Context {
	return context.WithValue(ctx, checkpointKey{}, checkpoint{store, id})
}

type listExtractor interface {
	NextPage(string, map[string]model.FieldResult) (string, error)
	DetailURL(string, string) (string, error)
}

// 只在整页或一条详情成功后推进游标，恢复时跳过已收集的数据。
type traversalState struct {
	Result model.ScrapeResult
	Items  []map[string]any
	Next   string
}

func (c checkpoint) save(ctx context.Context, state *traversalState) error {
	if c.store == nil {
		return nil
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return c.store.SaveCheckpoint(ctx, c.id, data)
}
func (o *Orchestrator) traverse(ctx context.Context, raw string, fields []string, opts model.Traversal) (*model.ScrapeResult, error) {
	state := traversalState{Next: raw, Result: model.ScrapeResult{URL: raw}}
	result := &state.Result
	defer func() { result.Timestamp = time.Now() }()
	source, ok := extractor.Match(raw).(listExtractor)
	if !ok {
		return result, fmt.Errorf("site does not support traversal")
	}
	progress, _ := ctx.Value(checkpointKey{}).(checkpoint)
	if progress.store != nil {
		data, err := progress.store.LoadCheckpoint(ctx, progress.id)
		if err != nil {
			return result, err
		}
		if len(data) > 0 {
			if err := json.Unmarshal(data, &state); err != nil {
				return result, fmt.Errorf("decode checkpoint: %w", err)
			}
		}
	}
	seen := make(map[string]bool)
	for _, item := range state.Items {
		if href, _ := item["url"].(string); href != "" {
			seen[href] = true
		}
	}
	requestFields := fields
	if !slices.Contains(fields, "pages") {
		requestFields = append(slices.Clone(fields), "pages")
	}
	for state.Next != "" && result.Metadata.PagesFetched < max(opts.MaxPages, 1) {
		pageURL := state.Next
		page, err := o.collectPage(ctx, pageURL, requestFields, &result.Metadata)
		if err != nil {
			return result, err
		}
		items, ok := page["item_list"].Value.([]map[string]any)
		if !ok {
			return result, fmt.Errorf("missing item_list")
		}
		result.Metadata.PagesFetched++
		state.Next, err = source.NextPage(pageURL, page)
		if err != nil {
			return result, err
		}
		if result.Fields == nil {
			result.Fields = page
			delete(result.Fields, "item_list")
			if !slices.Contains(fields, "pages") {
				delete(result.Fields, "pages")
			}
		}
		before := len(state.Items)
		for _, item := range items {
			href, _ := item["url"].(string)
			if href != "" {
				link, err := source.DetailURL(pageURL, href)
				if err != nil {
					return result, err
				}
				if seen[link] {
					continue
				}
				seen[link] = true
				item["url"] = link
			}
			state.Items = append(state.Items, item)
		}
		if len(state.Items) == before || state.Next == pageURL {
			state.Next = ""
		}
		if err := progress.save(ctx, &state); err != nil {
			return result, err
		}
	}
	for _, item := range state.Items {
		if result.Metadata.DetailsFetched >= opts.MaxDetails {
			break
		}
		href, _ := item["url"].(string)
		if href == "" || item["detail"] != nil {
			continue
		}
		target, err := source.DetailURL(raw, href)
		if err != nil {
			return result, err
		}
		detail, err := o.collectPage(ctx, target, []string{"detail"}, &result.Metadata)
		if err != nil {
			return result, err
		}
		if detail["detail"].Value == nil {
			return result, fmt.Errorf("missing detail")
		}
		item["detail"] = detail["detail"].Value
		result.Metadata.DetailsFetched++
		if err := progress.save(ctx, &state); err != nil {
			return result, err
		}
	}
	if state.Items == nil {
		state.Items = []map[string]any{}
	}
	result.Fields["item_list"] = model.FieldResult{Name: "item_list", Type: "array", Value: state.Items}
	return result, nil
}

func (o *Orchestrator) collectPage(ctx context.Context, target string, fields []string, meta *model.ResultMeta) (map[string]model.FieldResult, error) {
	if wait, ok := ctx.Value(limitKey{}).(func(context.Context, string) error); ok && meta.PagesFetched > 0 {
		if err := wait(ctx, target); err != nil {
			return nil, err
		}
	}
	page, err := o.executePage(ctx, target, fields)
	if err != nil {
		return nil, err
	}
	if len(page.Errors) > 0 {
		return nil, fmt.Errorf("traversal: %s", page.Errors[0].Message)
	}
	meta.FetchDuration += page.Metadata.FetchDuration
	meta.ExtractDuration += page.Metadata.ExtractDuration
	meta.RetryCount += page.Metadata.RetryCount
	meta.FetcherType = page.Metadata.FetcherType
	return page.Fields, nil
}
