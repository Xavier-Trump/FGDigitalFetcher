package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

type workerTestExtractor struct{}

func (workerTestExtractor) Match(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if !strings.EqualFold(u.Hostname(), "127.0.0.1") {
		return false
	}
	switch u.Path {
	case "/ok", "/redir-same", "/redir-forbidden", "/redir-other":
		return true
	default:
		return false
	}
}

func (workerTestExtractor) FetcherType() extractor.FetcherType { return extractor.FetcherHTTP }

func (workerTestExtractor) Extract(page *model.Page, fields []string) (map[string]any, error) {
	return map[string]any{}, nil
}

func (workerTestExtractor) RateLimit() time.Duration { return 0 }

func (workerTestExtractor) AuthProvider() extractor.AuthProvider { return nil }

func init() { extractor.Register(workerTestExtractor{}) }

type workerTestBrowserCall struct {
	rawURL string
	opts   fetcher.FetchOptions
}

type workerTestBrowser struct {
	mu    sync.Mutex
	calls []workerTestBrowserCall
	page  *model.Page
	err   error
}

func (b *workerTestBrowser) Name() string { return "browser" }

func (b *workerTestBrowser) Fetch(ctx context.Context, rawURL string, opts fetcher.FetchOptions) (*model.Page, error) {
	b.mu.Lock()
	b.calls = append(b.calls, workerTestBrowserCall{rawURL: rawURL, opts: opts})
	b.mu.Unlock()
	if b.page == nil && b.err == nil {
		return &model.Page{URL: rawURL, StatusCode: http.StatusOK, ContentType: "text/html", RawHTML: "<html></html>"}, nil
	}
	return b.page, b.err
}

func (b *workerTestBrowser) snapshot() []workerTestBrowserCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]workerTestBrowserCall(nil), b.calls...)
}

type workerTestCoordinator struct {
	t        *testing.T
	token    string
	server   *httptest.Server
	respond  func(http.ResponseWriter, *http.Request, string, workerRequest)
	mu       sync.Mutex
	requests map[string][]workerRequest
	raw      map[string][]string
	auth     map[string][]string
}

func newWorkerTestCoordinator(t *testing.T, token string, respond func(http.ResponseWriter, *http.Request, string, workerRequest)) *workerTestCoordinator {
	t.Helper()
	c := &workerTestCoordinator{
		t:        t,
		token:    token,
		respond:  respond,
		requests: make(map[string][]workerRequest),
		raw:      make(map[string][]string),
		auth:     make(map[string][]string),
	}
	c.server = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.server.Close)
	return c
}

func (c *workerTestCoordinator) serve(w http.ResponseWriter, r *http.Request) {
	action := strings.TrimPrefix(r.URL.Path, "/internal/worker/")
	if action == r.URL.Path || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	var req workerRequest
	decodeErr := json.Unmarshal(raw, &req)

	c.mu.Lock()
	c.requests[action] = append(c.requests[action], req)
	c.raw[action] = append(c.raw[action], string(raw))
	c.auth[action] = append(c.auth[action], r.Header.Get("Authorization"))
	c.mu.Unlock()

	if decodeErr != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+c.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if c.respond != nil {
		c.respond(w, r, action, req)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *workerTestCoordinator) snapshot(action string) []workerRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]workerRequest(nil), c.requests[action]...)
}

func (c *workerTestCoordinator) rawSnapshot(action string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.raw[action]...)
}

func (c *workerTestCoordinator) authSnapshot(action string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.auth[action]...)
}

func (c *workerTestCoordinator) count(action string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.requests[action])
}

func waitWorkerTestCount(t *testing.T, c *workerTestCoordinator, action string, want int, timeout time.Duration) []workerRequest {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		reqs := c.snapshot(action)
		if len(reqs) >= want {
			return reqs
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d %s requests, got %d", want, action, len(reqs))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func writeWorkerTestJob(w http.ResponseWriter, job workerJob) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(job)
}

func startWorkerTest(t *testing.T, cfg WorkerConfig) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- RunWorker(ctx, cfg) }()
	return cancel, errCh
}

func stopWorkerTest(t *testing.T, cancel context.CancelFunc, errCh <-chan error, wantCanceled bool) {
	t.Helper()
	cancel()
	select {
	case err := <-errCh:
		if wantCanceled && !errors.Is(err, context.Canceled) {
			t.Errorf("RunWorker error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunWorker did not stop after context cancel")
	}
}

func newWorkerTestBlockingServer(t *testing.T) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	canceled := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		once.Do(func() { close(canceled) })
	}))
	t.Cleanup(srv.Close)
	return srv, canceled
}

func TestWorkerConfigValidation(t *testing.T) {
	cases := []struct {
		name string
		cfg  WorkerConfig
		want string
	}{
		{name: "bad name", cfg: WorkerConfig{Coordinator: "http://127.0.0.1:1", Name: "bad name", Token: "secret"}, want: "name"},
		{name: "empty token", cfg: WorkerConfig{Coordinator: "http://127.0.0.1:1", Name: "worker-1"}, want: "token"},
		{name: "token whitespace", cfg: WorkerConfig{Coordinator: "http://127.0.0.1:1", Name: "worker-1", Token: "bad token"}, want: "token"},
		{name: "remote http", cfg: WorkerConfig{Coordinator: "http://example.com", Name: "worker-1", Token: "secret"}, want: "https"},
		{name: "unsupported scheme", cfg: WorkerConfig{Coordinator: "ftp://example.com", Name: "worker-1", Token: "secret"}, want: "scheme"},
		{name: "query", cfg: WorkerConfig{Coordinator: "http://127.0.0.1:1/?x=1", Name: "worker-1", Token: "secret"}, want: "query"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newWorker(tc.cfg)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("newWorker error = %v, want containing %q", err, tc.want)
			}
		})
	}

	for _, base := range []string{
		"http://127.0.0.1:8080",
		"http://localhost:8080",
		"http://[::1]:8080",
		"https://coordinator.example.com",
	} {
		w, err := newWorker(WorkerConfig{Coordinator: base, Name: "worker-1", Token: "secret"})
		if err != nil {
			t.Fatalf("newWorker(%q): %v", base, err)
		}
		if w.client.Transport != nil {
			t.Errorf("coordinator client uses custom transport, want system default")
		}
		if err := w.client.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
			t.Errorf("CheckRedirect = %v, want ErrUseLastResponse", err)
		}
	}

	w, err := newWorker(WorkerConfig{Coordinator: "http://127.0.0.1:8080/base/", Name: "worker-1", Token: "secret"})
	if err != nil {
		t.Fatalf("newWorker with base path: %v", err)
	}
	if want := "http://127.0.0.1:8080/base/internal/worker/claim"; w.claimURL != want {
		t.Errorf("claimURL = %q, want %q", w.claimURL, want)
	}
}

func TestRunWorkerRejectsUnauthorizedClaimWithoutRetry(t *testing.T) {
	coord := newWorkerTestCoordinator(t, "secret", func(w http.ResponseWriter, _ *http.Request, _ string, _ workerRequest) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err := RunWorker(ctx, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: "wrong"})
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunWorker error = %v, want auth failure", err)
	}
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("RunWorker error = %v, want HTTP 401", err)
	}
	if got := coord.count("claim"); got != 1 {
		t.Fatalf("claim requests = %d, want 1", got)
	}
}

func TestRunWorkerRejectsForbiddenClaimWithoutRetry(t *testing.T) {
	coord := newWorkerTestCoordinator(t, "secret", func(w http.ResponseWriter, _ *http.Request, _ string, _ workerRequest) {
		w.WriteHeader(http.StatusForbidden)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err := RunWorker(ctx, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: "secret"})
	if err == nil || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "403") {
		t.Fatalf("RunWorker error = %v, want HTTP 403", err)
	}
	if got := coord.count("claim"); got != 1 {
		t.Fatalf("claim requests = %d, want 1", got)
	}
}

func TestRunWorkerHTTPJobCompletesWithOriginalBodyAndNoSecrets(t *testing.T) {
	const (
		token     = "worker-secret-token"
		htmlBody  = "<html><body>ok</body></html>"
		contentTy = "text/html; charset=utf-8"
	)
	var (
		targetHits atomic.Int32
		seenMu     sync.Mutex
		seenAuth   string
		seenCookie string
	)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		seenMu.Lock()
		seenAuth = r.Header.Get("Authorization")
		seenCookie = r.Header.Get("Cookie")
		seenMu.Unlock()
		select {
		case <-time.After(180 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", contentTy)
		w.Header().Set("Set-Cookie", "session=secretcookie; Path=/")
		w.Header().Set("X-Secret", "topsecret")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, htmlBody)
	}))
	t.Cleanup(target.Close)

	job := workerJob{
		Lease:       "lease-http",
		URL:         target.URL + "/ok",
		Kind:        "http",
		HeartbeatMS: 15,
		Timeout:     2 * time.Second,
	}
	var claims atomic.Int32
	coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, _ *http.Request, action string, _ workerRequest) {
		switch action {
		case "claim":
			if claims.Add(1) == 1 {
				writeWorkerTestJob(w, job)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})

	cancel, errCh := startWorkerTest(t, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token})
	completes := waitWorkerTestCount(t, coord, "complete", 1, 5*time.Second)
	heartbeats := coord.snapshot("heartbeat")
	stopWorkerTest(t, cancel, errCh, true)

	claimsSeen := coord.snapshot("claim")
	if len(claimsSeen) == 0 || claimsSeen[0].Node != "worker-1" || claimsSeen[0].Browser {
		t.Fatalf("claim request = %+v, want node worker-1 and browser=false", claimsSeen)
	}
	for _, got := range coord.authSnapshot("claim") {
		if got != "Bearer "+token {
			t.Fatalf("claim Authorization = %q, want bearer token", got)
		}
	}
	if len(heartbeats) < 2 {
		t.Fatalf("heartbeat requests = %d, want at least 2 while job is active", len(heartbeats))
	}
	for _, hb := range heartbeats {
		if hb.Node != "worker-1" || hb.Lease != job.Lease {
			t.Fatalf("heartbeat request = %+v, want node and lease", hb)
		}
	}

	complete := completes[0]
	if complete.Node != "worker-1" || complete.Lease != job.Lease {
		t.Fatalf("complete identity = %+v", complete)
	}
	if complete.Error != "" || string(complete.Body) != htmlBody {
		t.Fatalf("complete error=%q body=%q, want original HTML", complete.Error, complete.Body)
	}
	if complete.StatusCode != http.StatusOK || complete.ContentType != contentTy || complete.RetryCount != 0 {
		t.Fatalf("complete metadata = %+v", complete)
	}
	rawComplete := coord.rawSnapshot("complete")[0]
	for _, secret := range []string{"secretcookie", "topsecret", token, "Authorization", "Cookie"} {
		if strings.Contains(rawComplete, secret) {
			t.Errorf("complete payload leaked %q: %s", secret, rawComplete)
		}
	}

	if targetHits.Load() != 1 {
		t.Fatalf("target hits = %d, want 1", targetHits.Load())
	}
	seenMu.Lock()
	defer seenMu.Unlock()
	if seenAuth != "" || seenCookie != "" {
		t.Fatalf("target received Authorization=%q Cookie=%q, want none", seenAuth, seenCookie)
	}
}

func TestRunWorkerBrowserJobPassesOptionsAndRetryCount(t *testing.T) {
	const token = "worker-secret-token"
	browser := &workerTestBrowser{page: &model.Page{
		StatusCode:  http.StatusOK,
		ContentType: "text/html",
		RawHTML:     "<html>rendered</html>",
		RetryCount:  2,
	}}
	job := workerJob{
		Lease:        "lease-browser",
		URL:          "https://quotes.toscrape.com/scroll",
		Kind:         "browser",
		WaitSelector: ".quotes .quote .text",
		HeartbeatMS:  1000,
		MaxRetries:   2,
		Timeout:      1500 * time.Millisecond,
	}
	var claims atomic.Int32
	coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, _ *http.Request, action string, _ workerRequest) {
		if action == "claim" && claims.Add(1) == 1 {
			writeWorkerTestJob(w, job)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	cancel, errCh := startWorkerTest(t, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token, Browser: browser})
	completes := waitWorkerTestCount(t, coord, "complete", 1, 5*time.Second)
	stopWorkerTest(t, cancel, errCh, true)

	claimsSeen := coord.snapshot("claim")
	if len(claimsSeen) == 0 || !claimsSeen[0].Browser {
		t.Fatalf("claim request = %+v, want browser=true", claimsSeen)
	}
	calls := browser.snapshot()
	if len(calls) != 1 {
		t.Fatalf("browser calls = %d, want 1", len(calls))
	}
	if calls[0].rawURL != job.URL {
		t.Fatalf("browser url = %q, want %q", calls[0].rawURL, job.URL)
	}
	if calls[0].opts.WaitSelector != job.WaitSelector || calls[0].opts.Timeout != job.Timeout {
		t.Fatalf("browser opts = %+v, want wait selector and timeout", calls[0].opts)
	}
	if len(calls[0].opts.Headers) != 0 || len(calls[0].opts.Cookies) != 0 {
		t.Fatalf("browser opts leaked headers/cookies: %+v", calls[0].opts)
	}

	complete := completes[0]
	if complete.Error != "" || string(complete.Body) != "<html>rendered</html>" {
		t.Fatalf("complete = %+v", complete)
	}
	if complete.StatusCode != http.StatusOK || complete.ContentType != "text/html" || complete.RetryCount != 2 {
		t.Fatalf("complete metadata = %+v, want status/content type/retry count", complete)
	}
}

func TestRunWorkerRejectsDisallowedJobsWithoutFetching(t *testing.T) {
	const token = "worker-secret-token"
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = io.WriteString(w, "<html>should not fetch</html>")
	}))
	t.Cleanup(target.Close)

	browser := &workerTestBrowser{}
	jobs := []workerJob{
		{Lease: "bad-1", URL: "https://example.com/not-allowed", Kind: "http", HeartbeatMS: 1000, Timeout: time.Second},
		{Lease: "bad-2", URL: target.URL + "/ok", Kind: "ftp", HeartbeatMS: 1000, Timeout: time.Second},
		{Lease: "bad-3", URL: "", Kind: "http", HeartbeatMS: 1000, Timeout: time.Second},
		{Lease: "bad-4", URL: target.URL + "/ok", Kind: "browser", HeartbeatMS: 1000, Timeout: time.Second},
	}
	var claims atomic.Int32
	coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, _ *http.Request, action string, _ workerRequest) {
		if action == "claim" {
			i := int(claims.Add(1)) - 1
			if i < len(jobs) {
				writeWorkerTestJob(w, jobs[i])
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})

	cancel, errCh := startWorkerTest(t, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token, Browser: browser})
	completes := waitWorkerTestCount(t, coord, "complete", len(jobs), 5*time.Second)
	stopWorkerTest(t, cancel, errCh, true)

	for i, complete := range completes {
		if complete.Lease != jobs[i].Lease {
			t.Errorf("complete[%d].Lease = %q, want %q", i, complete.Lease, jobs[i].Lease)
		}
		if complete.Error == "" || len(complete.Body) != 0 || complete.StatusCode != 0 {
			t.Errorf("complete[%d] = %+v, want error-only response", i, complete)
		}
	}
	if len(browser.snapshot()) != 0 || targetHits.Load() != 0 {
		t.Fatalf("disallowed job fetched: browser=%d target=%d", len(browser.snapshot()), targetHits.Load())
	}

	t.Run("browser not configured", func(t *testing.T) {
		coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, _ *http.Request, action string, _ workerRequest) {
			if action == "claim" {
				writeWorkerTestJob(w, workerJob{
					Lease:       "bad-browser",
					URL:         "https://quotes.toscrape.com/scroll",
					Kind:        "browser",
					HeartbeatMS: 1000,
					Timeout:     time.Second,
				})
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			errCh <- RunWorker(ctx, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token})
		}()
		completes := waitWorkerTestCount(t, coord, "complete", 1, 5*time.Second)
		stopWorkerTest(t, cancel, errCh, true)
		if completes[0].Error == "" || !strings.Contains(completes[0].Error, "browser") {
			t.Fatalf("complete error = %q, want browser not configured", completes[0].Error)
		}
	})
}

func TestRunWorkerReportsShortErrorsForOversizedOrInvalidPages(t *testing.T) {
	const token = "worker-secret-token"
	cases := []struct {
		name     string
		page     *model.Page
		fetchErr error
		want     string
	}{
		{
			name: "body exceeds limit",
			page: &model.Page{
				StatusCode:  http.StatusOK,
				ContentType: "text/html",
				RawHTML:     strings.Repeat("x", workerMaxPageBytes+1),
			},
			want: "10MB",
		},
		{
			name: "content type exceeds limit",
			page: &model.Page{
				StatusCode:  http.StatusOK,
				ContentType: strings.Repeat("a", workerMaxContentBytes+1),
				RawHTML:     "<html>ok</html>",
			},
			want: "content type",
		},
		{
			name: "unexpected status",
			page: &model.Page{
				StatusCode:  http.StatusBadGateway,
				ContentType: "text/html",
				RawHTML:     "<html>bad</html>",
			},
			want: "status",
		},
		{
			name:     "long fetch error truncated",
			fetchErr: errors.New("fetch failed: " + strings.Repeat("e", workerMaxErrorBytes+1000)),
			want:     "...",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			browser := &workerTestBrowser{page: tc.page, err: tc.fetchErr}
			job := workerJob{
				Lease:       "lease-short-error",
				URL:         "https://quotes.toscrape.com/scroll",
				Kind:        "browser",
				HeartbeatMS: 1000,
				Timeout:     time.Second,
			}
			var claims atomic.Int32
			coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, _ *http.Request, action string, _ workerRequest) {
				if action == "claim" && claims.Add(1) == 1 {
					writeWorkerTestJob(w, job)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})

			cancel, errCh := startWorkerTest(t, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token, Browser: browser})
			completes := waitWorkerTestCount(t, coord, "complete", 1, 5*time.Second)
			stopWorkerTest(t, cancel, errCh, true)

			complete := completes[0]
			if complete.Error == "" || !strings.Contains(complete.Error, tc.want) {
				t.Fatalf("complete error = %q, want containing %q", complete.Error, tc.want)
			}
			if len(complete.Error) > workerMaxErrorBytes {
				t.Fatalf("complete error length = %d, want <= %d", len(complete.Error), workerMaxErrorBytes)
			}
			if len(complete.Body) != 0 || complete.StatusCode != 0 || complete.ContentType != "" {
				t.Fatalf("complete leaked invalid page fields: %+v", complete)
			}
		})
	}
}

func TestRunWorkerHeartbeatExpiryCancelsFetchAndSkipsComplete(t *testing.T) {
	const token = "worker-secret-token"
	target, fetchCanceled := newWorkerTestBlockingServer(t)
	var claims atomic.Int32
	coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, _ *http.Request, action string, _ workerRequest) {
		switch action {
		case "claim":
			if claims.Add(1) == 1 {
				writeWorkerTestJob(w, workerJob{
					Lease:       "lease-expired",
					URL:         target.URL + "/ok",
					Kind:        "http",
					HeartbeatMS: 15,
					Timeout:     5 * time.Second,
				})
				return
			}
		case "heartbeat":
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	cancel, errCh := startWorkerTest(t, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token})
	waitWorkerTestCount(t, coord, "claim", 2, 5*time.Second)
	select {
	case <-fetchCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("expired lease did not cancel in-flight fetch")
	}
	if got := coord.count("complete"); got != 0 {
		t.Fatalf("complete requests after lease expiry = %d, want 0", got)
	}
	if got := coord.count("heartbeat"); got == 0 {
		t.Fatal("expected heartbeat requests before lease expiry")
	}
	stopWorkerTest(t, cancel, errCh, true)
}

func TestRunWorkerHeartbeatAuthRejectionStopsWorker(t *testing.T) {
	const token = "worker-secret-token"
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(fmt.Sprintf("HTTP %d", status), func(t *testing.T) {
			target, _ := newWorkerTestBlockingServer(t)
			var claims atomic.Int32
			coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, _ *http.Request, action string, _ workerRequest) {
				switch action {
				case "claim":
					if claims.Add(1) == 1 {
						writeWorkerTestJob(w, workerJob{
							Lease:       "lease-heartbeat-auth",
							URL:         target.URL + "/ok",
							Kind:        "http",
							HeartbeatMS: 15,
							Timeout:     5 * time.Second,
						})
						return
					}
				case "heartbeat":
					w.WriteHeader(status)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})

			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			err := RunWorker(ctx, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token})
			if err == nil || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), fmt.Sprint(status)) {
				t.Fatalf("RunWorker error = %v, want HTTP %d failure", err, status)
			}
			if got := coord.count("complete"); got != 0 {
				t.Fatalf("complete requests = %d, want 0", got)
			}
		})
	}
}

func TestRunWorkerRedirectsMustStayOnSameSiteAndMatch(t *testing.T) {
	const token = "worker-secret-token"
	var forbiddenHits, otherHits atomic.Int32
	var other *httptest.Server
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = io.WriteString(w, "ok")
		case "/redir-same":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/redir-forbidden":
			http.Redirect(w, r, "/forbidden", http.StatusFound)
		case "/redir-other":
			http.Redirect(w, r, other.URL+"/ok", http.StatusFound)
		case "/forbidden":
			forbiddenHits.Add(1)
			_, _ = io.WriteString(w, "forbidden")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(target.Close)
	other = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		_, _ = io.WriteString(w, "other")
	}))
	t.Cleanup(other.Close)

	jobs := []workerJob{
		{Lease: "redir-same", URL: target.URL + "/redir-same", Kind: "http", HeartbeatMS: 1000, Timeout: 2 * time.Second},
		{Lease: "redir-forbidden", URL: target.URL + "/redir-forbidden", Kind: "http", HeartbeatMS: 1000, Timeout: 2 * time.Second},
		{Lease: "redir-other", URL: target.URL + "/redir-other", Kind: "http", HeartbeatMS: 1000, Timeout: 2 * time.Second},
	}
	var claims atomic.Int32
	coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, _ *http.Request, action string, _ workerRequest) {
		if action == "claim" {
			i := int(claims.Add(1)) - 1
			if i < len(jobs) {
				writeWorkerTestJob(w, jobs[i])
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})

	cancel, errCh := startWorkerTest(t, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token})
	completes := waitWorkerTestCount(t, coord, "complete", len(jobs), 5*time.Second)
	stopWorkerTest(t, cancel, errCh, true)

	byLease := make(map[string]workerRequest, len(completes))
	for _, complete := range completes {
		byLease[complete.Lease] = complete
	}
	same := byLease["redir-same"]
	if same.Error != "" || same.StatusCode != http.StatusOK || string(same.Body) != "ok" {
		t.Errorf("same-site redirect complete = %+v, want 200 ok", same)
	}
	for _, lease := range []string{"redir-forbidden", "redir-other"} {
		got := byLease[lease]
		if got.Error == "" || len(got.Body) != 0 {
			t.Errorf("%s complete = %+v, want error without body", lease, got)
		}
		if !strings.Contains(got.Error, "redirect") {
			t.Errorf("%s error = %q, want redirect rejection", lease, got.Error)
		}
	}
	if forbiddenHits.Load() != 0 || otherHits.Load() != 0 {
		t.Fatalf("redirect escaped allowlist: forbidden=%d other=%d", forbiddenHits.Load(), otherHits.Load())
	}
}

func TestRunWorkerRetriesAfterNetworkFailure(t *testing.T) {
	const token = "worker-secret-token"
	browser := &workerTestBrowser{page: &model.Page{StatusCode: http.StatusOK, ContentType: "text/html", RawHTML: "<html>ok</html>"}}
	job := workerJob{
		Lease:       "lease-retry",
		URL:         "https://quotes.toscrape.com/scroll",
		Kind:        "browser",
		HeartbeatMS: 1000,
		Timeout:     time.Second,
	}
	var claims atomic.Int32
	coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, _ *http.Request, action string, _ workerRequest) {
		if action != "claim" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		n := claims.Add(1)
		if n == 1 {
			panic(http.ErrAbortHandler)
		}
		if n == 2 {
			writeWorkerTestJob(w, job)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	cancel, errCh := startWorkerTest(t, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token, Browser: browser})
	completes := waitWorkerTestCount(t, coord, "complete", 1, 5*time.Second)
	stopWorkerTest(t, cancel, errCh, true)

	if got := coord.count("claim"); got < 2 {
		t.Fatalf("claim requests = %d, want at least 2", got)
	}
	if completes[0].Lease != job.Lease || completes[0].Error != "" {
		t.Fatalf("complete = %+v, want successful retry", completes[0])
	}
}

func TestRunWorkerCompleteConflictAbandonsJob(t *testing.T) {
	const token = "worker-secret-token"
	browser := &workerTestBrowser{page: &model.Page{StatusCode: http.StatusOK, ContentType: "text/html", RawHTML: "<html>ok</html>"}}
	var claims, completes atomic.Int32
	coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, _ *http.Request, action string, _ workerRequest) {
		switch action {
		case "claim":
			switch claims.Add(1) {
			case 1:
				writeWorkerTestJob(w, workerJob{Lease: "lease-conflict-1", URL: "https://quotes.toscrape.com/scroll", Kind: "browser", HeartbeatMS: 1000, Timeout: time.Second})
				return
			case 2:
				writeWorkerTestJob(w, workerJob{Lease: "lease-conflict-2", URL: "https://quotes.toscrape.com/scroll", Kind: "browser", HeartbeatMS: 1000, Timeout: time.Second})
				return
			}
		case "complete":
			if completes.Add(1) == 1 {
				w.WriteHeader(http.StatusConflict)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})

	cancel, errCh := startWorkerTest(t, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token, Browser: browser})
	waitWorkerTestCount(t, coord, "complete", 2, 5*time.Second)
	time.Sleep(50 * time.Millisecond)
	got := coord.snapshot("complete")
	stopWorkerTest(t, cancel, errCh, true)

	if len(got) != 2 {
		t.Fatalf("complete requests = %d, want 2", len(got))
	}
	if got[0].Lease != "lease-conflict-1" || got[1].Lease != "lease-conflict-2" {
		t.Fatalf("complete leases = %q, %q; want worker to claim next job after 409", got[0].Lease, got[1].Lease)
	}
	if coord.count("claim") < 2 {
		t.Fatalf("claim requests = %d, want at least 2", coord.count("claim"))
	}
}

func TestRunWorkerIdlePollsAtHalfSecond(t *testing.T) {
	coord := newWorkerTestCoordinator(t, "secret", func(w http.ResponseWriter, _ *http.Request, _ string, _ workerRequest) {
		w.WriteHeader(http.StatusNoContent)
	})
	cancel, errCh := startWorkerTest(t, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: "secret"})
	time.Sleep(650 * time.Millisecond)
	got := coord.count("claim")
	stopWorkerTest(t, cancel, errCh, true)
	if got < 2 || got > 3 {
		t.Fatalf("claim requests in 650ms = %d, want 2 or 3", got)
	}
}

func TestRunWorkerRefusesCoordinatorRedirectAndTokenLeak(t *testing.T) {
	const token = "worker-secret-token"
	var attackerHits atomic.Int32
	var attackerAuth atomic.Value
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attackerHits.Add(1)
		attackerAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(attacker.Close)

	coord := newWorkerTestCoordinator(t, token, func(w http.ResponseWriter, r *http.Request, _ string, _ workerRequest) {
		http.Redirect(w, r, attacker.URL+"/steal", http.StatusFound)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err := RunWorker(ctx, WorkerConfig{Coordinator: coord.server.URL, Name: "worker-1", Token: token})
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunWorker error = %v, want redirect refusal", err)
	}
	if !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("RunWorker error = %v, want redirect refusal", err)
	}
	if attackerHits.Load() != 0 {
		t.Fatalf("attacker received %d requests, want 0", attackerHits.Load())
	}
	if got, _ := attackerAuth.Load().(string); got != "" {
		t.Fatalf("attacker received Authorization %q", got)
	}
	if got := coord.authSnapshot("claim"); len(got) != 1 || got[0] != "Bearer "+token {
		t.Fatalf("coordinator Authorization = %v, want bearer token", got)
	}
}
