package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/config"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

// 节点交换页面，不传递 Cookie、请求头或数据库位置。
type workerRequest struct {
	Node        string `json:"node"`
	Browser     bool   `json:"browser,omitempty"`
	Lease       string `json:"lease,omitempty"`
	StatusCode  int    `json:"status_code,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	RetryCount  int    `json:"retry_count,omitempty"`
	Body        []byte `json:"body,omitempty"`
	Error       string `json:"error,omitempty"`
}

type workerJob struct {
	Lease          string        `json:"lease"`
	URL            string        `json:"url"`
	Kind           string        `json:"kind"`
	WaitSelector   string        `json:"wait_selector,omitempty"`
	HeartbeatMS    int64         `json:"heartbeat_ms"`
	MaxRetries     int           `json:"max_retries"`
	RetryBaseDelay time.Duration `json:"retry_base_delay"`
	Timeout        time.Duration `json:"timeout"`
}

type workerStatus struct {
	Name      string    `json:"name"`
	Browser   bool      `json:"browser"`
	Online    bool      `json:"online"`
	Busy      bool      `json:"busy"`
	LastSeen  time.Time `json:"last_seen"`
	Completed int       `json:"completed"`
}
type clusterStatus struct {
	Waiting    int            `json:"waiting"`
	Leased     int            `json:"leased"`
	Reassigned int            `json:"reassigned"`
	Workers    []workerStatus `json:"workers"`
}

type pageReply struct {
	page *model.Page
	err  error
}
type pendingPage struct {
	job     workerJob
	node    string
	expires time.Time
	reply   chan pageReply
}

// Cluster 管理当前进程内的页面租约。SQLite 持久化上层任务与遍历断点。
// 同一页只有当前租约可以向等待中的 Fetch 交付一次结果。
type Cluster struct {
	mu            sync.Mutex
	token         string
	leaseDuration time.Duration
	cfg           config.Config
	workers       map[string]*workerStatus
	pages         []*pendingPage
	nextSite      map[string]time.Time
	reassigned    int
}

func NewCluster(token string, cfg config.Config) (*Cluster, error) {
	if strings.TrimSpace(token) == "" || strings.ContainsAny(token, " \r\n\t") {
		return nil, errors.New("set FG_WORKER_TOKEN to a non-empty token without whitespace")
	}
	return &Cluster{token: token, cfg: cfg, leaseDuration: 15 * time.Second, workers: make(map[string]*workerStatus), nextSite: make(map[string]time.Time)}, nil
}

var nodePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

func validNodeName(name string) bool { return nodePattern.MatchString(name) }

type remoteFetcher struct {
	cluster *Cluster
	kind    string
}

func (c *Cluster) Fetcher(kind string) fetcher.Fetcher { return &remoteFetcher{c, kind} }
func (f *remoteFetcher) Name() string                  { return f.kind }

func (f *remoteFetcher) Fetch(ctx context.Context, url string, opts fetcher.FetchOptions) (*model.Page, error) {
	if len(opts.Cookies) > 0 || len(opts.Headers) > 0 {
		return nil, errors.New("distributed fetching requires a public page")
	}
	c := f.cluster
	timeout := opts.Timeout
	if timeout <= 0 && f.kind == "browser" {
		timeout = c.cfg.Browser.Timeout
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	job := workerJob{Kind: f.kind, URL: url, WaitSelector: opts.WaitSelector, Timeout: timeout,
		MaxRetries: c.cfg.Server.MaxRetries, RetryBaseDelay: c.cfg.Server.RetryBaseDelay, HeartbeatMS: max(1, c.leaseDuration.Milliseconds()/3)}
	if f.kind == "browser" && job.WaitSelector == "" {
		job.WaitSelector = c.cfg.Browser.WaitSelector
	}
	p := &pendingPage{job: job, reply: make(chan pageReply, 1)}
	c.mu.Lock()
	c.pages = append(c.pages, p)
	c.mu.Unlock()
	// 限制等待节点与失联重派的总时长，避免没有匹配节点时永久占用并发槽位。
	timer := time.NewTimer(timeout + max(time.Minute, 3*c.leaseDuration))
	defer timer.Stop()
	select {
	case reply := <-p.reply:
		return reply.page, reply.err
	case <-ctx.Done():
	case <-timer.C:
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := slices.Index(c.pages, p); i >= 0 {
		c.remove(i)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("timed out waiting for a %s worker", f.kind)
}

func (c *Cluster) remove(i int) {
	if node := c.pages[i].node; node != "" {
		c.workers[node].Busy = false
	}
	c.pages = slices.Delete(c.pages, i, i+1)
}

// 所有领取、续租、回传与状态查询均先清理过期租约，防止旧节点迟到覆盖结果。
func (c *Cluster) expire(now time.Time) {
	for _, p := range c.pages {
		if p.node != "" && !now.Before(p.expires) {
			c.workers[p.node].Busy = false
			p.node = ""
			p.job.Lease = ""
			c.reassigned++
		}
	}
	for name, n := range c.workers {
		n.Online = now.Sub(n.LastSeen) < c.leaseDuration
		if !n.Busy && now.Sub(n.LastSeen) > time.Hour {
			delete(c.workers, name)
		}
	}
}

func (c *Cluster) Status() clusterStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire(time.Now())
	status := clusterStatus{Workers: []workerStatus{}, Reassigned: c.reassigned}
	for _, p := range c.pages {
		if p.node == "" {
			status.Waiting++
		} else {
			status.Leased++
		}
	}
	for _, n := range c.workers {
		status.Workers = append(status.Workers, *n)
	}
	slices.SortFunc(status.Workers, func(a, b workerStatus) int { return strings.Compare(a.Name, b.Name) })
	return status
}

func (c *Cluster) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/worker/{action}", c.serveNode)
	return mux
}

func (c *Cluster) serveNode(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+c.token)) != 1 {
		writeError(w, 401, "unauthorized")
		return
	}
	action := r.PathValue("action")
	limit := int64(4096)
	if action == "complete" {
		limit = 15 << 20
	}
	var req workerRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := decoder.Decode(&req); err != nil || !validNodeName(req.Node) || decoder.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid worker request")
		return
	}
	if action == "complete" && !req.validReply() {
		writeError(w, 400, "invalid page response")
		return
	}
	status, job := c.exchange(action, req)
	if job != nil {
		writeJSON(w, status, job)
		return
	}
	w.WriteHeader(status)
}

func (req workerRequest) validReply() bool {
	if len(req.Body) > workerMaxPageBytes || len(req.Error) > workerMaxErrorBytes || len(req.ContentType) > workerMaxContentBytes || req.RetryCount < 0 {
		return false
	}
	return req.Error != "" || (req.StatusCode >= 200 && req.StatusCode < 300)
}

func (c *Cluster) exchange(action string, req workerRequest) (int, *workerJob) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.expire(now)
	if action == "claim" {
		return c.claim(req, now)
	}
	if action != "heartbeat" && action != "complete" {
		return 404, nil
	}
	for i, p := range c.pages {
		if p.node != req.Node || req.Lease == "" || p.job.Lease != req.Lease {
			continue
		}
		n := c.workers[p.node]
		n.LastSeen = now
		if action == "heartbeat" {
			p.expires = now.Add(c.leaseDuration)
			return 204, nil
		}
		var reply pageReply
		if req.Error != "" {
			reply.err = fmt.Errorf("worker %s: %s", n.Name, req.Error)
		} else {
			reply.page = &model.Page{URL: p.job.URL, StatusCode: req.StatusCode, ContentType: req.ContentType, RawHTML: string(req.Body), RetryCount: req.RetryCount}
		}
		n.Completed++
		c.remove(i)
		p.reply <- reply
		return 204, nil
	}
	return 409, nil
}

func (c *Cluster) claim(req workerRequest, now time.Time) (int, *workerJob) {
	node := c.workers[req.Node]
	if node == nil {
		if len(c.workers) >= 256 {
			return 503, nil
		}
		node = &workerStatus{Name: req.Node}
		c.workers[req.Node] = node
	}
	if node.Busy {
		return 409, nil
	}
	node.Browser = req.Browser
	node.LastSeen = now
	for _, p := range c.pages {
		if p.node != "" || (p.job.Kind == "browser" && !req.Browser) {
			continue
		}
		// 在实际派发时再检查站点间隔，覆盖无节点期间积压的页面及重新派发。
		site := task.SiteKey(p.job.URL)
		if now.Before(c.nextSite[site]) {
			continue
		}
		c.nextSite[site] = now.Add(c.cfg.Scheduler.SiteInterval)
		p.node = req.Node
		p.job.Lease = rand.Text()
		p.expires = now.Add(c.leaseDuration)
		node.Busy = true
		job := p.job
		return 200, &job
	}
	return 204, nil
}
