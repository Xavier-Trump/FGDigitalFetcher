package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

const (
	workerClaimPath     = "/internal/worker/claim"
	workerHeartbeatPath = "/internal/worker/heartbeat"
	workerCompletePath  = "/internal/worker/complete"

	workerClaimInterval    = 500 * time.Millisecond
	workerRetryBase        = 500 * time.Millisecond
	workerRetryMax         = 30 * time.Second
	workerControlTimeout   = 10 * time.Second
	workerHeartbeatDefault = 10 * time.Second
	workerMaxControlBody   = 1 << 20
	workerMaxRedirects     = 10
	workerFetchDefaultTO   = 30 * time.Second
	workerMaxPageBytes     = 10 << 20
	workerMaxContentBytes  = 1024
	workerMaxErrorBytes    = 4096
)

// WorkerConfig 是远程采集 Worker 的启动配置。
type WorkerConfig struct {
	Coordinator string
	Name        string
	Token       string
	Browser     fetcher.Fetcher
}

// workerFatalError 表示不应重试的配置或鉴权错误。
type workerFatalError struct {
	msg string
}

func (e *workerFatalError) Error() string { return e.msg }

func workerFatal(format string, args ...any) error {
	return &workerFatalError{msg: fmt.Sprintf(format, args...)}
}

// worker 持有协调中心客户端与任务抓取配置。
type worker struct {
	cfg          WorkerConfig
	client       *http.Client
	claimURL     string
	heartbeatURL string
	completeURL  string
}

// RunWorker 循环从协调中心认领任务并回传结果，直到 ctx 被取消或被协调中心拒绝。
func RunWorker(ctx context.Context, cfg WorkerConfig) error {
	w, err := newWorker(cfg)
	if err != nil {
		return err
	}

	retryDelay := workerRetryBase
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		job, err := w.claim(ctx)
		if err == nil && job != nil {
			err = w.handleJob(ctx, *job)
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if isWorkerFatal(err) {
				return err
			}
			if err := sleepContext(ctx, retryDelay); err != nil {
				return err
			}
			retryDelay = nextWorkerBackoff(retryDelay)
			continue
		}
		retryDelay = workerRetryBase
		if job == nil {
			if err := sleepContext(ctx, workerClaimInterval); err != nil {
				return err
			}
		}
	}
}

func newWorker(cfg WorkerConfig) (*worker, error) {
	if !validNodeName(cfg.Name) {
		return nil, fmt.Errorf("invalid worker name: %q", cfg.Name)
	}
	if cfg.Token == "" || strings.ContainsAny(cfg.Token, " \r\n\t") {
		return nil, errors.New("worker token is empty or invalid")
	}
	base, err := parseCoordinatorURL(cfg.Coordinator)
	if err != nil {
		return nil, err
	}

	trimmed := strings.TrimRight(base.String(), "/")
	return &worker{
		cfg:          cfg,
		client:       newCoordinatorClient(),
		claimURL:     trimmed + workerClaimPath,
		heartbeatURL: trimmed + workerHeartbeatPath,
		completeURL:  trimmed + workerCompletePath,
	}, nil
}

func parseCoordinatorURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("coordinator url is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid coordinator url: %w", err)
	}
	if !u.IsAbs() || u.Host == "" {
		return nil, fmt.Errorf("coordinator url must be absolute: %q", raw)
	}
	if u.User != nil {
		return nil, errors.New("coordinator url must not contain user info")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("coordinator url must not contain query or fragment")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return nil, fmt.Errorf("coordinator %q must use https unless it is local", u.Host)
		}
	default:
		return nil, fmt.Errorf("unsupported coordinator scheme: %q", u.Scheme)
	}
	u.Scheme = scheme
	return u, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func newCoordinatorClient() *http.Client {
	return &http.Client{
		Timeout: workerControlTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (w *worker) postJSON(ctx context.Context, endpoint string, payload any) (int, []byte, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, fmt.Errorf("encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return 0, nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+w.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := w.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, workerMaxControlBody+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(body) > workerMaxControlBody {
		return resp.StatusCode, nil, errors.New("coordinator response too large")
	}
	return resp.StatusCode, body, nil
}

func (w *worker) claim(ctx context.Context) (*workerJob, error) {
	status, body, err := w.postJSON(ctx, w.claimURL, workerRequest{
		Node:    w.cfg.Name,
		Browser: w.cfg.Browser != nil,
	})
	if err != nil {
		return nil, err
	}

	switch {
	case status == http.StatusNoContent:
		return nil, nil
	case status == http.StatusOK:
		var job workerJob
		if err := json.Unmarshal(body, &job); err != nil {
			return nil, fmt.Errorf("decode claim response: %w", err)
		}
		if job.Lease == "" {
			return nil, errors.New("claim response missing lease")
		}
		return &job, nil
	case status == http.StatusConflict:
		return nil, errors.New("coordinator claim conflict")
	default:
		return nil, coordinatorStatusError("claim", status)
	}
}

func coordinatorStatusError(op string, status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return workerFatal("coordinator rejected worker credentials on %s: HTTP %d", op, status)
	case status >= 300 && status < 400:
		return workerFatal("coordinator redirect refused on %s: HTTP %d", op, status)
	case isRetryableCoordinatorStatus(status):
		return fmt.Errorf("coordinator %s failed: HTTP %d", op, status)
	default:
		return workerFatal("coordinator %s failed: HTTP %d", op, status)
	}
}

func isRetryableCoordinatorStatus(status int) bool {
	return status == http.StatusRequestTimeout ||
		status == http.StatusTooManyRequests ||
		status >= 500
}

func isWorkerFatal(err error) bool {
	var fatal *workerFatalError
	return errors.As(err, &fatal)
}

var errLeaseLost = errors.New("worker lease lost")

// 从抓取到回传结束都要续租。心跳发现租约失效时，中止在途抓取或回传重试。
func (w *worker) handleJob(ctx context.Context, job workerJob) error {
	leaseCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		err := w.heartbeatLoop(leaseCtx, job)
		cancel()
		done <- err
	}()
	err := w.fetchAndComplete(leaseCtx, job)
	cancel()
	heartbeatErr := <-done
	if errors.Is(heartbeatErr, errLeaseLost) {
		return nil
	}
	if heartbeatErr != nil {
		return heartbeatErr
	}
	return err
}

func (w *worker) fetchAndComplete(ctx context.Context, job workerJob) error {
	var page *model.Page
	err := validateWorkerJob(job, w.cfg.Browser)
	if err == nil {
		page, err = w.executeJob(ctx, job)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		err = validateWorkerPage(page)
	}
	req := workerRequest{Node: w.cfg.Name, Lease: job.Lease}
	if err != nil {
		req.Error = workerErrorText(err)
	} else {
		req.Body = []byte(page.RawHTML)
		req.StatusCode = page.StatusCode
		req.ContentType = page.ContentType
		req.RetryCount = page.RetryCount
	}
	return w.complete(ctx, req)
}

func (w *worker) heartbeatLoop(ctx context.Context, job workerJob) error {
	interval := time.Duration(job.HeartbeatMS) * time.Millisecond
	if interval <= 0 {
		interval = workerHeartbeatDefault
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	payload := workerRequest{Node: w.cfg.Name, Lease: job.Lease}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			status, _, err := w.postJSON(ctx, w.heartbeatURL, payload)
			if err != nil || status == http.StatusNoContent || status == http.StatusOK || isRetryableCoordinatorStatus(status) {
				continue
			}
			if status == http.StatusConflict {
				return errLeaseLost
			}
			return coordinatorStatusError("heartbeat", status)
		}
	}
}

func validateWorkerJob(job workerJob, browser fetcher.Fetcher) error {
	if job.URL == "" {
		return errors.New("job url is empty")
	}
	if job.Kind != "http" && job.Kind != "browser" {
		return fmt.Errorf("unsupported job kind: %q", job.Kind)
	}
	ext := extractor.Match(job.URL)
	if ext == nil {
		return fmt.Errorf("url is not allowed: %s", job.URL)
	}
	wantType := extractor.FetcherHTTP
	if job.Kind == "browser" {
		wantType = extractor.FetcherBrowser
	}
	if ext.FetcherType() != wantType {
		return fmt.Errorf("job kind %q does not match extractor type for %s", job.Kind, job.URL)
	}
	if job.Kind == "browser" && browser == nil {
		return errors.New("browser fetcher is not configured")
	}
	return nil
}

func validateWorkerPage(page *model.Page) error {
	if page == nil {
		return errors.New("fetcher returned empty page")
	}
	if page.StatusCode < http.StatusOK || page.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("fetcher returned unexpected status %d", page.StatusCode)
	}
	if len(page.RawHTML) > workerMaxPageBytes {
		return errors.New("response body exceeds 10MB limit")
	}
	if len(page.ContentType) > workerMaxContentBytes {
		return errors.New("content type exceeds 1024 bytes")
	}
	if page.RetryCount < 0 {
		return errors.New("invalid negative retry count")
	}
	return nil
}

func workerErrorText(err error) string {
	msg := err.Error()
	if len(msg) <= workerMaxErrorBytes {
		return msg
	}
	prefix := strings.ToValidUTF8(msg[:workerMaxErrorBytes-3], "")
	return prefix + "..."
}

func (w *worker) executeJob(ctx context.Context, job workerJob) (*model.Page, error) {
	opts := fetcher.FetchOptions{
		Timeout:      job.Timeout,
		WaitSelector: job.WaitSelector,
	}
	if job.Kind == "browser" {
		return w.cfg.Browser.Fetch(ctx, job.URL, opts)
	}

	hf, err := newJobHTTPFetcher(job)
	if err != nil {
		return nil, err
	}
	return hf.Fetch(ctx, job.URL, opts)
}

func newJobHTTPFetcher(job workerJob) (*fetcher.HTTPFetcher, error) {
	initial, err := url.Parse(job.URL)
	if err != nil {
		return nil, fmt.Errorf("invalid job url: %w", err)
	}
	if initial.User != nil {
		return nil, errors.New("job url must not contain user info")
	}
	clientTimeout := job.Timeout
	if clientTimeout <= 0 {
		clientTimeout = workerFetchDefaultTO
	}
	client := &http.Client{
		Timeout: clientTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= workerMaxRedirects {
				return errors.New("too many redirects")
			}
			target := req.URL
			if target == nil {
				return errors.New("redirect target is empty")
			}
			if !sameSiteURL(initial, target) {
				return fmt.Errorf("redirect to another site rejected: %s", target.Host)
			}
			if extractor.Match(target.String()) == nil {
				return fmt.Errorf("redirect target is not allowed: %s", target.String())
			}
			return nil
		},
	}
	hf := fetcher.NewHTTPFetcher(client)
	hf.SetRetryPolicy(job.MaxRetries, job.RetryBaseDelay)
	return hf, nil
}

// sameSiteURL 只允许同一站点内 http/https 的跳转，避免被重定向到其他主机或端口。
func sameSiteURL(from, to *url.URL) bool {
	if to == nil || from == nil {
		return false
	}
	if to.User != nil {
		return false
	}
	if to.Scheme != "http" && to.Scheme != "https" {
		return false
	}
	if from.Scheme == "https" && to.Scheme == "http" {
		return false
	}
	return strings.EqualFold(from.Host, to.Host)
}

func (w *worker) complete(ctx context.Context, req workerRequest) error {
	delay := workerRetryBase
	for {
		status, _, err := w.postJSON(ctx, w.completeURL, req)
		if err == nil {
			switch status {
			case http.StatusNoContent, http.StatusOK, http.StatusConflict:
				return nil
			}
			if !isRetryableCoordinatorStatus(status) {
				return coordinatorStatusError("complete", status)
			}
		}
		if err := sleepContext(ctx, delay); err != nil {
			return err
		}
		delay = nextWorkerBackoff(delay)
	}
}

func nextWorkerBackoff(current time.Duration) time.Duration {
	if current >= workerRetryMax/2 {
		return workerRetryMax
	}
	return current * 2
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
