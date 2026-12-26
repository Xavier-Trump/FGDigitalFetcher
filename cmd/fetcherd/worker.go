package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/service"
)

const workerTokenEnv = "FG_WORKER_TOKEN"

type workerOptions struct {
	coordinator string
	name        string
	withBrowser bool
}

func runWorker(args []string, output io.Writer) error {
	opts, err := parseWorkerOptions(args, output)
	if err != nil {
		return err
	}

	token, err := requireWorkerToken(os.LookupEnv)
	if err != nil {
		return err
	}

	var browser fetcher.Fetcher
	if opts.withBrowser {
		localBrowser, err := fetcher.NewBrowserFetcher(fetcher.BrowserOptions{Headless: true})
		if err != nil {
			return fmt.Errorf("启动本机无头浏览器: %w", err)
		}
		defer localBrowser.Close()
		browser = localBrowser
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err = service.RunWorker(ctx, service.WorkerConfig{
		Coordinator: opts.coordinator,
		Name:        opts.name,
		Token:       token,
		Browser:     browser,
	})
	if err != nil && !(ctx.Err() != nil && errors.Is(err, context.Canceled)) {
		return fmt.Errorf("worker 运行失败: %w", err)
	}
	return nil
}

func parseWorkerOptions(args []string, output io.Writer) (workerOptions, error) {
	if output == nil {
		output = io.Discard
	}

	var opts workerOptions
	fs := flag.NewFlagSet("fetcherd worker", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.StringVar(&opts.coordinator, "coordinator", "", "调度中心 URL（必填）")
	fs.StringVar(&opts.name, "name", "", "worker 名称（必填）")
	fs.BoolVar(&opts.withBrowser, "browser", false, "启动本机无头浏览器处理 browser 任务")
	fs.Usage = func() {
		fmt.Fprintln(output, "用法: fetcherd worker --coordinator URL --name NAME [--browser]")
		fmt.Fprintln(output, "鉴权令牌仅从环境变量 FG_WORKER_TOKEN 读取。")
		fmt.Fprintln(output, "\n选项:")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return workerOptions{}, err
	}
	if fs.NArg() != 0 {
		return workerOptions{}, fmt.Errorf("不接受位置参数: %s", strings.Join(fs.Args(), " "))
	}

	opts.coordinator = strings.TrimSpace(opts.coordinator)
	opts.name = strings.TrimSpace(opts.name)
	if opts.coordinator == "" {
		return workerOptions{}, errors.New("缺少必填参数 --coordinator")
	}
	if opts.name == "" {
		return workerOptions{}, errors.New("缺少必填参数 --name")
	}
	return opts, nil
}

func requireWorkerToken(lookup func(string) (string, bool)) (string, error) {
	token, ok := lookup(workerTokenEnv)
	if !ok || strings.TrimSpace(token) == "" || strings.ContainsAny(token, " \r\n\t") {
		return "", fmt.Errorf("缺少有效的环境变量 %s，拒绝启动", workerTokenEnv)
	}
	return token, nil
}
