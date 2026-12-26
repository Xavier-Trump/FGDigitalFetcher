package store

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func TestNewArchiveConfiguration(t *testing.T) {
	if _, err := NewArchive("", -time.Second); err == nil {
		t.Fatal("NewArchive accepted a negative retention")
	}

	archive, err := NewArchive("", 0)
	if err != nil {
		t.Fatalf("NewArchive disabled: %v", err)
	}
	if archive != nil {
		t.Fatalf("NewArchive disabled = %#v, want nil", archive)
	}

	dir := filepath.Join(t.TempDir(), "nested", "archive")
	archive, err = NewArchive(dir, time.Hour)
	if err != nil {
		t.Fatalf("NewArchive: %v", err)
	}
	if archive == nil {
		t.Fatal("NewArchive returned nil for a directory")
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("archive directory was not created: info=%v err=%v", info, err)
	}
}

func TestArchiveSaveReadRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "archives")
	archive, err := NewArchive(dir, 0)
	if err != nil {
		t.Fatalf("NewArchive: %v", err)
	}

	captured := time.Date(2026, time.March, 4, 5, 6, 7, 123456789,
		time.FixedZone("UTC+8", 8*60*60))
	page := &model.Page{
		URL:         "https://example.test/article?a=1",
		StatusCode:  201,
		RawHTML:     "<!doctype html><title>archive</title><p>正文</p>",
		ContentType: "text/html; charset=utf-8",
		Headers:     map[string][]string{"Authorization": {"secret"}},
		Cookies:     []*http.Cookie{{Name: "session", Value: "secret"}},
		RetryCount:  2,
	}

	path, err := archive.Save(page, captured)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !filepath.IsAbs(path) {
		t.Fatalf("Save path = %q, want absolute", path)
	}
	if _, ok := parseArchiveNameTime(filepath.Base(path)); !ok {
		t.Fatalf("Save filename %q does not use the strict archive format", filepath.Base(path))
	}

	got, gotCaptured, err := ReadArchive(path)
	if err != nil {
		t.Fatalf("ReadArchive: %v", err)
	}
	if got.URL != page.URL || got.StatusCode != page.StatusCode ||
		got.ContentType != page.ContentType || got.RawHTML != page.RawHTML {
		t.Fatalf("round trip page = %#v, want fields from %#v", got, page)
	}
	if got.Headers != nil || got.Cookies != nil || got.RetryCount != 0 {
		t.Fatalf("round trip retained forbidden fields: %#v", got)
	}
	if !gotCaptured.Equal(captured) || gotCaptured.Location() != time.UTC {
		t.Fatalf("capture time = %v, want %v in UTC", gotCaptured, captured.UTC())
	}

	payload := readGzipPayload(t, path)
	var document map[string]any
	if err := json.Unmarshal(payload, &document); err != nil {
		t.Fatalf("decode saved JSON: %v", err)
	}
	if len(document) != 3 {
		t.Fatalf("top-level keys = %v, want version, captured_at, page", document)
	}
	pageDocument, ok := document["page"].(map[string]any)
	if !ok {
		t.Fatalf("page value = %T, want object", document["page"])
	}
	if len(pageDocument) != 4 {
		t.Fatalf("page keys = %v, want only url, status_code, content_type, raw_html", pageDocument)
	}
	if bytes.Contains(payload, []byte("Authorization")) ||
		bytes.Contains(payload, []byte("session")) ||
		bytes.Contains(payload, []byte("headers")) ||
		bytes.Contains(payload, []byte("cookies")) {
		t.Fatalf("saved payload contains forbidden headers or cookies: %s", payload)
	}
}

func TestArchiveAllowsTenMiBHTML(t *testing.T) {
	archive, err := NewArchive(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("NewArchive: %v", err)
	}
	html := strings.Repeat("<", maxArchivedHTMLBytes)
	captured := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)

	path, err := archive.Save(&model.Page{URL: "https://example.test/large", RawHTML: html}, captured)
	if err != nil {
		t.Fatalf("Save ten MiB HTML: %v", err)
	}
	got, gotCaptured, err := ReadArchive(path)
	if err != nil {
		t.Fatalf("ReadArchive ten MiB HTML: %v", err)
	}
	if got.RawHTML != html || !gotCaptured.Equal(captured) {
		t.Fatal("ten MiB HTML archive changed during round trip")
	}

	if _, err := archive.Save(&model.Page{RawHTML: html + "x"}, captured); err == nil {
		t.Fatal("Save accepted HTML larger than ten MiB")
	}

	tooLargePath := archiveFixturePath(t, captured, "0123456789abcdef0123456789abcdef")
	writeGzipJSON(t, tooLargePath, archiveRecord{
		Version:    archiveVersion,
		CapturedAt: captured,
		Page:       archivedPage{RawHTML: html + "x"},
	})
	if _, _, err := ReadArchive(tooLargePath); err == nil {
		t.Fatal("ReadArchive accepted HTML larger than ten MiB")
	}
}

func TestReadArchiveRejectsInvalidInputs(t *testing.T) {
	captured := time.Date(2026, time.February, 3, 4, 5, 6, 7, time.UTC)
	validPage := archivedPage{
		URL:         "https://example.test/",
		StatusCode:  200,
		ContentType: "text/html",
		RawHTML:     "<p>ok</p>",
	}

	tests := []struct {
		name  string
		write func(*testing.T, string)
	}{
		{
			name: "corrupt gzip",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeFile(t, path, []byte("not gzip"))
			},
		},
		{
			name: "corrupt checksum",
			write: func(t *testing.T, path string) {
				t.Helper()
				archive, err := NewArchive(t.TempDir(), 0)
				if err != nil {
					t.Fatalf("NewArchive: %v", err)
				}
				saved, err := archive.Save(&model.Page{URL: validPage.URL, RawHTML: validPage.RawHTML}, captured)
				if err != nil {
					t.Fatalf("Save: %v", err)
				}
				data, err := os.ReadFile(saved)
				if err != nil {
					t.Fatalf("ReadFile: %v", err)
				}
				data[len(data)-1] ^= 0xff
				writeFile(t, path, data)
			},
		},
		{
			name: "malformed json",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeGzipBytes(t, path, []byte("{"))
			},
		},
		{
			name: "wrong version",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeGzipJSON(t, path, archiveRecord{
					Version:    archiveVersion + 1,
					CapturedAt: captured,
					Page:       validPage,
				})
			},
		},
		{
			name: "missing capture time",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeGzipJSON(t, path, archiveRecord{
					Version: archiveVersion,
					Page:    validPage,
				})
			},
		},
		{
			name: "headers field",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeGzipJSON(t, path, map[string]any{
					"version":     archiveVersion,
					"captured_at": captured,
					"page": map[string]any{
						"url":          validPage.URL,
						"status_code":  validPage.StatusCode,
						"content_type": validPage.ContentType,
						"raw_html":     validPage.RawHTML,
						"headers":      map[string][]string{"Set-Cookie": {"secret"}},
					},
				})
			},
		},
		{
			name: "cookies field",
			write: func(t *testing.T, path string) {
				t.Helper()
				writeGzipJSON(t, path, map[string]any{
					"version":     archiveVersion,
					"captured_at": captured,
					"page": map[string]any{
						"url":          validPage.URL,
						"status_code":  validPage.StatusCode,
						"content_type": validPage.ContentType,
						"raw_html":     validPage.RawHTML,
						"cookies":      []map[string]string{{"name": "session"}},
					},
				})
			},
		},
		{
			name: "trailing json",
			write: func(t *testing.T, path string) {
				t.Helper()
				record, err := json.Marshal(archiveRecord{
					Version:    archiveVersion,
					CapturedAt: captured,
					Page:       validPage,
				})
				if err != nil {
					t.Fatalf("Marshal: %v", err)
				}
				writeGzipBytes(t, path, append(record, record...))
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := archiveFixturePath(t, captured, "11111111111111111111111111111111")
			test.write(t, path)
			if _, _, err := ReadArchive(path); err == nil {
				t.Fatal("ReadArchive accepted invalid input")
			}
		})
	}
}

func TestReadArchiveBoundsInputSize(t *testing.T) {
	captured := time.Date(2026, time.February, 3, 4, 5, 6, 7, time.UTC)

	t.Run("decompression bomb", func(t *testing.T) {
		path := archiveFixturePath(t, captured, "22222222222222222222222222222222")
		file, err := os.Create(path)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		zw := gzip.NewWriter(file)
		chunk := bytes.Repeat([]byte(" "), 1<<20)
		for written := 0; written <= maxArchivePayloadBytes; written += len(chunk) {
			if _, err := zw.Write(chunk); err != nil {
				t.Fatalf("gzip Write: %v", err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("gzip Close: %v", err)
		}
		if err := file.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		if _, _, err := ReadArchive(path); err == nil {
			t.Fatal("ReadArchive accepted a decompression bomb")
		}
	})

	t.Run("oversized compressed file", func(t *testing.T) {
		path := archiveFixturePath(t, captured, "33333333333333333333333333333333")
		file, err := os.Create(path)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := file.Truncate(maxArchiveFileBytes + 1); err != nil {
			_ = file.Close()
			t.Fatalf("Truncate: %v", err)
		}
		if err := file.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		if _, _, err := ReadArchive(path); err == nil {
			t.Fatal("ReadArchive accepted an oversized compressed file")
		}
	})
}

func TestArchiveConcurrentSaveIsUnique(t *testing.T) {
	archive, err := NewArchive(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatalf("NewArchive: %v", err)
	}
	page := &model.Page{
		URL:         "https://example.test/concurrent",
		StatusCode:  200,
		ContentType: "text/html",
		RawHTML:     "<p>same page</p>",
	}
	captured := time.Date(2026, time.March, 4, 5, 6, 7, 8, time.UTC)

	const workers = 24
	var wait sync.WaitGroup
	paths := make(chan string, workers)
	errs := make(chan error, workers)
	for range workers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			path, err := archive.Save(page, captured)
			if err != nil {
				errs <- err
				return
			}
			paths <- path
		}()
	}
	wait.Wait()
	close(paths)
	close(errs)

	for err := range errs {
		t.Errorf("Save: %v", err)
	}
	unique := make(map[string]struct{}, workers)
	for path := range paths {
		unique[path] = struct{}{}
		got, gotCaptured, err := ReadArchive(path)
		if err != nil {
			t.Errorf("ReadArchive(%q): %v", path, err)
			continue
		}
		if got.URL != page.URL || got.RawHTML != page.RawHTML || !gotCaptured.Equal(captured) {
			t.Errorf("ReadArchive(%q) returned wrong contents", path)
		}
	}
	if len(unique) != workers {
		t.Fatalf("unique archive paths = %d, want %d", len(unique), workers)
	}
	entries, err := os.ReadDir(archive.dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".fgdf-archive-tmp-") {
			t.Fatalf("temporary file left behind: %s", entry.Name())
		}
	}
}

func TestArchivePruneOnlyConfirmedExpiredArchives(t *testing.T) {
	archive, err := NewArchive(t.TempDir(), 24*time.Hour)
	if err != nil {
		t.Fatalf("NewArchive: %v", err)
	}
	now := time.Date(2026, time.April, 5, 12, 0, 0, 0, time.UTC)
	expired := now.Add(-archive.retention - time.Second)
	boundary := now.Add(-archive.retention)
	fresh := now.Add(-archive.retention + time.Second)

	expiredPath := saveArchiveFixture(t, archive, expired, "<p>expired</p>")
	boundaryPath := saveArchiveFixture(t, archive, boundary, "<p>boundary</p>")
	freshPath := saveArchiveFixture(t, archive, fresh, "<p>fresh</p>")

	corruptPath := filepath.Join(archive.dir, archiveFixtureName(t, expired, "44444444444444444444444444444444"))
	writeFile(t, corruptPath, []byte("not a valid archive"))

	mismatchPath := filepath.Join(archive.dir, archiveFixtureName(t, expired, "55555555555555555555555555555555"))
	writeGzipJSON(t, mismatchPath, archiveRecord{
		Version:    archiveVersion,
		CapturedAt: fresh,
		Page:       archivedPage{URL: "https://example.test/mismatch", RawHTML: "<p>fresh</p>"},
	})

	unrelatedPath := filepath.Join(archive.dir, "notes.txt")
	writeFile(t, unrelatedPath, []byte("keep"))

	linkPath := filepath.Join(archive.dir, archiveFixtureName(t, expired, "66666666666666666666666666666666"))
	linkCreated := os.Symlink(freshPath, linkPath) == nil
	if !linkCreated {
		t.Log("symlink creation is unavailable; symlink retention was not exercised")
	}

	if err := archive.Prune(now); err != nil {
		t.Fatalf("Prune: %v", err)
	}

	assertMissing(t, expiredPath)
	assertMissing(t, boundaryPath)
	for _, keep := range []string{freshPath, corruptPath, mismatchPath, unrelatedPath} {
		if _, err := os.Lstat(keep); err != nil {
			t.Errorf("Prune removed or damaged %q: %v", filepath.Base(keep), err)
		}
	}
	if linkCreated {
		if info, err := os.Lstat(linkPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("Prune changed symlink %q: info=%v err=%v", filepath.Base(linkPath), info, err)
		}
	}
	if _, _, err := ReadArchive(freshPath); err != nil {
		t.Errorf("fresh archive is unreadable after Prune: %v", err)
	}
	if err := archive.Prune(now); err != nil {
		t.Fatalf("second Prune: %v", err)
	}
}

func TestArchiveZeroRetentionKeepsOldPages(t *testing.T) {
	archive, err := NewArchive(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("NewArchive: %v", err)
	}
	now := time.Date(2026, time.May, 6, 7, 8, 9, 0, time.UTC)
	path := saveArchiveFixture(t, archive, now.Add(-365*24*time.Hour), "<p>permanent</p>")

	if err := archive.Prune(now); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("zero retention removed %q: %v", path, err)
	}
}

func saveArchiveFixture(t *testing.T, archive *Archive, captured time.Time, html string) string {
	t.Helper()
	path, err := archive.Save(&model.Page{
		URL:         "https://example.test/fixture",
		StatusCode:  200,
		ContentType: "text/html",
		RawHTML:     html,
	}, captured)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	return path
}

func archiveFixturePath(t *testing.T, captured time.Time, id string) string {
	t.Helper()
	return filepath.Join(t.TempDir(), archiveFixtureName(t, captured, id))
}

func archiveFixtureName(t *testing.T, captured time.Time, id string) string {
	t.Helper()
	key, err := archiveTimeKey(captured)
	if err != nil {
		t.Fatalf("archiveTimeKey: %v", err)
	}
	return "fgdf-archive-v1-" + key + "-" + id + ".json.gz"
}

func writeGzipJSON(t *testing.T, path string, value any) {
	t.Helper()
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	writeGzipBytes(t, path, payload)
}

func writeGzipBytes(t *testing.T, path string, payload []byte) {
	t.Helper()
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err := zw.Write(payload); err != nil {
		t.Fatalf("gzip Write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip Close: %v", err)
	}
	writeFile(t, path, compressed.Bytes())
}

func readGzipPayload(t *testing.T, path string) []byte {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer file.Close()
	zr, err := gzip.NewReader(file)
	if err != nil {
		t.Fatalf("gzip NewReader: %v", err)
	}
	defer zr.Close()
	payload, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gzip ReadAll: %v", err)
	}
	return payload
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %q to be removed, got %v", filepath.Base(path), err)
	}
}
