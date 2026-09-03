// Package main 是爬虫常驻服务的入口（fetcherd）。
//
// 与一次性 CLI（cmd/fetcher）不同，fetcherd 是一个长驻进程：
//   - 启动 HTTP API（提交任务 / 查任务 / 查结果 / 查状态）
//   - 内部 Scheduler 常驻轮询 tasks 表并执行抓取
//   - 结果持久化到 SQLite
//
// 用法：
//
//	fetcherd --port 8080 --db fetcher.db
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/config"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/middleware"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/orchestrator"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/pipeline"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/service"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"

	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/cnhnb"      // 触发惠农网 Extractor 自注册
	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/roujiaosuo" // 触发肉交所 Extractor 自注册
)

func main() {
	cfg := config.Default()

	var configPath string
	flag.StringVar(&configPath, "config", "", "配置文件路径（YAML，缺省用内置默认值）")
	flag.IntVar(&cfg.Server.Port, "port", cfg.Server.Port, "HTTP 监听端口")
	flag.DurationVar(&cfg.Scheduler.PollInterval, "poll-interval", cfg.Scheduler.PollInterval, "轮询 pending 任务的间隔")
	flag.IntVar(&cfg.Scheduler.MaxConcurrency, "concurrency", cfg.Scheduler.MaxConcurrency, "最大并发执行数")
	flag.DurationVar(&cfg.Scheduler.ResultTTL, "result-ttl", cfg.Scheduler.ResultTTL, "URL 去重有效期")
	flag.DurationVar(&cfg.Scheduler.SiteInterval, "site-interval", cfg.Scheduler.SiteInterval, "同一站点两次请求最小间隔")
	flag.StringVar(&cfg.Store.Path, "db", cfg.Store.Path, "SQLite 数据库文件路径")
	flag.Parse()

	// 加载配置文件（若指定），再用命令行显式指定的 flag 覆盖
	if configPath != "" {
		fileCfg, err := config.Load(configPath)
		if err != nil {
			log.Fatalf("加载配置失败: %v", err)
		}
		cfg = fileCfg
		applyFlagOverrides(&cfg)
	}

	// 打开数据库（含建表迁移）
	st, err := store.NewSQLite(cfg.Store.Path)
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// 组装爬虫核心：HTTP 抓取 + 浏览器抓取（SPA）+ 默认管线
	httpF := fetcher.NewHTTPFetcher(nil)
	browserF, err := fetcher.NewBrowserFetcher(fetcher.BrowserOptions{
		Headless:     cfg.Browser.Headless,
		ExecPath:     cfg.Browser.ExecPath,
		WaitSelector: cfg.Browser.WaitSelector,
		Timeout:      cfg.Browser.Timeout,
	})
	if err != nil {
		log.Printf("警告：浏览器初始化失败（SPA 站点抓取不可用）: %v", err)
		browserF = nil
	} else {
		defer browserF.Close()
	}
	pipe := pipeline.DefaultPipeline()
	orch := orchestrator.New(httpF, browserF, pipe)

	// 站点级限流
	limiter := middleware.NewRateLimiter(cfg.Scheduler.SiteInterval, task.SiteKey)

	svc := service.New(cfg, st, orch, limiter)

	// 信号处理：Ctrl+C / SIGTERM 优雅退出
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		errCh <- svc.Start(ctx)
	}()

	log.Printf("爬虫服务已启动，监听 :%d（数据库 %s）", cfg.Server.Port, cfg.Store.Path)

	select {
	case <-ctx.Done():
		log.Println("收到退出信号，优雅关闭中…")
	case err := <-errCh:
		if err != nil {
			log.Fatalf("服务异常退出: %v", err)
		}
		return
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := svc.Stop(shutdownCtx); err != nil {
		log.Printf("关闭失败: %v", err)
	}
	<-errCh
	log.Println("已退出")
}

// applyFlagOverrides 用命令行「显式指定」的 flag 覆盖配置文件里的值。
// flag.Visit 只回调用户实际传过的 flag（不含默认值），因此未指定的项保持文件值。
func applyFlagOverrides(cfg *config.Config) {
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "port":
			cfg.Server.Port, _ = strconv.Atoi(f.Value.String())
		case "poll-interval":
			cfg.Scheduler.PollInterval, _ = time.ParseDuration(f.Value.String())
		case "concurrency":
			cfg.Scheduler.MaxConcurrency, _ = strconv.Atoi(f.Value.String())
		case "result-ttl":
			cfg.Scheduler.ResultTTL, _ = time.ParseDuration(f.Value.String())
		case "site-interval":
			cfg.Scheduler.SiteInterval, _ = time.ParseDuration(f.Value.String())
		case "db":
			cfg.Store.Path = f.Value.String()
		}
	})
}
