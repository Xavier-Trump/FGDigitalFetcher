package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
)

const (
	replayQuotesURL  = "https://quotes.toscrape.com/scroll"
	replayQuotesHTML = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>Quotes to Scrape</title></head>
<body>
  <div class="container">
    <div class="quotes">
      <div class="quote">
        <span class="text">“The only way to do great work is to love what you do.”</span>
        <small class="author">Steve Jobs</small>
        <div class="tags"><a class="tag">inspiration</a><a class="tag">work</a></div>
      </div>
      <div class="quote">
        <span class="text">“Life is what happens when you're busy making other plans.”</span>
        <small class="author">John Lennon</small>
        <div class="tags"><a class="tag">life</a></div>
      </div>
    </div>
  </div>
</body>
</html>`
)

func replayQuotesPage(rawHTML string) *model.Page {
	return &model.Page{
		URL:         replayQuotesURL,
		StatusCode:  200,
		RawHTML:     rawHTML,
		ContentType: "text/html; charset=utf-8",
	}
}

func saveReplayFixture(t *testing.T, page *model.Page, capturedAt time.Time) string {
	t.Helper()

	dir := t.TempDir()
	archive, err := store.NewArchive(dir, 24*time.Hour)
	if err != nil {
		t.Fatalf("NewArchive: %v", err)
	}
	filePath, err := archive.Save(page, capturedAt)
	if err != nil {
		t.Fatalf("Archive.Save: %v", err)
	}
	return filePath
}

func decodeReplayOutput(t *testing.T, stdout []byte) model.ScrapeResult {
	t.Helper()

	var result model.ScrapeResult
	if err := json.Unmarshal(stdout, &result); err != nil {
		t.Fatalf("stdout is not a single JSON document: %v\n%s", err, stdout)
	}
	return result
}

func TestReplayUsesDefaultFieldsAndPreservesCaptureTime(t *testing.T) {
	capturedAt := time.Now().UTC().Add(-time.Hour)
	filePath := saveReplayFixture(t, replayQuotesPage(replayQuotesHTML), capturedAt)
	before, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read archive before replay: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := runReplay(context.Background(), []string{"--file", filePath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("runReplay exit code = %d, stderr = %q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}

	result := decodeReplayOutput(t, stdout.Bytes())
	if result.URL != replayQuotesURL {
		t.Errorf("result URL = %q, want %q", result.URL, replayQuotesURL)
	}
	if !result.Timestamp.Equal(capturedAt) {
		t.Errorf("result timestamp = %v, want captured time %v", result.Timestamp, capturedAt)
	}
	if len(result.Fields) != 2 {
		t.Fatalf("result fields = %#v, want quotes and count", result.Fields)
	}

	quotes, ok := result.Fields["quotes"].Value.([]any)
	if !ok || len(quotes) != 2 {
		t.Errorf("quotes = %#v, want two quotes", result.Fields["quotes"].Value)
	}
	count, ok := result.Fields["count"].Value.(float64)
	if !ok || count != 2 {
		t.Errorf("count = %#v, want 2", result.Fields["count"].Value)
	}

	after, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read archive after replay: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Error("replay modified its archive input")
	}
}

func TestReplayAcceptsSelectedFields(t *testing.T) {
	capturedAt := time.Now().UTC().Add(-time.Hour)
	filePath := saveReplayFixture(t, replayQuotesPage(replayQuotesHTML), capturedAt)

	var stdout, stderr bytes.Buffer
	code := runReplay(context.Background(), []string{
		"--file", filePath,
		"--fields", " count, count ",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("runReplay exit code = %d, stderr = %q", code, stderr.String())
	}

	result := decodeReplayOutput(t, stdout.Bytes())
	if len(result.Fields) != 1 {
		t.Fatalf("result fields = %#v, want only count", result.Fields)
	}
	if _, ok := result.Fields["count"]; !ok {
		t.Errorf("result fields = %#v, want count", result.Fields)
	}
	if _, ok := result.Fields["quotes"]; ok {
		t.Errorf("result fields unexpectedly include unrequested quotes: %#v", result.Fields)
	}
}

func TestReplayReportsExtractionFailures(t *testing.T) {
	tests := []struct {
		name string
		html string
		want string
	}{
		{
			name: "unrendered page",
			html: `<html><body><div class="quotes"></div><p>This offline fixture is deliberately long enough for content validation but has no rendered quotes.</p></body></html>`,
			want: "quotes",
		},
		{
			name: "missing requested field",
			html: replayQuotesHTML,
			want: "not_a_field",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capturedAt := time.Now().UTC().Add(-time.Hour)
			filePath := saveReplayFixture(t, replayQuotesPage(tt.html), capturedAt)
			args := []string{"--file", filePath}
			if tt.name == "missing requested field" {
				args = append(args, "--fields", "quotes,"+tt.want)
			}

			var stdout, stderr bytes.Buffer
			code := runReplay(context.Background(), args, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("runReplay exit code = 0, stdout = %q", stdout.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty on failure", stdout.String())
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr = %q, want substring %q", stderr.String(), tt.want)
			}
		})
	}
}

func TestReplayReportsUnreadableArchive(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "missing.archive")
	var stdout, stderr bytes.Buffer
	code := runReplay(context.Background(), []string{"--file", filePath}, &stdout, &stderr)
	if code == 0 {
		t.Fatal("runReplay exit code = 0, want nonzero")
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
	if !strings.Contains(stderr.String(), "fetcher replay:") {
		t.Errorf("stderr = %q, want replay error prefix", stderr.String())
	}
}

func TestReplayRejectsInvalidArguments(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing file", args: nil, want: "--file"},
		{name: "positional argument", args: []string{"archive.json"}, want: "unexpected positional argument"},
		{name: "empty field name", args: []string{"--file", "archive.json", "--fields", "quotes,"}, want: "--fields"},
		{name: "empty fields", args: []string{"--file", "archive.json", "--fields", ""}, want: "--fields"},
		{name: "unknown flag", args: []string{"--unknown"}, want: "flag provided but not defined"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := runReplay(context.Background(), tt.args, &stdout, &stderr)
			if code != 2 {
				t.Fatalf("runReplay exit code = %d, want 2, stderr = %q", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty", stdout.String())
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr = %q, want substring %q", stderr.String(), tt.want)
			}
		})
	}
}

func TestReplayHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runReplay(context.Background(), []string{"--help"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("runReplay help exit code = %d, want 0", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
	for _, want := range []string{"--file", "--fields"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("help text missing %q:\n%s", want, stderr.String())
		}
	}
}
