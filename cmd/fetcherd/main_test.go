package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/config"
)

const fullConfigYAML = `
server:
  port: 9090
  max_retries: 3
  retry_base_delay: 750ms
scheduler:
  poll_interval: 11s
  max_concurrency: 9
  result_ttl: 12h
  site_interval: 3s
store:
  path: from-config.db
  archive_dir: archive-from-config
  archive_retention: 72h
`

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	fullPath := filepath.Join(dir, "full.yaml")
	partialPath := filepath.Join(dir, "partial.yaml")
	writeYAML(t, fullPath, fullConfigYAML)
	writeYAML(t, partialPath, "server:\n  port: 7070\n")

	defaults := config.Default()
	yamlCfg := config.Config{
		Server: config.ServerConfig{
			Port:           9090,
			MaxRetries:     3,
			RetryBaseDelay: 750 * time.Millisecond,
		},
		Scheduler: config.SchedulerConfig{
			PollInterval:   11 * time.Second,
			MaxConcurrency: 9,
			ResultTTL:      12 * time.Hour,
			SiteInterval:   3 * time.Second,
		},
		Store: config.StoreConfig{
			Path:             "from-config.db",
			ArchiveDir:       "archive-from-config",
			ArchiveRetention: 72 * time.Hour,
		},
		Browser: defaults.Browser,
	}
	cliCfg := config.Config{
		Server: config.ServerConfig{
			Port:           7070,
			MaxRetries:     3,
			RetryBaseDelay: 750 * time.Millisecond,
		},
		Scheduler: config.SchedulerConfig{
			PollInterval:   90 * time.Second,
			MaxConcurrency: 2,
			ResultTTL:      48 * time.Hour,
			SiteInterval:   750 * time.Millisecond,
		},
		Store: config.StoreConfig{
			Path:             "from-flag.db",
			ArchiveDir:       "archive-from-flag",
			ArchiveRetention: 48 * time.Hour,
		},
		Browser: defaults.Browser,
	}
	cliDefaultRetryCfg := cliCfg
	cliDefaultRetryCfg.Server.MaxRetries = defaults.Server.MaxRetries
	cliDefaultRetryCfg.Server.RetryBaseDelay = defaults.Server.RetryBaseDelay
	partialCfg := config.Config{
		Server: config.ServerConfig{
			Port:           7070,
			MaxRetries:     defaults.Server.MaxRetries,
			RetryBaseDelay: defaults.Server.RetryBaseDelay,
		},
		Scheduler: defaults.Scheduler,
		Store:     defaults.Store,
		Browser:   defaults.Browser,
	}

	portDefault := yamlCfg
	portDefault.Server.Port = defaults.Server.Port
	pollDefault := yamlCfg
	pollDefault.Scheduler.PollInterval = defaults.Scheduler.PollInterval
	concurrencyDefault := yamlCfg
	concurrencyDefault.Scheduler.MaxConcurrency = defaults.Scheduler.MaxConcurrency
	ttlDefault := yamlCfg
	ttlDefault.Scheduler.ResultTTL = defaults.Scheduler.ResultTTL
	siteIntervalDefault := yamlCfg
	siteIntervalDefault.Scheduler.SiteInterval = defaults.Scheduler.SiteInterval
	dbDefault := yamlCfg
	dbDefault.Store.Path = defaults.Store.Path
	archiveDirDefault := yamlCfg
	archiveDirDefault.Store.ArchiveDir = defaults.Store.ArchiveDir
	archiveRetentionDefault := yamlCfg
	archiveRetentionDefault.Store.ArchiveRetention = defaults.Store.ArchiveRetention

	customFlags := []string{
		"--port", "7070",
		"--poll-interval", "1m30s",
		"--concurrency", "2",
		"--result-ttl", "48h",
		"--site-interval", "750ms",
		"--db", "from-flag.db",
		"--archive-dir", "archive-from-flag",
		"--archive-retention", "48h",
	}
	tests := []struct {
		name string
		args []string
		want config.Config
	}{
		{"YAML values for omitted flags", []string{"--config", fullPath}, yamlCfg},
		{"explicit flags override YAML", append([]string{"--config", fullPath}, customFlags...), cliCfg},
		{"no YAML uses defaults", nil, defaults},
		{"no YAML uses explicit flags", customFlags, cliDefaultRetryCfg},
		{"partial YAML keeps defaults", []string{"--config", partialPath}, partialCfg},
		{"port explicit default", []string{"--config", fullPath, "--port", fmt.Sprint(defaults.Server.Port)}, portDefault},
		{"poll interval explicit default", []string{"--config", fullPath, "--poll-interval", defaults.Scheduler.PollInterval.String()}, pollDefault},
		{"concurrency explicit default", []string{"--config", fullPath, "--concurrency", fmt.Sprint(defaults.Scheduler.MaxConcurrency)}, concurrencyDefault},
		{"result ttl explicit default", []string{"--config", fullPath, "--result-ttl", defaults.Scheduler.ResultTTL.String()}, ttlDefault},
		{"site interval explicit default", []string{"--config", fullPath, "--site-interval", defaults.Scheduler.SiteInterval.String()}, siteIntervalDefault},
		{"database explicit default", []string{"--config", fullPath, "--db", defaults.Store.Path}, dbDefault},
		{"archive dir explicit default", []string{"--config", fullPath, "--archive-dir", defaults.Store.ArchiveDir}, archiveDirDefault},
		{"archive retention explicit default", []string{"--config", fullPath, "--archive-retention", defaults.Store.ArchiveRetention.String()}, archiveRetentionDefault},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseConfig(tt.args...)
			if err != nil {
				t.Fatalf("loadConfig: %v", err)
			}
			if got != tt.want {
				t.Errorf("config = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadConfigErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr error
	}{
		{"missing YAML", []string{"--config", filepath.Join(t.TempDir(), "missing.yaml")}, nil},
		{"invalid duration", []string{"--result-ttl", "tomorrow"}, nil},
		{"invalid port", []string{"--port", "8080x"}, nil},
		{"negative poll interval", []string{"--poll-interval", "-1s"}, nil},
		{"zero poll interval", []string{"--poll-interval", "0s"}, nil},
		{"zero concurrency", []string{"--concurrency", "0"}, nil},
		{"negative concurrency", []string{"--concurrency", "-1"}, nil},
		{"invalid archive retention", []string{"--archive-retention", "forever"}, nil},
		{"negative archive retention", []string{"--archive-retention", "-1s"}, nil},
		{"help", []string{"--help"}, flag.ErrHelp},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseConfig(tt.args...)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("loadConfig error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err == nil {
				t.Fatal("loadConfig succeeded, want error")
			}
		})
	}
}

func TestLoadConfigFlagsOverrideInvalidYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid-scheduler.yaml")
	writeYAML(t, path, "scheduler:\n  poll_interval: 0s\n  max_concurrency: 0\n")

	got, err := parseConfig(
		"--config", path,
		"--poll-interval", "1s",
		"--concurrency", "2",
	)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if got.Scheduler.PollInterval != time.Second {
		t.Errorf("poll_interval = %v, want 1s", got.Scheduler.PollInterval)
	}
	if got.Scheduler.MaxConcurrency != 2 {
		t.Errorf("max_concurrency = %d, want 2", got.Scheduler.MaxConcurrency)
	}
}

func TestLoadConfigDistributed(t *testing.T) {
	defaults, err := parseConfig()
	if err != nil {
		t.Fatalf("loadConfig defaults: %v", err)
	}
	if defaults.Server.Distributed {
		t.Fatal("default server.distributed = true, want false")
	}

	distributed, err := parseConfig("--distributed")
	if err != nil {
		t.Fatalf("loadConfig --distributed: %v", err)
	}
	if !distributed.Server.Distributed {
		t.Fatal("server.distributed = false, want true")
	}
}

func TestPrintUsage(t *testing.T) {
	var output strings.Builder
	printUsage(&output, "fetcherd")
	for _, want := range []string{"--distributed", "worker --coordinator", workerTokenEnv, "本机浏览器"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("usage missing %q:\n%s", want, output.String())
		}
	}
}

func parseConfig(args ...string) (config.Config, error) {
	fs := flag.NewFlagSet("fetcherd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return loadConfig(args, fs)
}

func writeYAML(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}
