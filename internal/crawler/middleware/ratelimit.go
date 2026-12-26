// Package middleware 提供爬虫的横切能力（限流、重试等）。
//
// 当前只有一个组件：站点级 RateLimiter，用于协调并发任务对同一站点的
// 访问节奏，与 Orchestrator 内置的单次请求抖动互补。
package middleware

import (
	"context"
	"sync"
	"time"
)

// RateLimiter 做站点级限流：同一站点的请求之间保持最小间隔。
//
// Orchestrator 内置的 waitRateLimit 只管单次请求的抖动等待，
// 无法协调「并发任务」之间的错峰——多个 goroutine 同时打同一个站点时，
// 各自独立抖动仍可能几乎同时发起请求。本 limiter 通过记录每个站点的
// 「最早可发起时间」，保证并发任务之间也有最小间隔。
type RateLimiter struct {
	mu        sync.Mutex
	interval  time.Duration
	nextFetch map[string]time.Time // site → 该站点最早可发起下一次请求的时间
	siteOf    func(url string) string
}

// NewRateLimiter 创建一个限流器。
// interval 是同一站点两次请求之间的最小间隔；siteOf 从 URL 提取站点标识。
func NewRateLimiter(interval time.Duration, siteOf func(url string) string) *RateLimiter {
	return &RateLimiter{
		interval:  interval,
		nextFetch: make(map[string]time.Time),
		siteOf:    siteOf,
	}
}

// Wait 阻塞直到可以对 url 所属站点发起下一次请求。
//
// 锁内只计算并登记「计划发起时间」，锁外 sleep——避免持锁期间阻塞其它站点，
// 保证不同站点之间真正并行。
func (r *RateLimiter) Wait(ctx context.Context, url string) error {
	site := r.siteOf(url)

	r.mu.Lock()
	now := time.Now()
	next, ok := r.nextFetch[site]
	if !ok || !next.After(now) {
		r.nextFetch[site] = now.Add(r.interval)
		r.mu.Unlock()
		return nil
	}
	r.nextFetch[site] = next.Add(r.interval)
	r.mu.Unlock()

	wait := time.Until(next)
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
