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
//	fetcherd --distributed --port 8080 --db fetcher.db
//	fetcherd worker --coordinator http://127.0.0.1:8080 --name worker-1 [--browser]
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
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
	if len(os.Args) > 1 && os.Args[1] == "worker" {
		if err := runWorker(os.Args[2:], os.Stderr); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return
			}
			log.Printf("worker 启动失败: %v", err)
			os.Exit(1)
		}
		return
	}

	fs := flag.NewFlagSet(os.Args[0], flag.ExitOnError)
	cfg, err := loadConfig(os.Args[1:], fs)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	var cluster *service.Cluster
	if cfg.Server.Distributed {
		token, err := requireWorkerToken(os.LookupEnv)
		if err != nil {
			log.Fatalf("启动调度中心失败: %v", err)
		}
		cluster, err = service.NewCluster(token, cfg)
		if err != nil {
			log.Fatalf("启动调度中心失败: %v", err)
		}
	}

	// 打开数据库（含建表迁移）
	st, err := store.NewSQLite(cfg.Store.Path)
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// 组装爬虫核心：HTTP 抓取 + 浏览器抓取（SPA）+ 默认管线
	var httpF fetcher.Fetcher
	var browserF fetcher.Fetcher
	if cluster != nil {
		httpF = cluster.Fetcher("http")
		browserF = cluster.Fetcher("browser")
	} else {
		localHTTP := fetcher.NewHTTPFetcher(nil)
		localHTTP.SetRetryPolicy(cfg.Server.MaxRetries, cfg.Server.RetryBaseDelay)
		httpF = localHTTP

		browser, err := fetcher.NewBrowserFetcher(fetcher.BrowserOptions{
			Headless:     cfg.Browser.Headless,
			ExecPath:     cfg.Browser.ExecPath,
			WaitSelector: cfg.Browser.WaitSelector,
			Timeout:      cfg.Browser.Timeout,
		})
		if err != nil {
			log.Printf("警告：浏览器初始化失败（SPA 站点抓取不可用）: %v", err)
		} else {
			browserF = browser
			defer browser.Close()
		}
	}
	pipe := pipeline.DefaultPipeline()
	orch := orchestrator.New(httpF, browserF, pipe)

	// 站点级限流
	limiter := middleware.NewRateLimiter(cfg.Scheduler.SiteInterval, task.SiteKey)

	svc := service.New(cfg, st, orch, limiter)
	if cluster != nil {
		svc.EnableCluster(cluster)
	}

	// 信号处理：Ctrl+C / SIGTERM 优雅退出
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	archive, err := store.NewArchive(cfg.Store.ArchiveDir, cfg.Store.ArchiveRetention)
	if err != nil {
		log.Fatalf("打开归档目录失败: %v", err)
	}
	if archive != nil {
		ctx = orchestrator.WithArchive(ctx, archive)
		if cfg.Store.ArchiveRetention > 0 {
			go pruneArchives(ctx, archive, cfg.Store.ArchiveRetention)
		}
	}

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

// loadConfig 加载可选 YAML 配置，并用命令行显式指定的 flag 覆盖同名项。
func loadConfig(args []string, fs *flag.FlagSet) (config.Config, error) {
	defaults := config.Default()
	overrides := defaults
	var configPath string

	fs.StringVar(&configPath, "config", "", "配置文件路径（YAML，缺省用内置默认值）")
	fs.IntVar(&overrides.Server.Port, "port", defaults.Server.Port, "HTTP 监听端口")
	fs.DurationVar(&overrides.Scheduler.PollInterval, "poll-interval", defaults.Scheduler.PollInterval, "轮询 pending 任务的间隔")
	fs.IntVar(&overrides.Scheduler.MaxConcurrency, "concurrency", defaults.Scheduler.MaxConcurrency, "最大并发执行数")
	fs.DurationVar(&overrides.Scheduler.ResultTTL, "result-ttl", defaults.Scheduler.ResultTTL, "URL 去重有效期")
	fs.DurationVar(&overrides.Scheduler.SiteInterval, "site-interval", defaults.Scheduler.SiteInterval, "同一站点两次请求最小间隔")
	fs.StringVar(&overrides.Store.Path, "db", defaults.Store.Path, "SQLite 数据库文件路径")
	fs.StringVar(&overrides.Store.ArchiveDir, "archive-dir", defaults.Store.ArchiveDir, "归档目录")
	fs.DurationVar(&overrides.Store.ArchiveRetention, "archive-retention", defaults.Store.ArchiveRetention, "归档保留时长（0 表示永久保留）")
	fs.BoolVar(&overrides.Server.Distributed, "distributed", false, "作为调度中心启用分布式模式")
	fs.Usage = func() {
		printUsage(fs.Output(), fs.Name())
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return config.Config{}, err
	}

	cfg := defaults
	if configPath != "" {
		loaded, err := config.Load(configPath)
		if err != nil {
			return config.Config{}, err
		}
		cfg = loaded
	}

	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "port":
			cfg.Server.Port = overrides.Server.Port
		case "poll-interval":
			cfg.Scheduler.PollInterval = overrides.Scheduler.PollInterval
		case "concurrency":
			cfg.Scheduler.MaxConcurrency = overrides.Scheduler.MaxConcurrency
		case "result-ttl":
			cfg.Scheduler.ResultTTL = overrides.Scheduler.ResultTTL
		case "site-interval":
			cfg.Scheduler.SiteInterval = overrides.Scheduler.SiteInterval
		case "db":
			cfg.Store.Path = overrides.Store.Path
		case "archive-dir":
			cfg.Store.ArchiveDir = overrides.Store.ArchiveDir
		case "archive-retention":
			cfg.Store.ArchiveRetention = overrides.Store.ArchiveRetention
		case "distributed":
			cfg.Server.Distributed = overrides.Server.Distributed
		}
	})
	if err := cfg.Validate(); err != nil {
		return config.Config{}, err
	}
	return cfg, nil
}

func pruneArchives(ctx context.Context, archive *store.Archive, retention time.Duration) {
	ticker := time.NewTicker(min(time.Hour, max(time.Second, retention)))
	defer ticker.Stop()
	for {
		if err := archive.Prune(time.Now()); err != nil {
			log.Printf("清理过期归档失败: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func printUsage(output io.Writer, program string) {
	fmt.Fprintf(output, `Fetcherd — 分布式抓取服务

用法:
  %[1]s [flags]                         单机模式（默认）
  %[1]s --distributed [flags]           调度中心模式，不启动本机浏览器
  %[1]s worker --coordinator URL --name NAME [--browser]
                                        执行调度中心分发的抓取任务

环境变量:
  %[2]s                      调度中心与 worker 共享的鉴权令牌
                                        分布式模式必填，禁止通过命令行传入

选项:
`, program, workerTokenEnv)
}
