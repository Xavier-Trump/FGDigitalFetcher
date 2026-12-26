// Package config 定义爬虫服务的运行配置。
//
// 支持两种来源：内置默认值（Default）+ 可选 YAML 配置文件（Load），
// 命令行 flag 可在加载后再覆盖（见 cmd/fetcherd）。
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config 是爬虫服务的整体配置。
type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Scheduler SchedulerConfig `yaml:"scheduler"`
	Store     StoreConfig     `yaml:"store"`
	Browser   BrowserConfig   `yaml:"browser"`
}

// ServerConfig 是 HTTP 服务配置。
type ServerConfig struct {
	Distributed    bool          `yaml:"-"` // 仅由 --distributed 显式启用
	Port           int           `yaml:"port"`
	MaxRetries     int           `yaml:"max_retries"`      // HTTP 抓取失败后的最大重试次数，0 表示关闭
	RetryBaseDelay time.Duration `yaml:"retry_base_delay"` // HTTP 重试指数退避的起始延迟
}

// SchedulerConfig 是调度器配置。
type SchedulerConfig struct {
	PollInterval   time.Duration `yaml:"poll_interval"`   // 轮询 pending 任务的间隔
	MaxConcurrency int           `yaml:"max_concurrency"` // 最大并发执行数
	ResultTTL      time.Duration `yaml:"result_ttl"`      // URL 去重有效期
	SiteInterval   time.Duration `yaml:"site_interval"`   // 同一站点两次请求的最小间隔
}

// StoreConfig 是持久化配置。
type StoreConfig struct {
	Path             string        `yaml:"path"`
	ArchiveDir       string        `yaml:"archive_dir"`       // 归档目录
	ArchiveRetention time.Duration `yaml:"archive_retention"` // 归档保留时长，0 表示永久保留
}

// BrowserConfig 是浏览器抓取（chromedp）配置。
type BrowserConfig struct {
	Headless     bool          `yaml:"headless"`      // 无头模式
	ExecPath     string        `yaml:"exec_path"`     // 浏览器可执行文件路径，空则自动探测
	WaitSelector string        `yaml:"wait_selector"` // 渲染完成判定：等待该选择器可见，空则等 body 就绪
	Timeout      time.Duration `yaml:"timeout"`       // 单次抓取超时
}

// Default 返回一套开箱即用的默认配置。
func Default() Config {
	return Config{
		Server: ServerConfig{
			Port:           8080,
			MaxRetries:     2,
			RetryBaseDelay: 2 * time.Second,
		},
		Scheduler: SchedulerConfig{
			PollInterval:   5 * time.Second,
			MaxConcurrency: 4,
			ResultTTL:      24 * time.Hour,
			SiteInterval:   2 * time.Second,
		},
		Store: StoreConfig{Path: "fetcher.db"},
		Browser: BrowserConfig{
			Headless: true,
			Timeout:  30 * time.Second,
		},
	}
}

// Load 从 YAML 文件加载配置。
//
// 以 Default() 为底、用文件内容覆盖已提供的字段，因此配置文件可以只写
// 需要改动的项，其余走默认值。
func Load(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config: %w", err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}
	return cfg, nil
}

// Validate 校验会导致重试策略异常或调度器 panic 的配置项。
func (c Config) Validate() error {
	if c.Server.MaxRetries < 0 {
		return fmt.Errorf("server.max_retries must be >= 0: %d", c.Server.MaxRetries)
	}
	if c.Server.RetryBaseDelay < 0 {
		return fmt.Errorf("server.retry_base_delay must be >= 0: %v", c.Server.RetryBaseDelay)
	}
	if c.Scheduler.PollInterval <= 0 {
		return fmt.Errorf("scheduler.poll_interval must be > 0: %v", c.Scheduler.PollInterval)
	}
	if c.Scheduler.MaxConcurrency <= 0 {
		return fmt.Errorf("scheduler.max_concurrency must be > 0: %d", c.Scheduler.MaxConcurrency)
	}
	if c.Store.ArchiveRetention < 0 {
		return fmt.Errorf("store.archive_retention must be >= 0: %v", c.Store.ArchiveRetention)
	}
	return nil
}
