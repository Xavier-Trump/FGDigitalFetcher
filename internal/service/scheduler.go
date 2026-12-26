// Package service 提供爬虫服务的调度与 HTTP API 层。
//
// Scheduler 是常驻调度器，把 tasks 表里的待执行任务逐个交给
// Orchestrator 执行，并把结果回写到 SQLite 与任务状态。
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/config"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/middleware"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/orchestrator"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
)

// executor 抽象「执行单个抓取任务」的能力。
//
// Scheduler 只依赖这个最小接口而非具体 Orchestrator，既把「调度」与「抓取执行」
// 解耦，也便于单测注入假实现——真实 Orchestrator 内部有站点级限流（惠农网 9.85s
// 加抖动），直接用于单测会让用例慢且时长不可复现。
type executor interface {
	Execute(ctx context.Context, url string, fields []string) (*model.ScrapeResult, error)
}

// Scheduler 是常驻调度器，整个爬虫系统的「心跳」。
//
// 循环从 store 取 pending 任务 → 去重 → 站点限流 → executor 执行 →
// 结果入库并回写任务状态。tasks 表是唯一事实来源，重启后 pending 任务不丢。
type Scheduler struct {
	cluster        *Cluster
	store          store.Store
	exec           executor
	limiter        *middleware.RateLimiter
	pollInterval   time.Duration
	maxConcurrency int
	resultTTL      time.Duration

	workers     sync.WaitGroup
	metrics     taskMetrics
	health      map[string]*siteHealth
	baselines   map[series]baseline
	mu          sync.Mutex
	activeURLs  map[string]bool
	lastPollAt  time.Time
	lastPollErr string
}

// NewScheduler 创建一个调度器。
func NewScheduler(st store.Store, exec executor, limiter *middleware.RateLimiter, cfg config.SchedulerConfig) *Scheduler {
	return &Scheduler{
		store:          st,
		exec:           exec,
		limiter:        limiter,
		pollInterval:   cfg.PollInterval,
		maxConcurrency: cfg.MaxConcurrency,
		resultTTL:      cfg.ResultTTL,
		activeURLs:     make(map[string]bool),
		health:         make(map[string]*siteHealth),
		baselines:      make(map[series]baseline),
	}
}

// Run 启动调度循环，直到 ctx 被取消。
func (s *Scheduler) Run(ctx context.Context) error {
	defer s.workers.Wait()
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	// 恢复成功后才开始认领任务，避免恢复重试误伤新启动的 worker。
	for {
		err := s.store.RecoverRunning(ctx)
		if err == nil {
			break
		}
		s.setPollErr(err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	sem := make(chan struct{}, s.maxConcurrency)
	s.poll(ctx, sem)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			s.poll(ctx, sem)
		}
	}
}

// poll 拉取一批 pending 任务并派发到 worker。
func (s *Scheduler) poll(ctx context.Context, sem chan struct{}) {
	dispatchErr := s.store.DispatchDue(ctx, time.Now())
	tasks, err := s.store.ListTasks(ctx, model.TaskPending, s.maxConcurrency)
	if err != nil {
		s.setPollErr(err)
		return
	}
	if dispatchErr != nil {
		s.setPollErr(dispatchErr)
	} else {
		s.setPollOK()
	}

	for _, t := range tasks {
		// 没有空位时留到下轮认领，保持计划轮询独立于抓取耗时。
		select {
		case sem <- struct{}{}:
		default:
			return
		}

		// 同 URL 的后续任务留在队列中，等前一次写入后再检查字段和 TTL。
		if !s.reserveURL(t.URL) {
			<-sem
			continue
		}
		claimed, err := s.store.ClaimTask(ctx, t.ID)
		if err != nil || !claimed {
			s.releaseURL(t.URL)
			<-sem
			if err != nil {
				s.setPollErr(err)
			}
			continue
		}

		s.workers.Add(1)
		go func(t *model.Task) {
			defer s.workers.Done()
			defer func() { <-sem }()
			defer s.releaseURL(t.URL)
			s.execute(ctx, t)
		}(t)
	}
}

type taskMetrics struct {
	Fetched uint64 `json:"fetched"`
	Cached  uint64 `json:"cached"`
	Failed  uint64 `json:"failed"`
}

func (s *Scheduler) totals() taskMetrics {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.metrics
}

func (s *Scheduler) execute(ctx context.Context, t *model.Task) {
	started := time.Now()
	result, cached, err := s.runTask(ctx, t)
	if err != nil {
		// 退出时保留 running，启动后恢复。
		if ctx.Err() != nil {
			return
		}
		if updateErr := s.store.UpdateTaskStatus(ctx, t.ID, model.TaskFailed, 0, err.Error()); updateErr != nil {
			s.setPollErr(updateErr)
			return
		}
	}
	s.mu.Lock()
	if !cached {
		s.observe(t, result, err, time.Since(started))
	}
	switch {
	case err != nil:
		s.metrics.Failed++
	case cached:
		s.metrics.Cached++
	default:
		s.metrics.Fetched++
	}
	s.mu.Unlock()
	slog.Info("task finished", "task_id", t.ID, "schedule_id", t.ScheduleID, "cached", cached, "failed", err != nil, "duration", time.Since(started))
}

// 周期任务每轮都采样；手动任务只有缓存覆盖全部请求字段时才复用。
func (s *Scheduler) runTask(ctx context.Context, t *model.Task) (*model.ScrapeResult, bool, error) {
	if t.ScheduleID == 0 && !t.Traversal.Enabled() {
		id, err := s.cachedResultID(ctx, t)
		if err != nil {
			return nil, false, err
		}
		if id != 0 {
			return nil, true, s.store.UpdateTaskStatus(ctx, t.ID, model.TaskDone, id, "")
		}
	}
	if err := s.limiter.Wait(ctx, t.URL); err != nil {
		return nil, false, err
	}
	if t.Traversal.Enabled() {
		ctx = orchestrator.WithTraversal(ctx, t.Traversal)
		ctx = orchestrator.WithCheckpoint(ctx, s.store, t.ID)
		ctx = orchestrator.WithPageLimiter(ctx, s.limiter.Wait)
	}
	result, err := s.exec.Execute(ctx, t.URL, t.Fields)
	if err != nil {
		return nil, false, err
	}
	if err := validateResult(result, t.Fields); err != nil {
		return result, false, err
	}
	if _, err := s.store.CommitResult(ctx, t.ID, result); err != nil {
		return result, false, fmt.Errorf("save result: %w", err)
	}
	return result, false, nil
}

func (s *Scheduler) cachedResultID(ctx context.Context, t *model.Task) (int64, error) {
	recent, err := s.store.IsDuplicate(ctx, t.URL, s.resultTTL)
	if err != nil || !recent {
		return 0, err
	}
	cached, err := s.store.GetResultByURL(ctx, t.URL)
	if err != nil || validateResult(cached, t.Fields) != nil || cached.Metadata.PagesFetched > 1 || cached.Metadata.DetailsFetched > 0 {
		return 0, err
	}
	return s.store.GetResultIDByURL(ctx, t.URL)
}

func validateResult(result *model.ScrapeResult, fields []string) error {
	if result == nil {
		return errors.New("missing scrape result")
	}
	if len(result.Errors) > 0 {
		return errors.New(result.Errors[0].Message)
	}
	if len(result.Fields) == 0 {
		return errors.New("empty scrape result")
	}
	for _, name := range fields {
		if result.Fields[name].Value == nil {
			return fmt.Errorf("missing requested field: %s", name)
		}
	}
	return nil
}

func (s *Scheduler) setPollErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastPollAt = time.Now()
	s.lastPollErr = err.Error()
}

func (s *Scheduler) setPollOK() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastPollAt = time.Now()
	s.lastPollErr = ""
}

func (s *Scheduler) reserveURL(url string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeURLs[url] {
		return false
	}
	s.activeURLs[url] = true
	return true
}

func (s *Scheduler) releaseURL(url string) {
	s.mu.Lock()
	delete(s.activeURLs, url)
	s.mu.Unlock()
}

// ActiveCount 返回正在执行的任务数。
func (s *Scheduler) ActiveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.activeURLs)
}

// LastPoll 返回上次轮询时间与错误（如有）。
func (s *Scheduler) LastPoll() (time.Time, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastPollAt, s.lastPollErr
}
