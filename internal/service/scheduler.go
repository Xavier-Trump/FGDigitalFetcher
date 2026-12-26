// Package service 提供爬虫服务的调度与 HTTP API 层。
//
// Scheduler 是常驻调度器，把 tasks 表里的待执行任务逐个交给
// Orchestrator 执行，并把结果回写到 SQLite 与任务状态。
package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/config"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/middleware"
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
	store          store.Store
	exec           executor
	limiter        *middleware.RateLimiter
	pollInterval   time.Duration
	maxConcurrency int
	resultTTL      time.Duration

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
	}
}

// Run 启动调度循环，直到 ctx 被取消。
func (s *Scheduler) Run(ctx context.Context) error {
	// 上次进程中断可能残留 running 任务，重置回 pending 重新执行
	s.recoverStaleRunning(ctx)

	sem := make(chan struct{}, s.maxConcurrency)
	s.poll(ctx, sem) // 先跑一轮，不用等第一个 tick

	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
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
	tasks, err := s.store.ListTasks(ctx, model.TaskPending, s.maxConcurrency)
	if err != nil {
		s.setPollErr(err)
		return
	}
	s.setPollOK()

	for _, t := range tasks {
		// 先占并发槽位（满了就阻塞），再认领任务，避免「标记 running 却没在跑」
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}

		// 同 URL 的后续任务留在队列中，等前一次写入后再检查字段和 TTL。
		if !s.reserveURL(t.URL) {
			<-sem
			continue
		}
		if err := s.store.UpdateTaskStatus(ctx, t.ID, model.TaskRunning, 0, ""); err != nil {
			s.releaseURL(t.URL)
			<-sem
			s.setPollErr(err)
			continue
		}

		go func(t *model.Task) {
			defer func() { <-sem }()
			defer s.releaseURL(t.URL)
			s.execute(ctx, t)
		}(t)
	}
}

// execute 让缓存命中与新抓取共用同一条结果关联和状态回写路径。
func (s *Scheduler) execute(ctx context.Context, t *model.Task) {
	err := s.ensureResult(ctx, t)
	var resultID int64
	if err == nil {
		resultID, err = s.store.GetResultIDByURL(ctx, t.URL)
		if err == nil && resultID == 0 {
			err = errors.New("result not found after scrape")
		}
	}
	if err != nil {
		err = s.store.UpdateTaskStatus(ctx, t.ID, model.TaskFailed, 0, err.Error())
	} else {
		err = s.store.UpdateTaskStatus(ctx, t.ID, model.TaskDone, resultID, "")
	}
	if err != nil {
		s.setPollErr(err)
	}
}

func (s *Scheduler) ensureResult(ctx context.Context, t *model.Task) error {
	recent, err := s.store.IsDuplicate(ctx, t.URL, s.resultTTL)
	if err != nil {
		return err
	}
	if recent {
		cached, err := s.store.GetResultByURL(ctx, t.URL)
		if err != nil {
			return err
		}
		if validateResult(cached, t.Fields) == nil {
			return nil
		}
	}

	if err := s.limiter.Wait(ctx, t.URL); err != nil {
		return err
	}
	result, err := s.exec.Execute(ctx, t.URL, t.Fields)
	if err != nil {
		return err
	}
	if err := validateResult(result, t.Fields); err != nil {
		return err
	}
	if err := s.store.SaveResult(ctx, result); err != nil {
		return fmt.Errorf("save result: %w", err)
	}
	return nil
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

// recoverStaleRunning 把中断残留的 running 任务重置为 pending。
func (s *Scheduler) recoverStaleRunning(ctx context.Context) {
	running, err := s.store.ListTasks(ctx, model.TaskRunning, 10000)
	if err != nil {
		return
	}
	for _, t := range running {
		s.store.UpdateTaskStatus(ctx, t.ID, model.TaskPending, 0, "")
	}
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
