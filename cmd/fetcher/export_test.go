package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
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
	exportCNHNBURL = "https://www.cnhnb.com/hangqing/cdlist-2000586-0-20-0-0-1/"
	exportRJSURL   = "https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=3&minprice=0&maxprice=0"
)

const legacyExportSchema = `
CREATE TABLE scrape_results (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    url         TEXT NOT NULL UNIQUE,
    domain      TEXT NOT NULL,
    fields_json TEXT NOT NULL,
    meta_json   TEXT,
    errors_json TEXT,
    is_deleted  INTEGER NOT NULL DEFAULT 0,
    created_at  DATETIME NOT NULL,
    updated_at  DATETIME NOT NULL
);

CREATE INDEX idx_results_domain  ON scrape_results(domain);
CREATE INDEX idx_results_deleted ON scrape_results(is_deleted);
CREATE INDEX idx_results_created ON scrape_results(created_at);

CREATE TABLE tasks (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    url         TEXT NOT NULL,
    fields_json TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'pending',
    priority    INTEGER NOT NULL DEFAULT 0,
    result_id   INTEGER,
    error_msg   TEXT,
    created_at  DATETIME NOT NULL,
    updated_at  DATETIME NOT NULL
);

CREATE INDEX idx_tasks_status  ON tasks(status);
CREATE INDEX idx_tasks_created ON tasks(created_at);
`

func saveExportFixture(t *testing.T, dbPath string, result *model.ScrapeResult) {
	t.Helper()
	st, err := store.NewSQLite(dbPath)
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	if err := st.SaveResult(context.Background(), result); err != nil {
		st.Close()
		t.Fatalf("SaveResult: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
}

func createLegacyExportDatabase(t *testing.T, dbPath string, updatedAt time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatalf("create legacy database directory: %v", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	if _, err := db.Exec(legacyExportSchema); err != nil {
		db.Close()
		t.Fatalf("create legacy schema: %v", err)
	}
	_, err = db.Exec(`
		INSERT INTO scrape_results
			(url, domain, fields_json, meta_json, errors_json, is_deleted, created_at, updated_at)
		VALUES (?, ?, ?, NULL, NULL, 0, ?, ?)
	`,
		"https://www.cnhnb.com/legacy",
		"www.cnhnb.com",
		`{"category":{"Name":"category","Value":"旧版辣椒","Type":"string"}}`,
		updatedAt.Add(-time.Hour),
		updatedAt,
	)
	if err != nil {
		db.Close()
		t.Fatalf("insert legacy result: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}
}

func legacyExportSchemaSnapshot(t *testing.T, dbPath string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open database for schema snapshot: %v", err)
	}
	defer db.Close()

	rows, err := db.Query(`
		SELECT type, name, tbl_name, COALESCE(sql, '')
		FROM sqlite_master
		WHERE name NOT LIKE 'sqlite_%'
		ORDER BY type, name
	`)
	if err != nil {
		t.Fatalf("query database schema: %v", err)
	}
	defer rows.Close()

	var snapshot []string
	for rows.Next() {
		var objectType, name, tableName, definition string
		if err := rows.Scan(&objectType, &name, &tableName, &definition); err != nil {
			t.Fatalf("scan database schema: %v", err)
		}
		snapshot = append(snapshot, strings.Join([]string{objectType, name, tableName, definition}, "\x1f"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate database schema: %v", err)
	}
	return snapshot
}

func cnhnbExportResult(category, unit string, price float64, capturedAt time.Time) *model.ScrapeResult {
	return &model.ScrapeResult{
		URL: exportCNHNBURL,
		Fields: map[string]model.FieldResult{
			"date": {
				Name:  "date",
				Value: "2026-01-02",
				Type:  "date",
			},
			"category": {
				Name:  "category",
				Value: category,
				Type:  "string",
			},
			"price_list": {
				Name: "price_list",
				Value: []map[string]any{
					{
						"cate_name":      category,
						"avg_price":      price,
						"unit":           unit,
						"increase":       1.5,
						"min_price":      price - 0.25,
						"max_price":      price + 0.5,
						"address_detail": "广西南宁市横州市",
					},
				},
				Type: "array",
			},
		},
		Metadata: model.ResultMeta{
			FetcherType:   "http",
			FetchDuration: 250 * time.Millisecond,
			RetryCount:    1,
		},
		Timestamp: capturedAt,
	}
}

func rjsExportResult() *model.ScrapeResult {
	return &model.ScrapeResult{
		URL: exportRJSURL,
		Fields: map[string]model.FieldResult{
			"item_list": {
				Name: "item_list",
				Value: []map[string]any{
					{
						"name":      "猪肉",
						"price":     16500.0,
						"unit":      "元/吨",
						"quantity":  "10 吨",
						"warehouse": "天津",
						"origin":    "广西",
						"url":       "/mall/show/1.html",
						"image":     "/img/1.jpg",
					},
				},
				Type: "array",
			},
			"warehouse": {
				Name:  "warehouse",
				Value: "天津",
				Type:  "string",
			},
		},
		Metadata:  model.ResultMeta{FetcherType: "http"},
		Timestamp: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

func TestCSVExportFlattensActualSitePayloads(t *testing.T) {
	first := cnhnbExportResult("辣椒", "元/斤", 2.5, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	second := cnhnbExportResult("朝天椒", "元/斤", 3.25, time.Date(2026, 1, 2, 4, 5, 6, 0, time.UTC))
	third := rjsExportResult()

	var output bytes.Buffer
	writer, err := newExportWriter("csv", &output)
	if err != nil {
		t.Fatalf("newExportWriter: %v", err)
	}
	for _, result := range []*model.ScrapeResult{first, second, third} {
		if err := writer.Write(result); err != nil {
			t.Fatalf("write CSV: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close CSV: %v", err)
	}

	rows, err := csv.NewReader(strings.NewReader(output.String())).ReadAll()
	if err != nil {
		t.Fatalf("read output CSV: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("CSV rows = %d, want header + 3 data rows\n%s", len(rows), output.String())
	}
	if got, want := rows[0], exportCSVHeader; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("CSV header = %v, want %v", got, want)
	}

	wantFirst := []string{
		"2026-01-02T03:04:05Z",
		exportCNHNBURL,
		"cnhnb",
		"2026-01-02",
		"辣椒",
		"广西南宁市横州市",
		"2.5",
		"元/斤",
		"",
		"",
	}
	if strings.Join(rows[1], "|") != strings.Join(wantFirst, "|") {
		t.Errorf("price_list row = %v, want %v", rows[1], wantFirst)
	}
	if rows[2][4] != "朝天椒" || rows[2][6] != "3.25" || rows[2][7] != "元/斤" {
		t.Errorf("second price_list row = %v", rows[2])
	}

	wantItem := []string{
		"2026-01-02T03:04:05Z",
		exportRJSURL,
		"roujiaosuo",
		"",
		"猪肉",
		"广西",
		"16500",
		"元/吨",
		"10 吨",
		"天津",
	}
	if strings.Join(rows[3], "|") != strings.Join(wantItem, "|") {
		t.Errorf("item_list row = %v, want %v", rows[3], wantItem)
	}
}

func TestExportLegacyDatabaseWithoutHistoryUsesUpdatedAtAndDoesNotMigrate(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "旧版 数据", "抓取 结果.db")
	updatedAt := time.Date(2025, 1, 2, 3, 4, 5, 123456789, time.UTC)
	createLegacyExportDatabase(t, dbPath, updatedAt)

	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read legacy database before export: %v", err)
	}
	beforeSchema := legacyExportSchemaSnapshot(t, dbPath)
	beforeSchemaText := strings.Join(beforeSchema, "\x1e")
	if strings.Contains(beforeSchemaText, "\x1fresult_history\x1f") {
		t.Fatal("legacy fixture unexpectedly contains result_history")
	}

	var stdout, stderr bytes.Buffer
	code := runExport(context.Background(), []string{
		"--db", dbPath,
		"--format", "json",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("legacy current export exit code = %d, stderr = %q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("legacy current export stderr = %q, want empty", stderr.String())
	}

	var current []model.ScrapeResult
	if err := json.Unmarshal(stdout.Bytes(), &current); err != nil {
		t.Fatalf("decode legacy current export: %v\n%s", err, stdout.String())
	}
	if len(current) != 1 {
		t.Fatalf("legacy current export rows = %d, want 1", len(current))
	}
	if got := current[0].Fields["category"].Value; got != "旧版辣椒" {
		t.Errorf("legacy current category = %v, want 旧版辣椒", got)
	}
	if !current[0].Timestamp.Equal(updatedAt) {
		t.Errorf("legacy timestamp = %v, want updated_at %v", current[0].Timestamp, updatedAt)
	}
	if current[0].Timestamp.Location() != time.UTC {
		t.Errorf("legacy timestamp location = %v, want UTC", current[0].Timestamp.Location())
	}

	stdout.Reset()
	stderr.Reset()
	code = runExport(context.Background(), []string{
		"--db", dbPath,
		"--format", "json",
		"--history",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("legacy history export exit code = %d, stderr = %q", code, stderr.String())
	}
	var history []model.ScrapeResult
	if err := json.Unmarshal(stdout.Bytes(), &history); err != nil {
		t.Fatalf("decode legacy history export: %v\n%s", err, stdout.String())
	}
	if len(history) != 0 {
		t.Fatalf("legacy history rows = %d, want 0", len(history))
	}

	afterSchema := legacyExportSchemaSnapshot(t, dbPath)
	if got, want := strings.Join(afterSchema, "\x1e"), beforeSchemaText; got != want {
		t.Errorf("legacy database schema changed after export:\nbefore:\n%q\nafter:\n%q", want, got)
	}
	afterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read legacy database after export: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Error("legacy database bytes changed after read-only exports")
	}
}

func TestExportJSONPreservesFieldsAndFilters(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "fetcher.db")
	t1 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	t3 := t2.Add(time.Hour)
	saveExportFixture(t, dbPath, cnhnbExportResult("辣椒", "元/斤", 2.5, t1))
	saveExportFixture(t, dbPath, cnhnbExportResult("线椒", "元/斤", 2.8, t2))
	saveExportFixture(t, dbPath, cnhnbExportResult("朝天椒", "元/斤", 3.1, t3))
	saveExportFixture(t, dbPath, rjsExportResult())

	var stdout, stderr bytes.Buffer
	code := runExport(context.Background(), []string{
		"--db", dbPath,
		"--site", "cnhnb",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("default export exit code = %d, stderr = %q", code, stderr.String())
	}

	var latest []model.ScrapeResult
	if err := json.Unmarshal(stdout.Bytes(), &latest); err != nil {
		t.Fatalf("decode JSON output: %v\n%s", err, stdout.String())
	}
	if len(latest) != 1 {
		t.Fatalf("default site-filtered results = %d, want 1", len(latest))
	}
	if latest[0].URL != exportCNHNBURL {
		t.Errorf("latest URL = %q, want %q", latest[0].URL, exportCNHNBURL)
	}
	if got := latest[0].Fields["category"].Value; got != "朝天椒" {
		t.Errorf("latest category = %v, want 朝天椒", got)
	}
	priceList, ok := latest[0].Fields["price_list"].Value.([]any)
	if !ok || len(priceList) != 1 {
		t.Fatalf("price_list = %#v, want one nested item", latest[0].Fields["price_list"].Value)
	}
	item, ok := priceList[0].(map[string]any)
	if !ok {
		t.Fatalf("price_list item type = %T", priceList[0])
	}
	for _, key := range []string{"cate_name", "avg_price", "unit", "increase", "min_price", "max_price", "address_detail"} {
		if _, exists := item[key]; !exists {
			t.Errorf("JSON result lost nested field %q: %#v", key, item)
		}
	}
	if latest[0].Metadata.FetcherType != "http" || latest[0].Metadata.RetryCount != 1 {
		t.Errorf("JSON result lost metadata: %+v", latest[0].Metadata)
	}
}

func TestExportHistoryRangeExactURLAndJSONL(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "fetcher.db")
	t1 := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	t3 := t2.Add(time.Hour)
	saveExportFixture(t, dbPath, cnhnbExportResult("第一版", "元/斤", 2.1, t1))
	saveExportFixture(t, dbPath, cnhnbExportResult("第二版", "元/斤", 2.2, t2))
	saveExportFixture(t, dbPath, cnhnbExportResult("第三版", "元/斤", 2.3, t3))
	saveExportFixture(t, dbPath, rjsExportResult())

	var stdout, stderr bytes.Buffer
	code := runExport(context.Background(), []string{
		"--db", dbPath,
		"--format", "jsonl",
		"--history",
		"--from", t1.Format(time.RFC3339),
		"--until", t3.Format(time.RFC3339),
		"--url", exportCNHNBURL,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("history export exit code = %d, stderr = %q", code, stderr.String())
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("JSONL lines = %d, want 2 (from inclusive, until exclusive)\n%s", len(lines), stdout.String())
	}
	for i, line := range lines {
		var result model.ScrapeResult
		if err := json.Unmarshal([]byte(line), &result); err != nil {
			t.Fatalf("decode JSONL line %d: %v", i, err)
		}
		wantCategory := []string{"第二版", "第一版"}[i]
		if got := result.Fields["category"].Value; got != wantCategory {
			t.Errorf("line %d category = %v, want %s", i, got, wantCategory)
		}
	}
}

func TestExportFileWritesAtomicallyAndReplacesExisting(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "fetcher.db")
	saveExportFixture(t, dbPath, cnhnbExportResult("辣椒", "元/斤", 2.5, time.Now().UTC()))
	outputPath := filepath.Join(dir, "results.csv")
	if err := os.WriteFile(outputPath, []byte("old content"), 0o644); err != nil {
		t.Fatalf("seed output: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := runExport(context.Background(), []string{
		"--db", dbPath,
		"--format", "csv",
		"--output", outputPath,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("file export exit code = %d, stderr = %q", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty when --output is set", stdout.String())
	}
	data, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if !strings.HasPrefix(string(data), "captured_at,source_url,site,") {
		t.Errorf("output file = %q, want CSV export", data)
	}
	if strings.Contains(string(data), "old content") {
		t.Errorf("output file still contains old data")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".results.csv.tmp-") {
			t.Errorf("temporary output was not cleaned up: %s", entry.Name())
		}
	}
}

func TestExportErrorsAndDoesNotCreateMissingDatabaseOrOverwriteInput(t *testing.T) {
	t.Run("missing database", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "missing.db")
		outputPath := filepath.Join(dir, "out.json")
		var stdout, stderr bytes.Buffer
		code := runExport(context.Background(), []string{
			"--db", dbPath,
			"--output", outputPath,
		}, &stdout, &stderr)
		if code == 0 {
			t.Fatal("missing database export exited 0")
		}
		if !strings.Contains(stderr.String(), "does not exist") {
			t.Errorf("stderr = %q, want does not exist", stderr.String())
		}
		if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
			t.Errorf("missing database was created: %v", err)
		}
		if _, err := os.Stat(outputPath); !os.IsNotExist(err) {
			t.Errorf("output file was created for failed export: %v", err)
		}
	})

	t.Run("output equals database", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "fetcher.db")
		saveExportFixture(t, dbPath, cnhnbExportResult("辣椒", "元/斤", 2.5, time.Now().UTC()))
		before, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatalf("read database before export: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := runExport(context.Background(), []string{
			"--db", dbPath,
			"--output", dbPath,
		}, &stdout, &stderr)
		if code == 0 {
			t.Fatal("database-overwrite export exited 0")
		}
		if !strings.Contains(stderr.String(), "must not overwrite") {
			t.Errorf("stderr = %q, want overwrite rejection", stderr.String())
		}
		after, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatalf("read database after export: %v", err)
		}
		if !bytes.Equal(before, after) {
			t.Error("input database bytes changed after rejected export")
		}
	})

	errorCases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "range requires history",
			args: []string{"--from", "2026-01-02T03:00:00Z"},
			want: "--history",
		},
		{
			name: "invalid timestamp",
			args: []string{"--history", "--until", "not-a-time"},
			want: "invalid --until",
		},
		{
			name: "reversed range",
			args: []string{
				"--history",
				"--from", "2026-01-02T04:00:00Z",
				"--until", "2026-01-02T03:00:00Z",
			},
			want: "earlier",
		},
		{
			name: "unsupported format",
			args: []string{"--format", "xml"},
			want: "unsupported format",
		},
		{
			name: "unsupported site",
			args: []string{"--site", "other"},
			want: "unsupported site",
		},
		{
			name: "positional argument",
			args: []string{"unexpected"},
			want: "unexpected positional argument",
		},
		{
			name: "numeric short flag is not an export flag",
			args: []string{"-1"},
			want: "flag provided but not defined",
		},
	}
	for _, test := range errorCases {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := runExport(context.Background(), test.args, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("exit code = 0, want nonzero for %v", test.args)
			}
			if !strings.Contains(stderr.String(), test.want) {
				t.Errorf("stderr = %q, want substring %q", stderr.String(), test.want)
			}
			if test.name == "numeric short flag is not an export flag" && strings.Contains(stderr.String(), "database") {
				t.Errorf("flag parse failure fell through to database access: %q", stderr.String())
			}
		})
	}
}

func TestExportRefusesToOverwriteDatabaseSidecars(t *testing.T) {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		t.Run(suffix, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "fetcher.db")
			createLegacyExportDatabase(t, dbPath, time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC))
			beforeDB, err := os.ReadFile(dbPath)
			if err != nil {
				t.Fatalf("read database before sidecar export: %v", err)
			}

			outputPath := dbPath + suffix
			sentinel := []byte("sidecar must remain unchanged")
			if err := os.WriteFile(outputPath, sentinel, 0o644); err != nil {
				t.Fatalf("seed sidecar %q: %v", outputPath, err)
			}

			var stdout, stderr bytes.Buffer
			code := runExport(context.Background(), []string{
				"--db", dbPath,
				"--output", outputPath,
			}, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("sidecar-overwrite export exited 0 for %q", outputPath)
			}
			if !strings.Contains(stderr.String(), "must not overwrite") {
				t.Errorf("stderr = %q, want overwrite rejection", stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty", stdout.String())
			}

			afterSidecar, err := os.ReadFile(outputPath)
			if err != nil {
				t.Fatalf("read sidecar after rejected export: %v", err)
			}
			if !bytes.Equal(sentinel, afterSidecar) {
				t.Errorf("sidecar %q changed after rejected export", outputPath)
			}
			afterDB, err := os.ReadFile(dbPath)
			if err != nil {
				t.Fatalf("read database after rejected sidecar export: %v", err)
			}
			if !bytes.Equal(beforeDB, afterDB) {
				t.Error("database changed after rejected sidecar export")
			}
		})
	}
}

func TestExportRejectsOutOfRangeCaptureTimesBeforeDatabaseAccess(t *testing.T) {
	for _, test := range []struct {
		name  string
		flag  string
		value string
	}{
		{name: "from below minimum", flag: "from", value: "1600-01-01T00:00:00Z"},
		{name: "until above maximum", flag: "until", value: "2500-01-01T00:00:00Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "must-not-be-opened.db")
			var stdout, stderr bytes.Buffer
			code := runExport(context.Background(), []string{
				"--db", dbPath,
				"--history",
				"--" + test.flag, test.value,
			}, &stdout, &stderr)
			if code != 2 {
				t.Fatalf("out-of-range export exit code = %d, want 2, stderr = %q", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "invalid --"+test.flag) ||
				!strings.Contains(stderr.String(), "outside nanosecond range") {
				t.Errorf("stderr = %q, want invalid out-of-range %s error", stderr.String(), test.flag)
			}
			if strings.Contains(stderr.String(), "does not exist") {
				t.Errorf("out-of-range date reached database access: %q", stderr.String())
			}
			if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
				t.Errorf("out-of-range export created or accessed database: %v", err)
			}
		})
	}
}

func TestExportHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runExport(context.Background(), []string{"--help"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("help exit code = %d, want 0", code)
	}
	for _, want := range []string{"--format", "--db", "--history", "--from", "--until", "--url"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("help text missing %q:\n%s", want, stderr.String())
		}
	}
	if stdout.Len() != 0 {
		t.Errorf("help wrote to stdout: %q", stdout.String())
	}
}
