package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefault(t *testing.T) {
	c := Default()

	if c.Server.Port <= 0 {
		t.Errorf("Server.Port should be > 0, got %d", c.Server.Port)
	}
	if c.Server.MaxRetries != 2 {
		t.Errorf("Server.MaxRetries = %d, want 2", c.Server.MaxRetries)
	}
	if c.Server.RetryBaseDelay != 2*time.Second {
		t.Errorf("Server.RetryBaseDelay = %v, want 2s", c.Server.RetryBaseDelay)
	}
	if c.Scheduler.MaxConcurrency <= 0 {
		t.Errorf("Scheduler.MaxConcurrency should be > 0, got %d", c.Scheduler.MaxConcurrency)
	}
	if c.Scheduler.PollInterval <= 0 {
		t.Errorf("Scheduler.PollInterval should be > 0, got %v", c.Scheduler.PollInterval)
	}
	if c.Scheduler.ResultTTL <= 0 {
		t.Errorf("Scheduler.ResultTTL should be > 0, got %v", c.Scheduler.ResultTTL)
	}
	if c.Scheduler.SiteInterval <= 0 {
		t.Errorf("Scheduler.SiteInterval should be > 0, got %v", c.Scheduler.SiteInterval)
	}
	if c.Store.ArchiveDir != "" {
		t.Errorf("Store.ArchiveDir = %q, want empty", c.Store.ArchiveDir)
	}
	if c.Store.ArchiveRetention != 0 {
		t.Errorf("Store.ArchiveRetention = %v, want 0", c.Store.ArchiveRetention)
	}
}

// TestLoad 验证从完整 YAML 加载配置，含 time.Duration 字符串解析。
func TestLoad(t *testing.T) {
	path := writeTempConfig(t, `
server:
  port: 9090
  max_retries: 4
  retry_base_delay: 750ms
scheduler:
  poll_interval: 10s
  max_concurrency: 8
  result_ttl: 12h
  site_interval: 3s
store:
  path: custom.db
  archive_dir: custom-archive
  archive_retention: 72h
`)

	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Server.Port != 9090 {
		t.Errorf("port = %d, want 9090", c.Server.Port)
	}
	if c.Server.MaxRetries != 4 {
		t.Errorf("max_retries = %d, want 4", c.Server.MaxRetries)
	}
	if c.Server.RetryBaseDelay != 750*time.Millisecond {
		t.Errorf("retry_base_delay = %v, want 750ms", c.Server.RetryBaseDelay)
	}
	if c.Scheduler.MaxConcurrency != 8 {
		t.Errorf("max_concurrency = %d, want 8", c.Scheduler.MaxConcurrency)
	}
	if c.Scheduler.PollInterval != 10*time.Second {
		t.Errorf("poll_interval = %v, want 10s", c.Scheduler.PollInterval)
	}
	if c.Scheduler.ResultTTL != 12*time.Hour {
		t.Errorf("result_ttl = %v, want 12h", c.Scheduler.ResultTTL)
	}
	if c.Scheduler.SiteInterval != 3*time.Second {
		t.Errorf("site_interval = %v, want 3s", c.Scheduler.SiteInterval)
	}
	if c.Store.Path != "custom.db" {
		t.Errorf("path = %q, want custom.db", c.Store.Path)
	}
	if c.Store.ArchiveDir != "custom-archive" {
		t.Errorf("archive_dir = %q, want custom-archive", c.Store.ArchiveDir)
	}
	if c.Store.ArchiveRetention != 72*time.Hour {
		t.Errorf("archive_retention = %v, want 72h", c.Store.ArchiveRetention)
	}
}

// TestLoadPartial 验证配置文件只写部分字段时，其余保持默认值。
func TestLoadPartial(t *testing.T) {
	path := writeTempConfig(t, "server:\n  port: 7070\n")

	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Server.Port != 7070 {
		t.Errorf("port = %d, want 7070", c.Server.Port)
	}
	if c.Server.MaxRetries != Default().Server.MaxRetries {
		t.Errorf("max_retries should stay default, got %d", c.Server.MaxRetries)
	}
	if c.Server.RetryBaseDelay != Default().Server.RetryBaseDelay {
		t.Errorf("retry_base_delay should stay default, got %v", c.Server.RetryBaseDelay)
	}
	if c.Scheduler.PollInterval != Default().Scheduler.PollInterval {
		t.Errorf("poll_interval should stay default, got %v", c.Scheduler.PollInterval)
	}
	if c.Store.Path != Default().Store.Path {
		t.Errorf("path should stay default, got %q", c.Store.Path)
	}
	if c.Store.ArchiveDir != Default().Store.ArchiveDir {
		t.Errorf("archive_dir should stay default, got %q", c.Store.ArchiveDir)
	}
	if c.Store.ArchiveRetention != Default().Store.ArchiveRetention {
		t.Errorf("archive_retention should stay default, got %v", c.Store.ArchiveRetention)
	}
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"negative max retries", func(c *Config) { c.Server.MaxRetries = -1 }},
		{"negative retry base delay", func(c *Config) { c.Server.RetryBaseDelay = -time.Second }},
		{"zero poll interval", func(c *Config) { c.Scheduler.PollInterval = 0 }},
		{"negative poll interval", func(c *Config) { c.Scheduler.PollInterval = -time.Second }},
		{"zero max concurrency", func(c *Config) { c.Scheduler.MaxConcurrency = 0 }},
		{"negative max concurrency", func(c *Config) { c.Scheduler.MaxConcurrency = -1 }},
		{"negative archive retention", func(c *Config) { c.Store.ArchiveRetention = -time.Second }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Default()
			tt.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Fatal("Validate succeeded, want error")
			}
		})
	}
}

func TestLoadAllowsPermanentArchive(t *testing.T) {
	path := writeTempConfig(t, "store:\n  archive_dir: archive\n  archive_retention: 0s\n")

	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Store.ArchiveDir != "archive" {
		t.Errorf("archive_dir = %q, want archive", c.Store.ArchiveDir)
	}
	if c.Store.ArchiveRetention != 0 {
		t.Errorf("archive_retention = %v, want 0", c.Store.ArchiveRetention)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestLoadAllowsRetriesDisabled(t *testing.T) {
	path := writeTempConfig(t, "server:\n  max_retries: 0\n  retry_base_delay: 0s\n")

	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Server.MaxRetries != 0 {
		t.Errorf("max_retries = %d, want 0", c.Server.MaxRetries)
	}
	if c.Server.RetryBaseDelay != 0 {
		t.Errorf("retry_base_delay = %v, want 0s", c.Server.RetryBaseDelay)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

// writeTempConfig 写一个临时配置文件并返回路径。
func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}
