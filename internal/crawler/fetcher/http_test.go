package fetcher

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func TestHTTPFetcherDefaultRetryPolicy(t *testing.T) {
	fetcher := NewHTTPFetcher(nil)
	if fetcher.maxRetries != 2 {
		t.Errorf("default maxRetries = %d, want 2", fetcher.maxRetries)
	}
	if fetcher.retryBaseDelay != 2*time.Second {
		t.Errorf("default retryBaseDelay = %v, want 2s", fetcher.retryBaseDelay)
	}
}

func TestHTTPFetcherRetriesTransientStatuses(t *testing.T) {
	statuses := []int{
		http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout,
	}

	for _, status := range statuses {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					w.WriteHeader(status)
					return
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte("<html>ok</html>"))
			}))
			defer server.Close()

			fetcher := NewHTTPFetcher(nil)
			fetcher.SetRetryPolicy(1, time.Millisecond)

			page, err := fetcher.Fetch(context.Background(), server.URL, FetchOptions{})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if got := calls.Load(); got != 2 {
				t.Fatalf("request count = %d, want 2", got)
			}
			if page.RetryCount != 1 {
				t.Errorf("RetryCount = %d, want 1", page.RetryCount)
			}
			if page.StatusCode != http.StatusOK || page.RawHTML != "<html>ok</html>" {
				t.Errorf("unexpected page: %+v", page)
			}
			if page.ContentType != "text/html; charset=utf-8" {
				t.Errorf("ContentType = %q", page.ContentType)
			}
		})
	}
}

func TestHTTPFetcherUsesExponentialBackoff(t *testing.T) {
	const (
		baseDelay  = 20 * time.Millisecond
		maxRetries = 2
	)

	requestTimes := make(chan time.Time, maxRetries+1)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestTimes <- time.Now()
		if calls.Add(1) <= maxRetries {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	fetcher := NewHTTPFetcher(nil)
	fetcher.SetRetryPolicy(maxRetries, baseDelay)

	page, err := fetcher.Fetch(context.Background(), server.URL, FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if page.RetryCount != maxRetries {
		t.Errorf("RetryCount = %d, want %d", page.RetryCount, maxRetries)
	}

	first := <-requestTimes
	second := <-requestTimes
	third := <-requestTimes
	if wait := second.Sub(first); wait < 18*time.Millisecond {
		t.Errorf("first retry delay = %v, want at least %v", wait, baseDelay)
	}
	if wait := third.Sub(second); wait < 38*time.Millisecond {
		t.Errorf("second retry delay = %v, want at least %v", wait, 2*baseDelay)
	}
}

func TestHTTPFetcherRespectsRetryAfterSeconds(t *testing.T) {
	requestTimes := make(chan time.Time, 2)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestTimes <- time.Now()
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	fetcher := NewHTTPFetcher(nil)
	fetcher.SetRetryPolicy(1, time.Millisecond)

	if _, err := fetcher.Fetch(context.Background(), server.URL, FetchOptions{}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	first := <-requestTimes
	second := <-requestTimes
	if wait := second.Sub(first); wait < 900*time.Millisecond {
		t.Errorf("retry delay = %v, want at least 1s from Retry-After", wait)
	}
}

func TestHTTPFetcherRespectsRetryAfterHTTPDate(t *testing.T) {
	type observation struct {
		at     time.Time
		target time.Time
	}

	observations := make(chan observation, 2)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			target := time.Now().UTC().Add(2 * time.Second).Truncate(time.Second)
			w.Header().Set("Retry-After", target.Format(http.TimeFormat))
			w.WriteHeader(http.StatusServiceUnavailable)
			observations <- observation{at: time.Now(), target: target}
			return
		}
		observations <- observation{at: time.Now()}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	fetcher := NewHTTPFetcher(nil)
	fetcher.SetRetryPolicy(1, time.Millisecond)

	if _, err := fetcher.Fetch(context.Background(), server.URL, FetchOptions{}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	first := <-observations
	second := <-observations
	if second.at.Before(first.target) {
		t.Errorf("retry at %v before Retry-After target %v", second.at, first.target)
	}
}

func TestHTTPFetcherRetriesTransientTransportFailure(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Error("response writer does not support hijacking")
				return
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Errorf("Hijack: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		_, _ = w.Write([]byte("recovered"))
	}))
	defer server.Close()

	fetcher := NewHTTPFetcher(nil)
	fetcher.SetRetryPolicy(1, 5*time.Millisecond)

	page, err := fetcher.Fetch(context.Background(), server.URL, FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("request count = %d, want 2", got)
	}
	if page.RetryCount != 1 || page.RawHTML != "recovered" {
		t.Errorf("unexpected page: %+v", page)
	}
}

func TestHTTPFetcherCancelStopsRetryWait(t *testing.T) {
	responded := make(chan struct{}, 1)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		responded <- struct{}{}
	}))
	defer server.Close()

	fetcher := NewHTTPFetcher(nil)
	fetcher.SetRetryPolicy(3, 10*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type result struct {
		page *model.Page
		err  error
	}
	done := make(chan result, 1)
	go func() {
		page, err := fetcher.Fetch(ctx, server.URL, FetchOptions{})
		done <- result{page: page, err: err}
	}()

	<-responded
	time.Sleep(50 * time.Millisecond)
	cancelStart := time.Now()
	cancel()

	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", got.err)
		}
		if got.page != nil {
			t.Errorf("page = %+v, want nil", got.page)
		}
		if elapsed := time.Since(cancelStart); elapsed > time.Second {
			t.Errorf("cancel took %v, want under 1s", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Fetch did not return after context cancellation")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("request count = %d, want 1", got)
	}
}

func TestHTTPFetcherPermanentStatusDoesNotRetry(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusNotFound} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(status)
			}))
			defer server.Close()

			fetcher := NewHTTPFetcher(nil)
			fetcher.SetRetryPolicy(2, time.Millisecond)

			page, err := fetcher.Fetch(context.Background(), server.URL, FetchOptions{})
			if err == nil {
				t.Fatal("Fetch succeeded, want permanent status error")
			}
			if page != nil {
				t.Errorf("page = %+v, want nil", page)
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("request count = %d, want 1", got)
			}
			if !strings.Contains(err.Error(), strconv.Itoa(status)) {
				t.Errorf("error %q does not contain status %d", err, status)
			}
		})
	}
}

func TestHTTPFetcherBoundsRetryCount(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	fetcher := NewHTTPFetcher(nil)
	fetcher.SetRetryPolicy(2, time.Millisecond)

	page, err := fetcher.Fetch(context.Background(), server.URL, FetchOptions{})
	if err == nil {
		t.Fatal("Fetch succeeded, want retry-exhausted error")
	}
	if page != nil {
		t.Errorf("page = %+v, want nil", page)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("request count = %d, want 3", got)
	}
	if !strings.Contains(err.Error(), strconv.Itoa(http.StatusServiceUnavailable)) {
		t.Errorf("error = %v, want final 503 status", err)
	}
}

func TestHTTPFetcherZeroRetriesDisablesRetry(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	fetcher := NewHTTPFetcher(nil)
	fetcher.SetRetryPolicy(0, time.Second)

	if _, err := fetcher.Fetch(context.Background(), server.URL, FetchOptions{}); err == nil {
		t.Fatal("Fetch succeeded, want status error")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("request count = %d, want 1", got)
	}
}

func TestHTTPFetcherSkipsRetryBeyondReasonableDelay(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	fetcher := NewHTTPFetcher(nil)
	fetcher.SetRetryPolicy(2, time.Millisecond)

	start := time.Now()
	if _, err := fetcher.Fetch(context.Background(), server.URL, FetchOptions{}); err == nil {
		t.Fatal("Fetch succeeded, want status error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Fetch waited %v despite bounded retry delay", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("request count = %d, want 1", got)
	}
}

func TestHTTPFetcherSkipsRetryBeyondContextDeadline(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	fetcher := NewHTTPFetcher(nil)
	fetcher.SetRetryPolicy(2, 2*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := fetcher.Fetch(ctx, server.URL, FetchOptions{})
	if err == nil {
		t.Fatal("Fetch succeeded, want status error")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want immediate final status error", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Fetch waited %v despite context deadline", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("request count = %d, want 1", got)
	}
}

func TestHTTPFetcherPreservesSuccessHandling(t *testing.T) {
	type requestInfo struct {
		userAgent string
		header    string
		cookie    string
	}
	requests := make(chan requestInfo, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, _ := r.Cookie("session")
		requests <- requestInfo{
			userAgent: r.UserAgent(),
			header:    r.Header.Get("X-Test"),
			cookie:    cookieValue(cookie),
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Reply", "yes")
		http.SetCookie(w, &http.Cookie{Name: "returned", Value: "1"})
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	fetcher := NewHTTPFetcher(nil)
	page, err := fetcher.Fetch(context.Background(), server.URL, FetchOptions{
		Headers: http.Header{"X-Test": {"present"}},
		Cookies: []*http.Cookie{{Name: "session", Value: "abc"}},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	got := <-requests
	if got.userAgent != "Fetcher/1.0" || got.header != "present" || got.cookie != "abc" {
		t.Errorf("request options not preserved: %+v", got)
	}
	if page.StatusCode != http.StatusOK || page.RawHTML != `{"ok":true}` {
		t.Errorf("unexpected response page: %+v", page)
	}
	if page.Headers.Get("X-Reply") != "yes" || page.ContentType != "application/json" {
		t.Errorf("unexpected headers: %+v", page.Headers)
	}
	if len(page.Cookies) != 1 || page.Cookies[0].Name != "returned" || page.Cookies[0].Value != "1" {
		t.Errorf("unexpected cookies: %+v", page.Cookies)
	}
	if page.RetryCount != 0 {
		t.Errorf("RetryCount = %d, want 0", page.RetryCount)
	}
}

func cookieValue(cookie *http.Cookie) string {
	if cookie == nil {
		return ""
	}
	return cookie.Value
}
