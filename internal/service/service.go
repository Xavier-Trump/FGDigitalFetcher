package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/config"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/middleware"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/orchestrator"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
)

// Service 是常驻爬虫服务，组装 store + scheduler + orchestrator + HTTP API。
//
// 它对应原架构中「Service 层 + API 层」的合并：对外暴露 HTTP 接口，
// 内部由 Scheduler 常驻调度，任务与结果落到本地 SQLite。
type Service struct {
	sched  *Scheduler
	server *http.Server
}

// New 组装一个 Service。
func New(cfg config.Config, st store.Store, orch *orchestrator.Orchestrator, limiter *middleware.RateLimiter) *Service {
	sched := NewScheduler(st, orch, limiter, cfg.Scheduler)
	api := NewAPI(st, sched)
	return &Service{
		sched: sched,
		server: &http.Server{
			Addr:              fmt.Sprintf(":%d", cfg.Server.Port),
			Handler:           api.Routes(),
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       time.Minute,
		},
	}
}

// EnableCluster 在启动监听前接入节点协议。只有调度中心拥有数据库和调度器。
func (s *Service) EnableCluster(c *Cluster) {
	mux := http.NewServeMux()
	mux.Handle("/internal/worker/", c.Handler())
	mux.Handle("/", s.server.Handler)
	s.server.Handler = mux
	s.sched.cluster = c
}

// Start 启动调度器（后台 goroutine）并阻塞运行 HTTP 服务，直到 Stop 关闭。
func (s *Service) Start(ctx context.Context) error {
	// 先取得监听端口，避免重复启动时误回收正在运行的任务。
	listener, err := net.Listen("tcp", s.server.Addr)
	if err != nil {
		return err
	}
	schedCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_ = s.sched.Run(schedCtx)
	}()
	err = s.server.Serve(listener)
	cancel()
	<-finished
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Stop 优雅关闭：停止监听后 Start 取消调度并等待全部 worker 退出。
func (s *Service) Stop(ctx context.Context) error {
	return s.server.Shutdown(ctx)
}
