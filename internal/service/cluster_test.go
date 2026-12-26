package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/config"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"

	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/roujiaosuo"
)

const (
	clusterTestToken           = "cluster-test-token"
	clusterTestRoujiaosuoURL   = "https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=3&minprice=0&maxprice=0"
	clusterTestQuotesScrollURL = "https://quotes.toscrape.com/scroll"
	clusterTestBrowserSelector = ".quotes .quote .text"
)

type clusterTestFetchOutcome struct {
	page *model.Page
	err  error
}

type clusterTestHTTPResult struct {
	node   string
	status int
	body   []byte
	err    error
}

func newClusterTestHarness(t *testing.T, lease time.Duration) (*Cluster, *httptest.Server) {
	t.Helper()
	cfg := config.Default()
	cfg.Scheduler.SiteInterval = 0
	c, err := NewCluster(clusterTestToken, cfg)
	if err != nil {
		t.Fatalf("NewCluster: %v", err)
	}
	if lease > 0 {
		c.leaseDuration = lease
	}
	server := httptest.NewServer(c.Handler())
	t.Cleanup(server.Close)
	return c, server
}

func clusterTestPostJSON(
	client *http.Client,
	baseURL, token, action string,
	payload workerRequest,
) (int, []byte, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, fmt.Errorf("marshal worker request: %w", err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/internal/worker/"+action, bytes.NewReader(data))
	if err != nil {
		return 0, nil, fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("post %s: %w", action, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read %s response: %w", action, err)
	}
	return resp.StatusCode, body, nil
}

func mustClusterTestPost(
	t *testing.T,
	client *http.Client,
	baseURL, action string,
	payload workerRequest,
) (int, []byte) {
	t.Helper()
	status, body, err := clusterTestPostJSON(client, baseURL, clusterTestToken, action, payload)
	if err != nil {
		t.Fatalf("POST %s: %v", action, err)
	}
	return status, body
}

func mustClusterTestClaim(t *testing.T, client *http.Client, baseURL, node string, browser bool) (int, workerJob) {
	t.Helper()
	status, body := mustClusterTestPost(t, client, baseURL, "claim", workerRequest{
		Node:    node,
		Browser: browser,
	})
	switch status {
	case http.StatusNoContent:
		return status, workerJob{}
	case http.StatusOK:
		var job workerJob
		if err := json.Unmarshal(body, &job); err != nil {
			t.Fatalf("decode claim response %q: %v", body, err)
		}
		return status, job
	default:
		t.Fatalf("claim status = %d, want 200 or 204; body=%s", status, body)
		return status, workerJob{}
	}
}

func startClusterTestFetch(c *Cluster, ctx context.Context, kind, rawURL string) <-chan clusterTestFetchOutcome {
	return startClusterTestFetchWithOptions(c, ctx, kind, rawURL, fetcher.FetchOptions{})
}

func startClusterTestFetchWithOptions(
	c *Cluster,
	ctx context.Context,
	kind, rawURL string,
	opts fetcher.FetchOptions,
) <-chan clusterTestFetchOutcome {
	out := make(chan clusterTestFetchOutcome, 1)
	f := c.Fetcher(kind)
	go func() {
		page, err := f.Fetch(ctx, rawURL, opts)
		out <- clusterTestFetchOutcome{page: page, err: err}
	}()
	return out
}

func awaitClusterTestFetch(t *testing.T, out <-chan clusterTestFetchOutcome) clusterTestFetchOutcome {
	t.Helper()
	select {
	case got := <-out:
		return got
	case <-time.After(3 * time.Second):
		t.Fatal("Fetch did not return within 3s")
		return clusterTestFetchOutcome{}
	}
}

func waitClusterTestStatus(
	t *testing.T,
	c *Cluster,
	description string,
	predicate func(clusterStatus) bool,
) clusterStatus {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := c.Status()
		if predicate(got) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("cluster status did not become %s within 3s; last=%+v", description, got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestClusterRequiresBearerTokenForEveryWorkerEndpoint(t *testing.T) {
	_, server := newClusterTestHarness(t, time.Second)

	for _, action := range []string{"claim", "heartbeat", "complete"} {
		payload := workerRequest{
			Node:        "unknown-node",
			Browser:     false,
			Lease:       "unknown-lease",
			StatusCode:  http.StatusOK,
			ContentType: "text/html",
			Body:        []byte("<html></html>"),
		}
		for _, tc := range []struct {
			name  string
			token string
		}{
			{name: "missing", token: ""},
			{name: "wrong", token: "not-the-cluster-token"},
		} {
			t.Run(action+"/"+tc.name, func(t *testing.T) {
				status, body, err := clusterTestPostJSON(server.Client(), server.URL, tc.token, action, payload)
				if err != nil {
					t.Fatalf("POST %s: %v", action, err)
				}
				if status != http.StatusUnauthorized {
					t.Fatalf("status = %d, want 401; body=%s", status, body)
				}
			})
		}
	}
}

func TestClusterClaimCompleteAndLeaseConflicts(t *testing.T) {
	c, server := newClusterTestHarness(t, 2*time.Second)
	out := startClusterTestFetch(c, context.Background(), "http", clusterTestRoujiaosuoURL)

	waitClusterTestStatus(t, c, "one waiting HTTP task", func(s clusterStatus) bool {
		return s.Waiting == 1 && s.Leased == 0
	})

	status, job := mustClusterTestClaim(t, server.Client(), server.URL, "node-a", false)
	if status != http.StatusOK {
		t.Fatalf("first claim status = %d, want 200", status)
	}
	if job.Lease == "" {
		t.Fatal("claim returned an empty lease")
	}
	if job.URL != clusterTestRoujiaosuoURL {
		t.Fatalf("job.URL = %q, want %q", job.URL, clusterTestRoujiaosuoURL)
	}
	if job.Kind != "http" {
		t.Fatalf("job.Kind = %q, want http", job.Kind)
	}

	waitClusterTestStatus(t, c, "one leased task and one worker", func(s clusterStatus) bool {
		return s.Waiting == 0 && s.Leased == 1 && s.Reassigned == 0 && len(s.Workers) == 1
	})

	status, body := mustClusterTestPost(t, server.Client(), server.URL, "claim", workerRequest{
		Node:    "node-b",
		Browser: false,
	})
	if status != http.StatusNoContent {
		t.Fatalf("second claim while leased: status = %d, want 204; body=%s", status, body)
	}

	for _, tc := range []struct {
		name    string
		payload workerRequest
	}{
		{
			name:    "other node",
			payload: workerRequest{Node: "node-b", Lease: job.Lease},
		},
		{
			name:    "wrong lease",
			payload: workerRequest{Node: "node-a", Lease: "wrong-lease"},
		},
	} {
		t.Run("heartbeat/"+tc.name, func(t *testing.T) {
			status, body := mustClusterTestPost(t, server.Client(), server.URL, "heartbeat", tc.payload)
			if status != http.StatusConflict {
				t.Fatalf("status = %d, want 409; body=%s", status, body)
			}
		})
	}

	status, body = mustClusterTestPost(t, server.Client(), server.URL, "heartbeat", workerRequest{
		Node:  "node-a",
		Lease: job.Lease,
	})
	if status != http.StatusNoContent {
		t.Fatalf("valid heartbeat: status = %d, want 204; body=%s", status, body)
	}

	completion := workerRequest{
		Node:        "node-a",
		Lease:       job.Lease,
		StatusCode:  http.StatusOK,
		ContentType: "text/html; charset=utf-8",
		RetryCount:  2,
		Body:        []byte("<html><body>辣椒行情</body></html>"),
	}
	for _, tc := range []struct {
		name   string
		mutate func(*workerRequest)
	}{
		{
			name: "other node",
			mutate: func(req *workerRequest) {
				req.Node = "node-b"
			},
		},
		{
			name: "wrong lease",
			mutate: func(req *workerRequest) {
				req.Lease = "wrong-lease"
			},
		},
	} {
		t.Run("complete/"+tc.name, func(t *testing.T) {
			bad := completion
			tc.mutate(&bad)
			status, body := mustClusterTestPost(t, server.Client(), server.URL, "complete", bad)
			if status != http.StatusConflict {
				t.Fatalf("status = %d, want 409; body=%s", status, body)
			}
		})
	}

	status, body = mustClusterTestPost(t, server.Client(), server.URL, "complete", completion)
	if status != http.StatusNoContent {
		t.Fatalf("valid complete: status = %d, want 204; body=%s", status, body)
	}
	got := awaitClusterTestFetch(t, out)
	if got.err != nil {
		t.Fatalf("Fetch error = %v", got.err)
	}
	if got.page == nil {
		t.Fatal("Fetch returned nil page")
	}
	if got.page.StatusCode != http.StatusOK {
		t.Errorf("page.StatusCode = %d, want %d", got.page.StatusCode, http.StatusOK)
	}
	if got.page.ContentType != completion.ContentType {
		t.Errorf("page.ContentType = %q, want %q", got.page.ContentType, completion.ContentType)
	}
	if got.page.RawHTML != string(completion.Body) {
		t.Errorf("page.RawHTML = %q, want %q", got.page.RawHTML, completion.Body)
	}
	if got.page.RetryCount != completion.RetryCount {
		t.Errorf("page.RetryCount = %d, want %d", got.page.RetryCount, completion.RetryCount)
	}

	status, body = mustClusterTestPost(t, server.Client(), server.URL, "complete", completion)
	if status != http.StatusConflict {
		t.Fatalf("duplicate complete: status = %d, want 409; body=%s", status, body)
	}

	waitClusterTestStatus(t, c, "no waiting or leased tasks", func(s clusterStatus) bool {
		return s.Waiting == 0 && s.Leased == 0
	})
	status, _ = mustClusterTestClaim(t, server.Client(), server.URL, "node-a", false)
	if status != http.StatusNoContent {
		t.Fatalf("claim after completion: status = %d, want 204", status)
	}
}

func TestClusterConcurrentClaimHasSingleWinner(t *testing.T) {
	c, server := newClusterTestHarness(t, 2*time.Second)
	out := startClusterTestFetch(c, context.Background(), "http", clusterTestRoujiaosuoURL)
	waitClusterTestStatus(t, c, "one waiting task", func(s clusterStatus) bool {
		return s.Waiting == 1
	})

	const workerCount = 8
	start := make(chan struct{})
	results := make(chan clusterTestHTTPResult, workerCount)
	var wg sync.WaitGroup
	for i := range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			node := fmt.Sprintf("node-%d", i)
			status, body, err := clusterTestPostJSON(
				server.Client(),
				server.URL,
				clusterTestToken,
				"claim",
				workerRequest{Node: node, Browser: false},
			)
			results <- clusterTestHTTPResult{node: node, status: status, body: body, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	var winner clusterTestHTTPResult
	wins := 0
	for result := range results {
		if result.err != nil {
			t.Fatalf("concurrent claim from %s: %v", result.node, result.err)
		}
		switch result.status {
		case http.StatusOK:
			wins++
			winner = result
		case http.StatusNoContent:
		default:
			t.Fatalf("concurrent claim from %s: status = %d, want 200 or 204; body=%s",
				result.node, result.status, result.body)
		}
	}
	if wins != 1 {
		t.Fatalf("claim winners = %d, want exactly 1", wins)
	}

	var job workerJob
	if err := json.Unmarshal(winner.body, &job); err != nil {
		t.Fatalf("decode winning job %q: %v", winner.body, err)
	}
	waitClusterTestStatus(t, c, "one leased task", func(s clusterStatus) bool {
		return s.Waiting == 0 && s.Leased == 1
	})

	status, body := mustClusterTestPost(t, server.Client(), server.URL, "complete", workerRequest{
		Node:        winner.node,
		Lease:       job.Lease,
		StatusCode:  http.StatusOK,
		ContentType: "text/html",
		Body:        []byte("ok"),
	})
	if status != http.StatusNoContent {
		t.Fatalf("complete by winner: status = %d, want 204; body=%s", status, body)
	}
	if got := awaitClusterTestFetch(t, out); got.err != nil {
		t.Fatalf("Fetch error = %v", got.err)
	}
}

func TestClusterHTTPNodeDoesNotClaimBrowserTask(t *testing.T) {
	c, server := newClusterTestHarness(t, 2*time.Second)
	out := startClusterTestFetchWithOptions(
		c,
		context.Background(),
		"browser",
		clusterTestQuotesScrollURL,
		fetcher.FetchOptions{WaitSelector: clusterTestBrowserSelector},
	)
	waitClusterTestStatus(t, c, "one waiting browser task", func(s clusterStatus) bool {
		return s.Waiting == 1 && s.Leased == 0
	})

	status, _ := mustClusterTestClaim(t, server.Client(), server.URL, "http-node", false)
	if status != http.StatusNoContent {
		t.Fatalf("HTTP node claim of browser task: status = %d, want 204", status)
	}
	waitClusterTestStatus(t, c, "browser task still waiting after HTTP-only claim", func(s clusterStatus) bool {
		return s.Waiting == 1 && s.Leased == 0
	})

	status, job := mustClusterTestClaim(t, server.Client(), server.URL, "browser-node", true)
	if status != http.StatusOK {
		t.Fatalf("browser node claim: status = %d, want 200", status)
	}
	if job.URL != clusterTestQuotesScrollURL {
		t.Fatalf("job.URL = %q, want %q", job.URL, clusterTestQuotesScrollURL)
	}
	if job.Kind != "browser" {
		t.Fatalf("job.Kind = %q, want browser", job.Kind)
	}
	if job.WaitSelector != clusterTestBrowserSelector {
		t.Fatalf("job.WaitSelector = %q, want %q", job.WaitSelector, clusterTestBrowserSelector)
	}

	html := []byte(`<div class="quotes"><div class="quote"><span class="text">quote</span></div></div>`)
	status, body := mustClusterTestPost(t, server.Client(), server.URL, "complete", workerRequest{
		Node:        "browser-node",
		Lease:       job.Lease,
		StatusCode:  http.StatusOK,
		ContentType: "text/html; charset=utf-8",
		Body:        html,
	})
	if status != http.StatusNoContent {
		t.Fatalf("browser complete: status = %d, want 204; body=%s", status, body)
	}
	got := awaitClusterTestFetch(t, out)
	if got.err != nil {
		t.Fatalf("Fetch error = %v", got.err)
	}
	if got.page == nil || got.page.RawHTML != string(html) {
		t.Fatalf("page = %+v, want RawHTML %q", got.page, html)
	}
}

func TestClusterHeartbeatRenewsLeaseUntilWorkerStops(t *testing.T) {
	c, server := newClusterTestHarness(t, 400*time.Millisecond)
	out := startClusterTestFetch(c, context.Background(), "http", clusterTestRoujiaosuoURL)
	waitClusterTestStatus(t, c, "one waiting task", func(s clusterStatus) bool {
		return s.Waiting == 1
	})

	status, job := mustClusterTestClaim(t, server.Client(), server.URL, "node-a", false)
	if status != http.StatusOK {
		t.Fatalf("claim status = %d, want 200", status)
	}

	for range 8 {
		time.Sleep(65 * time.Millisecond)
		status, body := mustClusterTestPost(t, server.Client(), server.URL, "heartbeat", workerRequest{
			Node:  "node-a",
			Lease: job.Lease,
		})
		if status != http.StatusNoContent {
			t.Fatalf("heartbeat during lease: status = %d, want 204; body=%s", status, body)
		}
	}

	renewed := c.Status()
	if renewed.Waiting != 0 || renewed.Leased != 1 || renewed.Reassigned != 0 {
		t.Fatalf("after heartbeats status = %+v, want waiting=0 leased=1 reassigned=0", renewed)
	}

	waitClusterTestStatus(t, c, "heartbeat-renewed lease to expire and be reassigned", func(s clusterStatus) bool {
		return s.Waiting == 1 && s.Leased == 0 && s.Reassigned >= 1
	})

	status, newJob := mustClusterTestClaim(t, server.Client(), server.URL, "node-b", false)
	if status != http.StatusOK {
		t.Fatalf("claim after heartbeat stopped: status = %d, want 200", status)
	}
	status, body := mustClusterTestPost(t, server.Client(), server.URL, "complete", workerRequest{
		Node:        "node-b",
		Lease:       newJob.Lease,
		StatusCode:  http.StatusOK,
		ContentType: "text/html",
		Body:        []byte("after renewed lease"),
	})
	if status != http.StatusNoContent {
		t.Fatalf("complete after renewed lease: status = %d, want 204; body=%s", status, body)
	}
	if got := awaitClusterTestFetch(t, out); got.err != nil {
		t.Fatalf("Fetch error = %v", got.err)
	}
}

func TestClusterExpiredLeaseIsReassignedAndStaleWorkerRejected(t *testing.T) {
	c, server := newClusterTestHarness(t, 180*time.Millisecond)
	out := startClusterTestFetch(c, context.Background(), "http", clusterTestRoujiaosuoURL)
	waitClusterTestStatus(t, c, "one waiting task", func(s clusterStatus) bool {
		return s.Waiting == 1
	})

	status, oldJob := mustClusterTestClaim(t, server.Client(), server.URL, "node-old", false)
	if status != http.StatusOK {
		t.Fatalf("initial claim status = %d, want 200", status)
	}
	waitClusterTestStatus(t, c, "abandoned lease to be reassigned", func(s clusterStatus) bool {
		return s.Waiting == 1 && s.Leased == 0 && s.Reassigned >= 1
	})

	status, body := mustClusterTestPost(t, server.Client(), server.URL, "heartbeat", workerRequest{
		Node:  "node-old",
		Lease: oldJob.Lease,
	})
	if status != http.StatusConflict {
		t.Fatalf("stale heartbeat: status = %d, want 409; body=%s", status, body)
	}
	status, body = mustClusterTestPost(t, server.Client(), server.URL, "complete", workerRequest{
		Node:       "node-old",
		Lease:      oldJob.Lease,
		StatusCode: http.StatusOK,
		Body:       []byte("late"),
	})
	if status != http.StatusConflict {
		t.Fatalf("stale complete: status = %d, want 409; body=%s", status, body)
	}

	status, newJob := mustClusterTestClaim(t, server.Client(), server.URL, "node-new", false)
	if status != http.StatusOK {
		t.Fatalf("reclaim status = %d, want 200", status)
	}
	if newJob.URL != clusterTestRoujiaosuoURL {
		t.Fatalf("reclaimed job.URL = %q, want %q", newJob.URL, clusterTestRoujiaosuoURL)
	}
	if newJob.Lease == "" || newJob.Lease == oldJob.Lease {
		t.Fatalf("reclaimed lease = %q, old lease = %q; want a new non-empty lease",
			newJob.Lease, oldJob.Lease)
	}

	status, body = mustClusterTestPost(t, server.Client(), server.URL, "complete", workerRequest{
		Node:        "node-new",
		Lease:       newJob.Lease,
		StatusCode:  http.StatusOK,
		ContentType: "text/html",
		Body:        []byte("reassigned"),
	})
	if status != http.StatusNoContent {
		t.Fatalf("complete after reassignment: status = %d, want 204; body=%s", status, body)
	}
	got := awaitClusterTestFetch(t, out)
	if got.err != nil {
		t.Fatalf("Fetch error = %v", got.err)
	}
	if got.page == nil || got.page.RawHTML != "reassigned" {
		t.Fatalf("page = %+v, want RawHTML %q", got.page, "reassigned")
	}
}

func TestClusterCanceledFetchRemovesTaskAndInvalidatesLease(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		c, server := newClusterTestHarness(t, time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		out := startClusterTestFetch(c, ctx, "http", clusterTestRoujiaosuoURL)
		waitClusterTestStatus(t, c, "one waiting task", func(s clusterStatus) bool {
			return s.Waiting == 1
		})

		cancel()
		got := awaitClusterTestFetch(t, out)
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("Fetch error = %v, want context.Canceled", got.err)
		}
		waitClusterTestStatus(t, c, "canceled waiting task to be removed", func(s clusterStatus) bool {
			return s.Waiting == 0 && s.Leased == 0
		})
		status, _ := mustClusterTestClaim(t, server.Client(), server.URL, "node-a", false)
		if status != http.StatusNoContent {
			t.Fatalf("claim after cancel: status = %d, want 204", status)
		}
	})

	t.Run("leased", func(t *testing.T) {
		c, server := newClusterTestHarness(t, time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		out := startClusterTestFetch(c, ctx, "http", clusterTestRoujiaosuoURL)
		waitClusterTestStatus(t, c, "one waiting task", func(s clusterStatus) bool {
			return s.Waiting == 1
		})

		status, job := mustClusterTestClaim(t, server.Client(), server.URL, "node-a", false)
		if status != http.StatusOK {
			t.Fatalf("claim status = %d, want 200", status)
		}
		cancel()
		got := awaitClusterTestFetch(t, out)
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("Fetch error = %v, want context.Canceled", got.err)
		}
		waitClusterTestStatus(t, c, "canceled leased task to be removed", func(s clusterStatus) bool {
			return s.Waiting == 0 && s.Leased == 0
		})

		status, body := mustClusterTestPost(t, server.Client(), server.URL, "heartbeat", workerRequest{
			Node:  "node-a",
			Lease: job.Lease,
		})
		if status != http.StatusConflict {
			t.Fatalf("heartbeat after cancel: status = %d, want 409; body=%s", status, body)
		}
		status, body = mustClusterTestPost(t, server.Client(), server.URL, "complete", workerRequest{
			Node:       "node-a",
			Lease:      job.Lease,
			StatusCode: http.StatusOK,
			Body:       []byte("too late"),
		})
		if status != http.StatusConflict {
			t.Fatalf("complete after cancel: status = %d, want 409; body=%s", status, body)
		}
	})
}

func TestClusterPropagatesWorkerError(t *testing.T) {
	c, server := newClusterTestHarness(t, time.Second)
	out := startClusterTestFetch(c, context.Background(), "http", clusterTestRoujiaosuoURL)
	waitClusterTestStatus(t, c, "one waiting task", func(s clusterStatus) bool {
		return s.Waiting == 1
	})

	status, job := mustClusterTestClaim(t, server.Client(), server.URL, "node-a", false)
	if status != http.StatusOK {
		t.Fatalf("claim status = %d, want 200", status)
	}
	const workerError = "upstream returned HTTP 503"
	status, body := mustClusterTestPost(t, server.Client(), server.URL, "complete", workerRequest{
		Node:  "node-a",
		Lease: job.Lease,
		Error: workerError,
	})
	if status != http.StatusNoContent {
		t.Fatalf("error complete status = %d, want 204; body=%s", status, body)
	}

	got := awaitClusterTestFetch(t, out)
	if got.err == nil {
		t.Fatal("Fetch error = nil, want propagated worker error")
	}
	if !strings.Contains(got.err.Error(), workerError) {
		t.Fatalf("Fetch error = %q, want it to contain %q", got.err, workerError)
	}
	waitClusterTestStatus(t, c, "failed task to leave cluster", func(s clusterStatus) bool {
		return s.Waiting == 0 && s.Leased == 0
	})
}

type clusterTestWorkerRun struct {
	cancel  context.CancelFunc
	done    chan error
	stopped bool
}

func startClusterTestRunWorker(
	t *testing.T,
	coordinator, node string,
	browser fetcher.Fetcher,
) *clusterTestWorkerRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunWorker(ctx, WorkerConfig{
			Coordinator: coordinator,
			Name:        node,
			Token:       clusterTestToken,
			Browser:     browser,
		})
	}()
	run := &clusterTestWorkerRun{cancel: cancel, done: done}
	t.Cleanup(func() { run.stop(t) })
	return run
}

func (r *clusterTestWorkerRun) stop(t *testing.T) {
	t.Helper()
	if r.stopped {
		return
	}
	r.cancel()
	select {
	case err := <-r.done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("RunWorker error = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("RunWorker did not stop after context cancel")
	}
	r.stopped = true
}

func TestRunWorkerInteroperatesWithClusterHandlerAndHTTPExtractor(t *testing.T) {
	const (
		responseType = "text/html; charset=utf-8"
		responseBody = "<html><body>local extractor response</body></html>"
	)
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ok" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", responseType)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, responseBody)
	}))
	t.Cleanup(target.Close)

	c, server := newClusterTestHarness(t, 2*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out := startClusterTestFetch(c, ctx, "http", target.URL+"/ok")
	waitClusterTestStatus(t, c, "one HTTP task for RunWorker", func(s clusterStatus) bool {
		return s.Waiting == 1 && s.Leased == 0
	})

	worker := startClusterTestRunWorker(t, server.URL, "interop-http", nil)
	got := awaitClusterTestFetch(t, out)
	if got.err != nil {
		t.Fatalf("Fetch error = %v", got.err)
	}
	if got.page == nil {
		t.Fatal("Fetch returned nil page")
	}
	if got.page.StatusCode != http.StatusOK {
		t.Errorf("page.StatusCode = %d, want %d", got.page.StatusCode, http.StatusOK)
	}
	if got.page.ContentType != responseType {
		t.Errorf("page.ContentType = %q, want %q", got.page.ContentType, responseType)
	}
	if got.page.RawHTML != responseBody {
		t.Errorf("page.RawHTML = %q, want %q", got.page.RawHTML, responseBody)
	}
	if hits.Load() != 1 {
		t.Fatalf("local target hits = %d, want 1", hits.Load())
	}
	waitClusterTestStatus(t, c, "completed HTTP task", func(s clusterStatus) bool {
		return s.Waiting == 0 && s.Leased == 0
	})
	worker.stop(t)
}

func TestRunWorkerInteroperatesWithClusterHandlerAndBrowserStub(t *testing.T) {
	const renderedHTML = `<div class="quotes"><div class="quote">rendered</div></div>`
	browser := &workerTestBrowser{page: &model.Page{
		StatusCode:  http.StatusOK,
		ContentType: "text/html",
		RawHTML:     renderedHTML,
		RetryCount:  1,
	}}

	c, server := newClusterTestHarness(t, 2*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out := startClusterTestFetchWithOptions(
		c,
		ctx,
		"browser",
		clusterTestQuotesScrollURL,
		fetcher.FetchOptions{WaitSelector: clusterTestBrowserSelector},
	)
	waitClusterTestStatus(t, c, "one browser task for RunWorker", func(s clusterStatus) bool {
		return s.Waiting == 1 && s.Leased == 0
	})

	worker := startClusterTestRunWorker(t, server.URL, "interop-browser", browser)
	got := awaitClusterTestFetch(t, out)
	if got.err != nil {
		t.Fatalf("Fetch error = %v", got.err)
	}
	if got.page == nil {
		t.Fatal("Fetch returned nil page")
	}
	if got.page.RawHTML != renderedHTML || got.page.RetryCount != 1 {
		t.Fatalf("page = %+v, want rendered HTML and retry count 1", got.page)
	}

	calls := browser.snapshot()
	if len(calls) != 1 {
		t.Fatalf("browser calls = %d, want 1", len(calls))
	}
	if calls[0].rawURL != clusterTestQuotesScrollURL {
		t.Errorf("browser rawURL = %q, want %q", calls[0].rawURL, clusterTestQuotesScrollURL)
	}
	if calls[0].opts.WaitSelector != clusterTestBrowserSelector {
		t.Errorf("browser WaitSelector = %q, want %q", calls[0].opts.WaitSelector, clusterTestBrowserSelector)
	}
	worker.stop(t)
}

func TestClusterClaimEnforcesSiteIntervalAtDeterministicTime(t *testing.T) {
	const interval = 30 * time.Second
	cfg := config.Default()
	cfg.Scheduler.SiteInterval = interval
	c, err := NewCluster(clusterTestToken, cfg)
	if err != nil {
		t.Fatalf("NewCluster: %v", err)
	}

	const (
		firstRoujiaosuo = clusterTestRoujiaosuoURL
		nextRoujiaosuo  = "https://www.roujiaosuo.com/mall/show/18181/"
	)
	c.pages = []*pendingPage{
		{job: workerJob{URL: firstRoujiaosuo, Kind: "http", Timeout: time.Second}},
		{job: workerJob{URL: nextRoujiaosuo, Kind: "http", Timeout: time.Second}},
		{job: workerJob{URL: clusterTestQuotesScrollURL, Kind: "browser", Timeout: time.Second}},
	}
	now := time.Unix(1_800_000_000, 0)

	status, firstJob := c.claim(workerRequest{Node: "http-a"}, now)
	if status != http.StatusOK {
		t.Fatalf("first same-site claim status = %d, want 200", status)
	}
	if firstJob == nil || firstJob.URL != firstRoujiaosuo {
		t.Fatalf("first same-site job = %+v, want URL %q", firstJob, firstRoujiaosuo)
	}

	tooEarly := now.Add(interval - time.Nanosecond)
	status, job := c.claim(workerRequest{Node: "http-b"}, tooEarly)
	if status != http.StatusNoContent || job != nil {
		t.Fatalf("early same-site claim = status %d, job %+v; want 204 with no job", status, job)
	}

	status, otherSite := c.claim(workerRequest{Node: "browser-a", Browser: true}, tooEarly)
	if status != http.StatusOK {
		t.Fatalf("other-site claim status = %d, want 200", status)
	}
	if otherSite == nil || otherSite.URL != clusterTestQuotesScrollURL {
		t.Fatalf("other-site job = %+v, want URL %q", otherSite, clusterTestQuotesScrollURL)
	}

	status, secondJob := c.claim(workerRequest{Node: "http-b"}, now.Add(interval))
	if status != http.StatusOK {
		t.Fatalf("claim at interval boundary status = %d, want 200", status)
	}
	if secondJob == nil || secondJob.URL != nextRoujiaosuo {
		t.Fatalf("claim at interval boundary job = %+v, want URL %q", secondJob, nextRoujiaosuo)
	}
	if secondJob.Lease == "" || secondJob.Lease == firstJob.Lease {
		t.Fatalf("second lease = %q, first lease = %q; want distinct non-empty leases",
			secondJob.Lease, firstJob.Lease)
	}
}

func TestClusterWorkerEndpointsRejectSecondJSONValue(t *testing.T) {
	c, server := newClusterTestHarness(t, time.Second)
	firstValue, err := json.Marshal(workerRequest{
		Node:        "node-a",
		Lease:       "missing-lease",
		StatusCode:  http.StatusOK,
		ContentType: "text/html",
		Body:        []byte("ok"),
	})
	if err != nil {
		t.Fatalf("marshal worker request: %v", err)
	}
	payload := append(append(append([]byte(nil), firstValue...), ' '), []byte(`{"unexpected":true}`)...)

	for _, action := range []string{"claim", "heartbeat", "complete"} {
		t.Run(action, func(t *testing.T) {
			req, err := http.NewRequest(
				http.MethodPost,
				server.URL+"/internal/worker/"+action,
				bytes.NewReader(payload),
			)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Authorization", "Bearer "+clusterTestToken)
			req.Header.Set("Content-Type", "application/json")
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatalf("POST %s: %v", action, err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read %s response: %v", action, err)
			}
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", resp.StatusCode, body)
			}
		})
	}

	if got := c.Status(); len(got.Workers) != 0 {
		t.Fatalf("rejected requests registered workers: %+v", got.Workers)
	}
}
