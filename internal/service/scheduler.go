// Package service 提供爬虫服务的调度与 HTTP API 层。
//
// Scheduler 是常驻调度器，把 tasks 表里的待执行任务逐个交给
// Orchestrator 执行，并把结果回写到 SQLite 与任务状态。
package service

import (
	"context"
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
// 循环从 store 取 pending 任务 → 站点限流 → 去重 → executor 执行 →
// 结果入库并回写任务状态。tasks 表是唯一事实来源，重启后 pending 任务不丢。
type Scheduler struct {
	store          store.Store
	exec           executor
	limiter        *middleware.RateLimiter
	pollInterval   time.Duration
	maxConcurrency int
	resultTTL      time.Duration

	mu          sync.Mutex
	active      int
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

		if err := s.store.UpdateTaskStatus(ctx, t.ID, model.TaskRunning, 0, ""); err != nil {
			<-sem
			s.setPollErr(err)
			continue
		}

		s.incActive()
		go func(t *model.Task) {
			defer func() { <-sem; s.decActive() }()
			s.execute(ctx, t)
		}(t)
	}
}

// execute 执行单个任务并回写状态。
func (s *Scheduler) execute(ctx context.Context, t *model.Task) {
	// 去重：TTL 内已成功抓过则直接标记完成
	if dup, err := s.store.IsDuplicate(ctx, t.URL, s.resultTTL); err == nil && dup {
		s.store.UpdateTaskStatus(ctx, t.ID, model.TaskDone, 0, "")
		return
	}

	// 站点级限流错峰
	if err := s.limiter.Wait(ctx, t.URL); err != nil {
		s.store.UpdateTaskStatus(ctx, t.ID, model.TaskFailed, 0, err.Error())
		return
	}

	result, err := s.exec.Execute(ctx, t.URL, t.Fields)
	if err != nil {
		s.store.UpdateTaskStatus(ctx, t.ID, model.TaskFailed, 0, err.Error())
		return
	}

	// 提取失败（如反爬拦截）以 result.Errors 返回，视作失败任务不入库
	if len(result.Errors) > 0 {
		s.store.UpdateTaskStatus(ctx, t.ID, model.TaskFailed, 0, firstErrorMsg(result.Errors))
		return
	}

	// 入库，并把结果 ID 关联回任务
	if err := s.store.SaveResult(ctx, result); err != nil {
		s.store.UpdateTaskStatus(ctx, t.ID, model.TaskFailed, 0, "save result: "+err.Error())
		return
	}
	resultID, _ := s.store.GetResultIDByURL(ctx, result.URL)
	s.store.UpdateTaskStatus(ctx, t.ID, model.TaskDone, resultID, "")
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

func (s *Scheduler) incActive() {
	s.mu.Lock()
	s.active++
	s.mu.Unlock()
}

func (s *Scheduler) decActive() {
	s.mu.Lock()
	s.active--
	s.mu.Unlock()
}

// ActiveCount 返回正在执行的任务数。
func (s *Scheduler) ActiveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

// LastPoll 返回上次轮询时间与错误（如有）。
func (s *Scheduler) LastPoll() (time.Time, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastPollAt, s.lastPollErr
}

func firstErrorMsg(errs []model.FieldError) string {
	if len(errs) == 0 {
		return ""
	}
	return errs[0].Message
}
