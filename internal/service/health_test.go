package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

func healthResult(url string, n int) *model.ScrapeResult {
	rows := make([]map[string]any, n)
	for i := range rows {
		rows[i] = map[string]any{"i": i}
	}
	return &model.ScrapeResult{URL: url, Fields: map[string]model.FieldResult{"price_list": {Name: "price_list", Value: rows, Type: "array"}}}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setRows(exec *fakeExecutor, n int) {
	exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
		return healthResult(url, n), nil
	}
}

func runHealth(t *testing.T, st store.Store, sched *Scheduler, url string, fields ...string) {
	t.Helper()
	ctx := t.Context()
	id, err := st.EnqueueTask(ctx, &model.Task{URL: url, Fields: fields})
	must(t, err)
	sched.execute(ctx, &model.Task{ID: id, URL: url, Fields: fields})
}

func readSiteHealth(t *testing.T, h http.Handler) []siteHealth {
	t.Helper()
	rr := doReq(t, h, http.MethodGet, "/api/status", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	var body struct {
		Health []siteHealth `json:"site_health"`
	}
	must(t, json.NewDecoder(rr.Body).Decode(&body))
	if body.Health == nil {
		t.Fatal("site_health must be an array")
	}
	return body.Health
}

func healthFor(t *testing.T, all []siteHealth, site string) siteHealth {
	t.Helper()
	i := slices.IndexFunc(all, func(h siteHealth) bool { return h.Site == site })
	if i < 0 || all[i].Warnings == nil {
		t.Fatalf("site_health entry missing or warnings null for %q: %+v", site, all)
	}
	return all[i]
}

func TestStatusSiteHealthGroupsCountsWarningsAndIgnoresTTL(t *testing.T) {
	st := newTestStore(t)
	cnhnbURL := "https://www.cnhnb.com/health/rows"
	cachedURL := "https://www.cnhnb.com/health/cached"
	rouURL := "https://www.roujiaosuo.com/health/rows"
	emptyURL := "https://www.roujiaosuo.com/health/empty"
	must(t, st.SaveResult(t.Context(), healthResult(cachedURL, 4)))

	exec := newFakeExecutor()
	setRows(exec, 4)
	sched := newTestScheduler(t, st, exec, 1)
	h := NewAPI(st, sched).Routes()
	for _, url := range []string{cnhnbURL, cachedURL, rouURL} {
		runHealth(t, st, sched, url, "price_list")
	}
	if exec.callCount(cachedURL) != 0 {
		t.Fatalf("executor calls for TTL hit = %d, want 0", exec.callCount(cachedURL))
	}
	health := readSiteHealth(t, h)
	if len(health) != 2 {
		t.Fatalf("site_health entries = %d, want 2: %+v", len(health), health)
	}
	cnhnb := healthFor(t, health, task.SiteKey(cnhnbURL))
	rou := healthFor(t, health, task.SiteKey(rouURL))
	if cnhnb.Successes != 1 || cnhnb.Failures != 0 || cnhnb.ConsecutiveFailures != 0 || cnhnb.CheckedFields != 1 || cnhnb.MissingFields != 0 || cnhnb.LastCount == nil || *cnhnb.LastCount != 4 || cnhnb.LastSuccess == nil || cnhnb.AverageMS < 0 || len(cnhnb.Warnings) != 0 {
		t.Errorf("cnhnb health = %+v, want one clean success with count 4", cnhnb)
	}
	if rou.Successes != 1 || rou.LastCount == nil || *rou.LastCount != 4 {
		t.Errorf("rou health = %+v, want one success with count 4", rou)
	}

	sched.resultTTL = -time.Second
	setRows(exec, 1)
	runHealth(t, st, sched, cnhnbURL, "price_list")
	setRows(exec, 0)
	runHealth(t, st, sched, emptyURL, "price_list")

	health = readSiteHealth(t, h)
	dropped := healthFor(t, health, task.SiteKey(cnhnbURL))
	if dropped.Successes != 2 || dropped.LastCount == nil || *dropped.LastCount != 1 || !slices.Contains(dropped.Warnings, "row_drop") {
		t.Errorf("row-drop health = %+v, want count 1 and row_drop", dropped)
	}
	empty := healthFor(t, health, task.SiteKey(emptyURL))
	if empty.Successes != 2 || empty.LastCount == nil || *empty.LastCount != 0 || !slices.Contains(empty.Warnings, "empty") || slices.Contains(empty.Warnings, "row_drop") {
		t.Errorf("empty-list health = %+v, want count 0 and only empty warning", empty)
	}
}

func TestStatusSiteHealthMissingFieldsFailuresAndRecovery(t *testing.T) {
	st := newTestStore(t)
	exec := newFakeExecutor()
	setRows(exec, 2)
	sched := newTestScheduler(t, st, exec, 1)
	h := NewAPI(st, sched).Routes()
	missingURL := "https://www.cnhnb.com/health/missing"
	runHealth(t, st, sched, missingURL, "price_list", "avg_price")
	missing := healthFor(t, readSiteHealth(t, h), task.SiteKey(missingURL))
	if missing.Successes != 0 || missing.Failures != 1 || missing.ConsecutiveFailures != 1 || missing.MissingFields != 1 || missing.CheckedFields != 2 || !slices.Contains(missing.Warnings, "missing_fields") || slices.Contains(missing.Warnings, "failures") {
		t.Errorf("missing-field health = %+v", missing)
	}

	failURL := "https://www.roujiaosuo.com/health/fail"
	exec.fn = func(context.Context, string, []string) (*model.ScrapeResult, error) {
		return nil, errors.New("upstream down")
	}
	for attempt := 1; attempt <= 3; attempt++ {
		runHealth(t, st, sched, failURL, "price_list")
		health := healthFor(t, readSiteHealth(t, h), task.SiteKey(failURL))
		if got := slices.Contains(health.Warnings, "failures"); got != (attempt >= 3) {
			t.Errorf("attempt %d failures warning = %v, want %v", attempt, got, attempt >= 3)
		}
	}
	setRows(exec, 3)
	recoveredURL := "https://www.roujiaosuo.com/health/recovered"
	runHealth(t, st, sched, recoveredURL, "price_list")
	recovered := healthFor(t, readSiteHealth(t, h), task.SiteKey(recoveredURL))
	if recovered.Successes != 1 || recovered.Failures != 3 || recovered.ConsecutiveFailures != 0 || recovered.LastCount == nil || *recovered.LastCount != 3 || recovered.LastSuccess == nil || slices.Contains(recovered.Warnings, "failures") {
		t.Errorf("recovered health = %+v", recovered)
	}
}
