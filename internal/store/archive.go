package store

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

const (
	archiveVersion               = 1
	maxArchivedHTMLBytes         = 10 << 20
	maxArchivePayloadBytes       = 24 << 20
	maxArchiveFileBytes          = maxArchivePayloadBytes + (1 << 20)
	minArchiveUnixNano     int64 = -1 << 63
	maxArchiveUnixNano     int64 = 1<<63 - 1
)

var (
	archiveNamePattern = regexp.MustCompile(`^fgdf-archive-v1-([0-9]{20})-[0-9a-f]{32}\.json\.gz$`)
	minArchiveTime     = time.Unix(0, minArchiveUnixNano).UTC()
	maxArchiveTime     = time.Unix(0, maxArchiveUnixNano).UTC()
)

// Archive 将会话页面保存为独立的 gzip JSON 文件。
type Archive struct {
	dir       string
	retention time.Duration
}

type archiveRecord struct {
	Version    int          `json:"version"`
	CapturedAt time.Time    `json:"captured_at"`
	Page       archivedPage `json:"page"`
}

type archivedPage struct {
	URL         string `json:"url"`
	StatusCode  int    `json:"status_code"`
	ContentType string `json:"content_type"`
	RawHTML     string `json:"raw_html"`
}

// NewArchive 创建存档目录。空目录表示禁用，零保留期表示永久保存。
func NewArchive(dir string, retention time.Duration) (*Archive, error) {
	if retention < 0 {
		return nil, fmt.Errorf("archive retention must not be negative")
	}
	if dir == "" {
		return nil, nil
	}

	absolute, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve archive directory: %w", err)
	}
	if err := os.MkdirAll(absolute, 0o750); err != nil {
		return nil, fmt.Errorf("create archive directory: %w", err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return nil, fmt.Errorf("stat archive directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("archive path %q is not a directory", absolute)
	}
	return &Archive{dir: absolute, retention: retention}, nil
}

// Save 原子写入单个页面并返回完整存档路径。
func (a *Archive) Save(page *model.Page, capturedAt time.Time) (string, error) {
	if a == nil {
		return "", fmt.Errorf("save archive: archive is disabled")
	}
	if page == nil {
		return "", fmt.Errorf("save archive: nil page")
	}
	if len(page.RawHTML) > maxArchivedHTMLBytes {
		return "", fmt.Errorf("save archive: raw HTML exceeds %d bytes", maxArchivedHTMLBytes)
	}

	capturedAt = capturedAt.UTC()
	timeKey, err := archiveTimeKey(capturedAt)
	if err != nil {
		return "", fmt.Errorf("save archive: %w", err)
	}
	id, err := newArchiveID()
	if err != nil {
		return "", fmt.Errorf("save archive: %w", err)
	}

	record := archiveRecord{
		Version:    archiveVersion,
		CapturedAt: capturedAt,
		Page: archivedPage{
			URL:         page.URL,
			StatusCode:  page.StatusCode,
			ContentType: page.ContentType,
			RawHTML:     page.RawHTML,
		},
	}
	payload, err := encodeArchiveRecord(record)
	if err != nil {
		return "", fmt.Errorf("save archive: %w", err)
	}

	name := fmt.Sprintf("fgdf-archive-v1-%s-%s.json.gz", timeKey, id)
	path := filepath.Join(a.dir, name)
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("save archive: generated path already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("save archive: %w", err)
	}

	tmp, err := os.CreateTemp(a.dir, ".fgdf-archive-tmp-*")
	if err != nil {
		return "", fmt.Errorf("save archive: create temporary file: %w", err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	gz := gzip.NewWriter(tmp)
	if _, err := gz.Write(payload); err != nil {
		_ = gz.Close()
		return "", fmt.Errorf("save archive: compress: %w", err)
	}
	if err := gz.Close(); err != nil {
		return "", fmt.Errorf("save archive: close compressor: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("save archive: sync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("save archive: close: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return "", fmt.Errorf("save archive: rename: %w", err)
	}
	committed = true
	return path, nil
}

// Prune 删除已确认属于本程序且超过保留期的存档。
func (a *Archive) Prune(now time.Time) error {
	if a == nil || a.retention == 0 {
		return nil
	}

	cutoff := now.Add(-a.retention)
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return fmt.Errorf("prune archive: read directory: %w", err)
	}
	for _, entry := range entries {
		nameTime, ok := parseArchiveNameTime(entry.Name())
		if !ok || entry.Type()&os.ModeSymlink != 0 || nameTime.After(cutoff) {
			continue
		}

		path := filepath.Join(a.dir, entry.Name())
		before, err := os.Lstat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("prune archive: stat %q: %w", entry.Name(), err)
		}
		if !before.Mode().IsRegular() {
			continue
		}

		_, capturedAt, err := ReadArchive(path)
		if err != nil || !capturedAt.Equal(nameTime) || capturedAt.After(cutoff) {
			continue
		}

		after, err := os.Lstat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("prune archive: restat %q: %w", entry.Name(), err)
		}
		if !after.Mode().IsRegular() || !os.SameFile(before, after) {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("prune archive: remove %q: %w", entry.Name(), err)
		}
	}
	return nil
}

// ReadArchive 读取并校验单个页面存档。
func ReadArchive(path string) (*model.Page, time.Time, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read archive: stat: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, time.Time{}, fmt.Errorf("read archive: %q is not a regular file", path)
	}
	if info.Size() > maxArchiveFileBytes {
		return nil, time.Time{}, fmt.Errorf("read archive: compressed file exceeds %d bytes", maxArchiveFileBytes)
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read archive: open: %w", err)
	}
	defer file.Close()

	opened, err := file.Stat()
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read archive: stat opened file: %w", err)
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, time.Time{}, fmt.Errorf("read archive: file changed while opening")
	}

	compressed, err := io.ReadAll(io.LimitReader(file, maxArchiveFileBytes+1))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read archive: read compressed data: %w", err)
	}
	if len(compressed) > maxArchiveFileBytes {
		return nil, time.Time{}, fmt.Errorf("read archive: compressed file exceeds %d bytes", maxArchiveFileBytes)
	}

	page, capturedAt, err := decodeArchive(compressed)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read archive: %w", err)
	}
	return page, capturedAt, nil
}

func encodeArchiveRecord(record archiveRecord) ([]byte, error) {
	var payload bytes.Buffer
	encoder := json.NewEncoder(&payload)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(record); err != nil {
		return nil, fmt.Errorf("encode JSON: %w", err)
	}
	if payload.Len() > maxArchivePayloadBytes {
		return nil, fmt.Errorf("decoded payload exceeds %d bytes", maxArchivePayloadBytes)
	}
	return payload.Bytes(), nil
}

func decodeArchive(compressed []byte) (*model.Page, time.Time, error) {
	zr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("open gzip stream: %w", err)
	}
	defer zr.Close()

	payload, err := io.ReadAll(io.LimitReader(zr, maxArchivePayloadBytes+1))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("decompress: %w", err)
	}
	if len(payload) > maxArchivePayloadBytes {
		return nil, time.Time{}, fmt.Errorf("decompressed payload exceeds %d bytes", maxArchivePayloadBytes)
	}

	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var record archiveRecord
	if err := decoder.Decode(&record); err != nil {
		return nil, time.Time{}, fmt.Errorf("decode JSON: %w", err)
	}
	if record.Version != archiveVersion {
		return nil, time.Time{}, fmt.Errorf("unsupported archive version %d", record.Version)
	}
	if record.CapturedAt.IsZero() {
		return nil, time.Time{}, fmt.Errorf("missing capture time")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, time.Time{}, fmt.Errorf("unexpected trailing JSON")
		}
		return nil, time.Time{}, fmt.Errorf("decode trailing JSON: %w", err)
	}
	if len(record.Page.RawHTML) > maxArchivedHTMLBytes {
		return nil, time.Time{}, fmt.Errorf("raw HTML exceeds %d bytes", maxArchivedHTMLBytes)
	}

	return &model.Page{
		URL:         record.Page.URL,
		StatusCode:  record.Page.StatusCode,
		ContentType: record.Page.ContentType,
		RawHTML:     record.Page.RawHTML,
	}, record.CapturedAt.UTC(), nil
}

func archiveTimeKey(capturedAt time.Time) (string, error) {
	capturedAt = capturedAt.UTC()
	if capturedAt.Before(minArchiveTime) || capturedAt.After(maxArchiveTime) {
		return "", fmt.Errorf("capture time %s is outside the supported range", capturedAt.Format(time.RFC3339Nano))
	}
	return fmt.Sprintf("%020d", uint64(capturedAt.UnixNano())), nil
}

func parseArchiveNameTime(name string) (time.Time, bool) {
	matches := archiveNamePattern.FindStringSubmatch(name)
	if len(matches) != 2 {
		return time.Time{}, false
	}
	value, err := strconv.ParseUint(matches[1], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, int64(value)).UTC(), true
}

func newArchiveID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate archive id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}
