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
}

// TestLoad 验证从完整 YAML 加载配置，含 time.Duration 字符串解析。
func TestLoad(t *testing.T) {
	path := writeTempConfig(t, `
server:
  port: 9090
scheduler:
  poll_interval: 10s
  max_concurrency: 8
  result_ttl: 12h
  site_interval: 3s
store:
  path: custom.db
`)

	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Server.Port != 9090 {
		t.Errorf("port = %d, want 9090", c.Server.Port)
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
	if c.Scheduler.PollInterval != Default().Scheduler.PollInterval {
		t.Errorf("poll_interval should stay default, got %v", c.Scheduler.PollInterval)
	}
	if c.Store.Path != Default().Store.Path {
		t.Errorf("path should stay default, got %q", c.Store.Path)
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
