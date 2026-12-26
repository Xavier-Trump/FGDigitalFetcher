package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/orchestrator"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/pipeline"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

type replayOptions struct {
	filePath string
	fields   []string
}

// runReplay replays an archived page without fetching it or writing to a database.
func runReplay(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, exitCode, err := parseReplayArgs(args, stderr)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(stderr, "fetcher replay: %v\n", err)
		}
		return exitCode
	}
	if exitCode != 0 {
		return exitCode
	}

	result, err := replayArchive(ctx, opts)
	if err != nil {
		fmt.Fprintf(stderr, "fetcher replay: %v\n", err)
		return 1
	}

	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(result); err != nil {
		fmt.Fprintf(stderr, "fetcher replay: encode JSON output: %v\n", err)
		return 1
	}
	return 0
}

func parseReplayArgs(args []string, stderr io.Writer) (replayOptions, int, error) {
	opts := replayOptions{}
	var fieldsRaw string

	fs := flag.NewFlagSet("fetcher replay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&opts.filePath, "file", "", "离线归档文件")
	fs.StringVar(&fieldsRaw, "fields", "", "要提取的字段，以逗号分隔（默认按站点选择）")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "用法: fetcher replay --file 文件 [--fields name1,name2]")
		fmt.Fprintln(stderr, "从离线归档重放页面，只向 stdout 输出 JSON。")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return replayOptions{}, 0, err
		}
		return replayOptions{}, 2, nil
	}
	if fs.NArg() > 0 {
		return replayOptions{}, 2, fmt.Errorf("unexpected positional argument %q", fs.Arg(0))
	}

	if opts.filePath == "" {
		return replayOptions{}, 2, errors.New("--file must not be empty")
	}
	fieldsSet := false
	fs.Visit(func(visited *flag.Flag) {
		if visited.Name == "fields" {
			fieldsSet = true
		}
	})
	if fieldsSet {
		fields, err := parseReplayFields(fieldsRaw)
		if err != nil {
			return replayOptions{}, 2, err
		}
		opts.fields = fields
	}
	return opts, 0, nil
}

func parseReplayFields(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	fields := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" {
			return nil, errors.New("--fields contains an empty field name")
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		fields = append(fields, name)
	}
	return fields, nil
}

func replayArchive(ctx context.Context, opts replayOptions) (*model.ScrapeResult, error) {
	page, capturedAt, err := store.ReadArchive(opts.filePath)
	if err != nil {
		return nil, fmt.Errorf("read archive %q: %w", opts.filePath, err)
	}
	if page == nil {
		return nil, fmt.Errorf("read archive %q: archive contains no page", opts.filePath)
	}

	fields := opts.fields
	if len(fields) == 0 {
		fields = task.DefaultFields(page.URL)
	}

	orch := orchestrator.New(nil, nil, pipeline.DefaultPipeline())
	result, err := orch.Replay(ctx, page, fields, capturedAt)
	if err != nil {
		return nil, fmt.Errorf("replay archive: %w", err)
	}
	if result == nil {
		return nil, errors.New("replay archive returned no result")
	}
	if len(result.Errors) > 0 {
		return nil, fmt.Errorf("replay failed: %s", formatReplayFieldErrors(result.Errors))
	}

	missing := missingReplayFields(fields, result.Fields)
	if len(missing) > 0 {
		return nil, fmt.Errorf("replay missing fields: %s", strings.Join(missing, ", "))
	}
	return result, nil
}

func missingReplayFields(requested []string, got map[string]model.FieldResult) []string {
	var missing []string
	for _, name := range requested {
		if _, ok := got[name]; !ok {
			missing = append(missing, name)
		}
	}
	return missing
}

func formatReplayFieldErrors(fieldErrors []model.FieldError) string {
	messages := make([]string, 0, len(fieldErrors))
	for _, fieldError := range fieldErrors {
		message := fieldError.Message
		if fieldError.Code != "" {
			message = fmt.Sprintf("[%s] %s", fieldError.Code, message)
		}
		if fieldError.Field != "" {
			message = fmt.Sprintf("%s: %s", fieldError.Field, message)
		}
		messages = append(messages, message)
	}
	return strings.Join(messages, "; ")
}
