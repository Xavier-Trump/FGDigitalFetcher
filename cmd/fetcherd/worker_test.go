package main

import (
	"errors"
	"flag"
	"strings"
	"testing"
)

func TestParseWorkerOptions(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want workerOptions
	}{
		{
			name: "http worker",
			args: []string{"--coordinator", "http://coordinator:8080", "--name", "worker-1"},
			want: workerOptions{coordinator: "http://coordinator:8080", name: "worker-1"},
		},
		{
			name: "browser worker",
			args: []string{"--browser", "--name", " worker-2 ", "--coordinator", " https://coordinator.example "},
			want: workerOptions{coordinator: "https://coordinator.example", name: "worker-2", withBrowser: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseWorkerOptions(tt.args, nil)
			if err != nil {
				t.Fatalf("parseWorkerOptions: %v", err)
			}
			if got != tt.want {
				t.Errorf("options = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseWorkerOptionsErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "missing coordinator", args: []string{"--name", "worker-1"}},
		{name: "missing name", args: []string{"--coordinator", "http://coordinator:8080"}},
		{name: "blank name", args: []string{"--coordinator", "http://coordinator:8080", "--name", "  "}},
		{name: "positional argument", args: []string{"--coordinator", "http://coordinator:8080", "--name", "worker-1", "extra"}},
		{name: "unknown flag", args: []string{"--token", "secret"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output strings.Builder
			if _, err := parseWorkerOptions(tt.args, &output); err == nil {
				t.Fatal("parseWorkerOptions succeeded, want error")
			}
			if strings.Contains(output.String(), "secret") {
				t.Fatalf("parser output leaked token: %q", output.String())
			}
		})
	}
}

func TestParseWorkerOptionsHelp(t *testing.T) {
	var output strings.Builder
	_, err := parseWorkerOptions([]string{"--help"}, &output)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseWorkerOptions error = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"--coordinator", "--name", "--browser", workerTokenEnv} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("worker help missing %q:\n%s", want, output.String())
		}
	}
}

func TestRequireWorkerToken(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		present bool
		want    string
		wantErr bool
	}{
		{name: "present", value: "secret-token", present: true, want: "secret-token"},
		{name: "missing", present: false, wantErr: true},
		{name: "empty", value: "", present: true, wantErr: true},
		{name: "whitespace", value: " \t ", present: true, wantErr: true},
		{name: "embedded whitespace", value: "secret token", present: true, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookup := func(key string) (string, bool) {
				if key != workerTokenEnv {
					t.Fatalf("lookup key = %q, want %q", key, workerTokenEnv)
				}
				return tt.value, tt.present
			}
			got, err := requireWorkerToken(lookup)
			if tt.wantErr {
				if err == nil {
					t.Fatal("requireWorkerToken succeeded, want error")
				}
				if strings.Contains(err.Error(), tt.value) && tt.value != "" {
					t.Fatalf("error leaked token: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("requireWorkerToken: %v", err)
			}
			if got != tt.want {
				t.Errorf("token = %q, want %q", got, tt.want)
			}
		})
	}
}
