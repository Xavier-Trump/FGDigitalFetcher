package middleware

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

// startConcurrent 启动 n 个 goroutine，经 gate 同步后同时对同一 url 调用 Wait，
// 返回每个 goroutine 的「实际开始时刻」（Wait 返回的时刻，未排序）。
// 任一 goroutine 出错都会使测试失败。
func startConcurrent(t *testing.T, rl *RateLimiter, ctx context.Context, url string, n int) []time.Time {
	t.Helper()
	starts := make([]time.Time, n)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	gate := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-gate
			if err := rl.Wait(ctx, url); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
				return
			}
			starts[i] = time.Now()
		}(i)
	}
	close(gate)
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("Wait returned errors: %v", errs)
	}
	return starts
}

func TestRateLimiterSameSiteBlocks(t *testing.T) {
	const interval = 50 * time.Millisecond
	rl := NewRateLimiter(interval, task.SiteKey)
	url := "http://www.cnhnb.com/p/1.html"

	// WithTimeout 兜底，避免实现退化时挂满 10 分钟。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	start := time.Now()
	if err := rl.Wait(ctx, url); err != nil {
		t.Fatalf("first Wait: %v", err)
	}
	if err := rl.Wait(ctx, url); err != nil {
		t.Fatalf("second Wait: %v", err)
	}
	elapsed := time.Since(start)

	// 下界：同站点第二次请求应至少等满一个 interval（容差放宽到 interval/2 防 ε 误差）。
	if elapsed < interval/2 {
		t.Fatalf("expected elapsed >= %v for same site, got %v", interval/2, elapsed)
	}
	// 上界：不应 oversleep 到 2*interval 以上。
	if elapsed >= 2*interval {
		t.Fatalf("expected elapsed < %v for same site (no oversleep), got %v", 2*interval, elapsed)
	}
}

func TestRateLimiterDifferentSitesIndependent(t *testing.T) {
	const interval = 50 * time.Millisecond
	rl := NewRateLimiter(interval, task.SiteKey)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	urlA := "http://www.cnhnb.com/hangqing/1.html" // 站点 "cnhnb"
	urlB := "http://www.roujiaosuo.com/p/1.html"   // 站点 "roujiaosuo"

	// 第一次对 siteA 立即返回并登记槽位。
	if err := rl.Wait(ctx, urlA); err != nil {
		t.Fatalf("first Wait (siteA): %v", err)
	}

	// 不同站点互不影响：siteB 首次请求应近乎立即返回。
	start := time.Now()
	if err := rl.Wait(ctx, urlB); err != nil {
		t.Fatalf("second Wait (siteB): %v", err)
	}
	if elapsed := time.Since(start); elapsed >= interval {
		t.Fatalf("expected different site to return near-immediately (< %v), got %v", interval, elapsed)
	}

	// 验证 siteB 确实占用了自己的槽位：第三个对 siteB 的立即请求应等待。
	start = time.Now()
	if err := rl.Wait(ctx, urlB); err != nil {
		t.Fatalf("third Wait (siteB): %v", err)
	}
	if elapsed := time.Since(start); elapsed < interval/2 {
		t.Fatalf("expected second siteB request to block (>= %v), got %v", interval/2, elapsed)
	}
}

func TestRateLimiterWaitContextCancel(t *testing.T) {
	const interval = 100 * time.Millisecond
	rl := NewRateLimiter(interval, task.SiteKey)
	url := "http://www.cnhnb.com/p/1.html"

	// 第一次 Wait 立即返回并登记计划时间，使第二次 Wait 的 wait > 0。
	if err := rl.Wait(context.Background(), url); err != nil {
		t.Fatalf("first Wait: %v", err)
	}

	// 用预先 cancel 的 context 发起第二次 Wait：wait > 0 时 select 会命中
	// 已关闭的 ctx.Done，确定性地返回 context.Canceled（无需 goroutine/sleep）。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := rl.Wait(ctx, url); err != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestRateLimiterConcurrentStagger(t *testing.T) {
	const interval = 50 * time.Millisecond
	const n = 4
	rl := NewRateLimiter(interval, task.SiteKey)
	url := "http://www.cnhnb.com/p/1.html"
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(n)*interval+time.Second)
	defer cancel()

	starts := startConcurrent(t, rl, ctx, url, n)
	sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })

	// 相邻实际开始时刻应被间隔错开：差 >= interval（容差放宽到 interval/2）。
	for i := 1; i < n; i++ {
		if gap := starts[i].Sub(starts[i-1]); gap < interval/2 {
			t.Fatalf("start %d and %d not staggered: gap %v < %v", i-1, i, gap, interval/2)
		}
	}
}

func TestRateLimiterReservesAccumulate(t *testing.T) {
	const interval = 50 * time.Millisecond
	rl := NewRateLimiter(interval, task.SiteKey)
	url := "http://www.cnhnb.com/p/1.html"
	ctx, cancel := context.WithTimeout(context.Background(), 4*interval+time.Second)
	defer cancel()

	starts := startConcurrent(t, rl, ctx, url, 3)
	sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })

	// 第 3 个请求应预留累积 2 个 interval 后才开始（约 2*interval，容差放宽）。
	third := starts[2].Sub(starts[0])
	if third < 2*interval-interval/2 {
		t.Fatalf("expected 3rd call to block ~2*interval (%v), got %v", 2*interval, third)
	}
	if third >= 3*interval {
		t.Fatalf("expected 3rd call not to oversleep (< %v), got %v", 3*interval, third)
	}
}

func TestRateLimiterNegativeWaitFastPath(t *testing.T) {
	const interval = 50 * time.Millisecond
	rl := NewRateLimiter(interval, task.SiteKey)
	url := "http://www.cnhnb.com/p/1.html"
	site := task.SiteKey(url)

	// 预置一个已过期的计划时间：wait = time.Until(t) < 0，应走快路径立即返回 nil。
	rl.mu.Lock()
	rl.nextFetch[site] = time.Now().Add(-time.Second)
	rl.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	if err := rl.Wait(ctx, url); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= interval {
		t.Fatalf("expected fast path to return immediately (< %v), got %v", interval, elapsed)
	}
}

func TestRateLimiterIdleSlotStartsFreshInterval(t *testing.T) {
	const interval = 100 * time.Millisecond
	rl := NewRateLimiter(interval, task.SiteKey)
	url := "http://www.cnhnb.com/p/1.html"
	site := task.SiteKey(url)

	// 模拟站点已空闲：旧槽位已经过期，下一请求应立即发出，并重新占用完整间隔。
	rl.mu.Lock()
	rl.nextFetch[site] = time.Now().Add(-time.Second)
	rl.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	start := time.Now()
	if err := rl.Wait(ctx, url); err != nil {
		t.Fatalf("first Wait after idle: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= interval/2 {
		t.Fatalf("expected first Wait after idle to return immediately (< %v), got %v", interval/2, elapsed)
	}

	start = time.Now()
	if err := rl.Wait(ctx, url); err != nil {
		t.Fatalf("second Wait after idle: %v", err)
	}
	if elapsed := time.Since(start); elapsed < interval/2 || elapsed >= 2*interval {
		t.Fatalf("expected second Wait after idle to take about %v, got %v", interval, elapsed)
	}
}

func TestRateLimiterZeroInterval(t *testing.T) {
	rl := NewRateLimiter(0, task.SiteKey)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	// interval=0 应立即返回 nil 且不 panic（覆盖 time.Until 与 Add(0) 边界）。
	for i := 0; i < 3; i++ {
		start := time.Now()
		if err := rl.Wait(ctx, "http://www.cnhnb.com/p/1.html"); err != nil {
			t.Fatalf("Wait with zero interval (call %d): %v", i, err)
		}
		if elapsed := time.Since(start); elapsed >= 50*time.Millisecond {
			t.Fatalf("zero interval should return immediately, got %v", elapsed)
		}
	}
}
