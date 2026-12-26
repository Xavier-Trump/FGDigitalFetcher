package main

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
)

const (
	exportSiteAll   = "all"
	exportSiteCNHNB = "cnhnb"
	exportSiteRJS   = "roujiaosuo"
)

var errExportHelp = errors.New("export help requested")

var exportCSVHeader = []string{
	"captured_at",
	"source_url",
	"site",
	"market_date",
	"product",
	"location",
	"price",
	"unit",
	"quantity",
	"warehouse",
}

type exportOptions struct {
	format     string
	dbPath     string
	outputPath string
	site       string
	history    bool
	from       time.Time
	until      time.Time
	exactURL   string
}

// runExport executes `fetcher export` and returns a process exit code.
func runExport(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, exitCode, err := parseExportArgs(args, stderr)
	if exitCode != 0 {
		if err != nil {
			fmt.Fprintf(stderr, "fetcher export: %v\n", err)
		}
		return exitCode
	}
	if err != nil {
		return exitCode
	}

	if err := executeExport(ctx, opts, stdout); err != nil {
		fmt.Fprintf(stderr, "fetcher export: %v\n", err)
		return 1
	}
	return 0
}

func parseExportArgs(args []string, stderr io.Writer) (exportOptions, int, error) {
	opts := exportOptions{}
	var fromRaw, untilRaw string

	fs := flag.NewFlagSet("fetcher export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&opts.format, "format", "json", "输出格式：csv | json | jsonl")
	fs.StringVar(&opts.dbPath, "db", "fetcher.db", "SQLite 数据库文件")
	fs.StringVar(&opts.outputPath, "output", "", "输出文件（默认写入 stdout）")
	fs.StringVar(&opts.site, "site", exportSiteAll, "站点筛选：cnhnb | roujiaosuo | all")
	fs.BoolVar(&opts.history, "history", false, "导出成功抓取历史（默认仅导出各 URL 的最新结果）")
	fs.StringVar(&fromRaw, "from", "", "历史起始时间（含），RFC3339，例如 2026-01-02T15:04:05Z")
	fs.StringVar(&untilRaw, "until", "", "历史截止时间（不含），RFC3339")
	fs.StringVar(&opts.exactURL, "url", "", "按 URL 精确筛选")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "用法: fetcher export [--format csv|json|jsonl] [--db fetcher.db] [--output file] [--site cnhnb|roujiaosuo|all] [--history] [--from RFC3339] [--until RFC3339] [--url exact]")
		fmt.Fprintln(stderr, "从 SQLite 导出抓取结果。默认输出最新结果的 JSON 数组。")
		fmt.Fprintln(stderr, "使用 --from/--until 时必须同时指定 --history。")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exportOptions{}, 0, errExportHelp
		}
		return exportOptions{}, 2, nil
	}
	if fs.NArg() > 0 {
		return exportOptions{}, 2, fmt.Errorf("unexpected positional argument %q", fs.Arg(0))
	}

	opts.format = strings.ToLower(strings.TrimSpace(opts.format))
	opts.site = strings.ToLower(strings.TrimSpace(opts.site))
	switch opts.format {
	case "csv", "json", "jsonl":
	default:
		return exportOptions{}, 2, fmt.Errorf("unsupported format %q (want csv, json, or jsonl)", opts.format)
	}
	switch opts.site {
	case exportSiteAll, exportSiteCNHNB, exportSiteRJS:
	default:
		return exportOptions{}, 2, fmt.Errorf("unsupported site %q (want cnhnb, roujiaosuo, or all)", opts.site)
	}
	if opts.dbPath == "" {
		return exportOptions{}, 2, errors.New("--db must not be empty")
	}
	if (fromRaw != "" || untilRaw != "") && !opts.history {
		return exportOptions{}, 2, errors.New("--from and --until require --history")
	}

	var err error
	if fromRaw != "" {
		opts.from, err = model.ParseCaptureTime(fromRaw)
		if err != nil {
			return exportOptions{}, 2, fmt.Errorf("invalid --from %q: %w", fromRaw, err)
		}
	}
	if untilRaw != "" {
		opts.until, err = model.ParseCaptureTime(untilRaw)
		if err != nil {
			return exportOptions{}, 2, fmt.Errorf("invalid --until %q: %w", untilRaw, err)
		}
	}
	if !opts.from.IsZero() && !opts.until.IsZero() && !opts.from.Before(opts.until) {
		return exportOptions{}, 2, errors.New("--from must be earlier than --until")
	}

	return opts, 0, nil
}

func executeExport(ctx context.Context, opts exportOptions, stdout io.Writer) error {
	if err := ensureExportDatabase(opts.dbPath); err != nil {
		return err
	}
	if opts.outputPath != "" {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			if sameFilesystemPath(opts.dbPath+suffix, opts.outputPath) {
				return fmt.Errorf("--output must not overwrite the input database or its sidecars %q", opts.dbPath)
			}
		}
		return writeExportFile(ctx, opts)
	}

	buffered := bufio.NewWriter(stdout)
	if err := writeExport(ctx, opts, buffered); err != nil {
		return err
	}
	if err := buffered.Flush(); err != nil {
		return fmt.Errorf("flush output: %w", err)
	}
	return nil
}

func ensureExportDatabase(path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("database %q does not exist", path)
	}
	if err != nil {
		return fmt.Errorf("stat database %q: %w", path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("database path %q is a directory", path)
	}
	return nil
}

func sameFilesystemPath(first, second string) bool {
	firstInfo, firstErr := os.Stat(first)
	secondInfo, secondErr := os.Stat(second)
	if firstErr == nil && secondErr == nil && os.SameFile(firstInfo, secondInfo) {
		return true
	}

	firstAbs, firstErr := filepath.Abs(first)
	secondAbs, secondErr := filepath.Abs(second)
	if firstErr != nil || secondErr != nil {
		return false
	}
	firstAbs = filepath.Clean(firstAbs)
	secondAbs = filepath.Clean(secondAbs)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(firstAbs, secondAbs)
	}
	return firstAbs == secondAbs
}

func writeExportFile(ctx context.Context, opts exportOptions) error {
	info, err := os.Stat(opts.outputPath)
	if err == nil && info.IsDir() {
		return fmt.Errorf("output path %q is a directory", opts.outputPath)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat output %q: %w", opts.outputPath, err)
	}

	dir := filepath.Dir(opts.outputPath)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(opts.outputPath)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary output in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	closed := false
	committed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	buffered := bufio.NewWriter(tmp)
	if err := writeExport(ctx, opts, buffered); err != nil {
		return err
	}
	if err := buffered.Flush(); err != nil {
		return fmt.Errorf("flush temporary output: %w", err)
	}

	if err := tmp.Close(); err != nil {
		closed = true
		return fmt.Errorf("close temporary output: %w", err)
	}
	closed = true
	if err := os.Rename(tmpName, opts.outputPath); err != nil {
		return fmt.Errorf("replace output %q: %w", opts.outputPath, err)
	}
	committed = true
	return nil
}

func writeExport(ctx context.Context, opts exportOptions, dst io.Writer) error {
	out, err := newExportWriter(opts.format, dst)
	if err != nil {
		return err
	}

	err = store.StreamResults(ctx, opts.dbPath, opts.history, opts.exactURL, opts.from, opts.until, func(result *model.ScrapeResult) error {
		if opts.site != exportSiteAll && siteForURL(result.URL) != opts.site {
			return nil
		}
		return out.Write(result)
	})
	if err != nil {
		return fmt.Errorf("export rows: %w", err)
	}
	return out.Close()
}

type exportWriter interface {
	Write(*model.ScrapeResult) error
	Close() error
}

func newExportWriter(format string, dst io.Writer) (exportWriter, error) {
	switch format {
	case "csv":
		w := csv.NewWriter(dst)
		if err := w.Write(exportCSVHeader); err != nil {
			return nil, fmt.Errorf("write CSV header: %w", err)
		}
		return &csvExportWriter{w: w}, nil
	case "json":
		return &jsonArrayExportWriter{w: dst}, nil
	case "jsonl":
		enc := json.NewEncoder(dst)
		enc.SetEscapeHTML(false)
		return &jsonLinesExportWriter{enc}, nil
	default:
		return nil, fmt.Errorf("unsupported export format %q", format)
	}
}

type csvExportWriter struct {
	w *csv.Writer
}

func (w *csvExportWriter) Write(result *model.ScrapeResult) error {
	for _, row := range csvRowsForResult(result) {
		if err := w.w.Write(row.csvValues()); err != nil {
			return fmt.Errorf("write CSV row: %w", err)
		}
	}
	return nil
}

func (w *csvExportWriter) Close() error {
	w.w.Flush()
	if err := w.w.Error(); err != nil {
		return fmt.Errorf("flush CSV output: %w", err)
	}
	return nil
}

type jsonArrayExportWriter struct {
	w      io.Writer
	opened bool
	closed bool
}

func (w *jsonArrayExportWriter) Write(result *model.ScrapeResult) error {
	encoded, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("encode result as JSON: %w", err)
	}
	if !w.opened {
		if _, err := io.WriteString(w.w, "[\n"); err != nil {
			return fmt.Errorf("write JSON array start: %w", err)
		}
		w.opened = true
	} else if _, err := io.WriteString(w.w, ",\n"); err != nil {
		return fmt.Errorf("write JSON separator: %w", err)
	}
	if _, err := w.w.Write(encoded); err != nil {
		return fmt.Errorf("write JSON result: %w", err)
	}
	return nil
}

func (w *jsonArrayExportWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if !w.opened {
		_, err := io.WriteString(w.w, "[]\n")
		if err != nil {
			return fmt.Errorf("write empty JSON array: %w", err)
		}
		return nil
	}
	if _, err := io.WriteString(w.w, "\n]\n"); err != nil {
		return fmt.Errorf("write JSON array end: %w", err)
	}
	return nil
}

type jsonLinesExportWriter struct{ enc *json.Encoder }

func (w *jsonLinesExportWriter) Write(result *model.ScrapeResult) error { return w.enc.Encode(result) }
func (w *jsonLinesExportWriter) Close() error {
	return nil
}

type exportCSVRow struct {
	capturedAt string
	sourceURL  string
	site       string
	marketDate string
	product    string
	location   string
	price      string
	unit       string
	quantity   string
	warehouse  string
}

func (r exportCSVRow) csvValues() []string {
	return []string{
		r.capturedAt,
		r.sourceURL,
		r.site,
		r.marketDate,
		r.product,
		r.location,
		r.price,
		r.unit,
		r.quantity,
		r.warehouse,
	}
}

func csvRowsForResult(result *model.ScrapeResult) []exportCSVRow {
	if result == nil {
		return nil
	}

	capturedAt := ""
	if !result.Timestamp.IsZero() {
		capturedAt = result.Timestamp.UTC().Format(time.RFC3339Nano)
	}
	base := exportCSVRow{
		capturedAt: capturedAt,
		sourceURL:  result.URL,
		site:       siteForURL(result.URL),
	}

	fields := result.Fields
	marketDate := fieldString(fields, "date", "market_date")
	product := fieldString(fields, "category", "product", "name")
	location := fieldString(fields, "address_detail", "origin", "location")
	price := fieldString(fields, "avg_price", "price")
	unit := fieldString(fields, "unit")
	quantity := fieldString(fields, "quantity", "qty")
	warehouse := fieldString(fields, "warehouse")

	base.marketDate = marketDate
	base.product = product
	base.location = location
	base.price = price
	base.unit = unit
	base.quantity = quantity
	base.warehouse = warehouse

	priceItems := nestedMapsField(fields, "price_list")
	itemItems := nestedMapsField(fields, "item_list")

	rows := make([]exportCSVRow, 0, len(priceItems)+len(itemItems))
	for _, item := range priceItems {
		row := base
		row.marketDate = firstNestedString(item, marketDate, "date", "market_date")
		row.product = firstNestedString(item, product, "cate_name", "name", "product")
		row.location = firstNestedString(item, location, "address_detail", "location", "origin")
		row.price = firstNestedString(item, price, "avg_price", "price")
		row.unit = firstNestedString(item, unit, "unit")
		row.quantity = firstNestedString(item, quantity, "quantity", "qty")
		row.warehouse = firstNestedString(item, warehouse, "warehouse")
		rows = append(rows, row)
	}
	for _, item := range itemItems {
		row := base
		row.marketDate = firstNestedString(item, marketDate, "date", "market_date")
		row.product = firstNestedString(item, product, "name", "product", "cate_name")
		row.location = firstNestedString(item, location, "origin", "address_detail", "location")
		row.price = firstNestedString(item, price, "price", "avg_price")
		row.unit = firstNestedString(item, unit, "unit")
		row.quantity = firstNestedString(item, quantity, "quantity", "qty")
		row.warehouse = firstNestedString(item, warehouse, "warehouse")
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		rows = append(rows, base)
	}
	return rows
}

func nestedMapsField(fields map[string]model.FieldResult, name string) []map[string]any {
	field, ok := fields[name]
	if !ok {
		return nil
	}
	switch values := field.Value.(type) {
	case []map[string]any:
		return values
	case []any:
		out := make([]map[string]any, 0, len(values))
		for _, value := range values {
			if item, ok := value.(map[string]any); ok {
				out = append(out, item)
			}
		}
		return out
	default:
		return nil
	}
}

func fieldString(fields map[string]model.FieldResult, names ...string) string {
	for _, name := range names {
		field, ok := fields[name]
		if !ok {
			continue
		}
		if value := exportValueString(field.Value); value != "" {
			return value
		}
	}
	return ""
}

func firstNestedString(item map[string]any, fallback string, names ...string) string {
	for _, name := range names {
		value, ok := item[name]
		if ok {
			if text := exportValueString(value); text != "" {
				return text
			}
		}
	}
	return fallback
}

func exportValueString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32)
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}

func siteForURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	switch {
	case host == "cnhnb.com" || strings.HasSuffix(host, ".cnhnb.com"):
		return exportSiteCNHNB
	case host == "roujiaosuo.com" || strings.HasSuffix(host, ".roujiaosuo.com"):
		return exportSiteRJS
	default:
		return ""
	}
}
