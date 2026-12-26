// Package main 是 Fetcher 的正式命令行入口。
//
// 支持按 URL、按站点、按省份、按品种组合抓取：
//
//	fetcher --url <URL>                              # 直接抓指定 URL
//	fetcher --site cnhnb --province 广西              # 抓惠农网辣椒（广西）
//	fetcher --site cnhnb --all-provinces             # 抓惠农网辣椒（全国各省）
//	fetcher --site cnhnb --all-provinces --category 朝天椒  # 抓全国各省的朝天椒
//	fetcher --site all --all-provinces               # 抓所有站点所有省份
//	fetcher --search 椒                              # 中文模糊搜索品种
//	fetcher --interactive                            # 交互菜单
//
// 抓取结果默认打印到终端；加 --save 会同时写入 SQLite（fetcher.db）。
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/fetcher"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/middleware"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/orchestrator"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/pipeline"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"

	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/cnhnb"      // 触发惠农网 Extractor 自注册
	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/roujiaosuo" // 触发肉交所 Extractor 自注册
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "replay" {
		os.Exit(runReplay(context.Background(), os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "export" {
		os.Exit(runExport(context.Background(), os.Args[2:], os.Stdout, os.Stderr))
	}

	var (
		archiveDir   = flag.String("archive-dir", "", "归档采集到的页面，默认关闭")
		urlFlag      = flag.String("url", "", "直接抓取指定 URL")
		siteFlag     = flag.String("site", "all", "站点筛选：cnhnb | roujiaosuo | all")
		provinceFlag = flag.String("province", "", "省份（简称或官方全称，如 广西 / 广西壮族自治区）")
		allProv      = flag.Bool("all-provinces", false, "遍历该站点支持的所有省份")
		categoryFlag = flag.String("category", "", "品种或分类名（可用 --search 查询规范名）")
		searchFlag   = flag.String("search", "", "按中文名模糊搜索品种并列出")
		saveFlag     = flag.Bool("save", false, "抓取结果写入 SQLite")
		interactive  = flag.Bool("interactive", false, "进入交互菜单")
		maxPages     = flag.Int("max-pages", 0, "肉交所列表最多遍历页数")
		maxDetails   = flag.Int("max-details", 0, "肉交所列表最多遍历商品详情数")
	)
	flag.Usage = usage
	flag.Parse()

	if *maxPages < 0 || *maxPages > 100 || *maxDetails < 0 || *maxDetails > 100 {
		fmt.Fprintln(os.Stderr, "--max-pages 和 --max-details 必须在 0 到 100 之间")
		os.Exit(2)
	}

	traversal := model.Traversal{
		MaxPages:   *maxPages,
		MaxDetails: *maxDetails,
	}
	ctx := orchestrator.WithTraversal(context.Background(), traversal)
	if *archiveDir != "" {
		archive, err := store.NewArchive(*archiveDir, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		ctx = orchestrator.WithArchive(ctx, archive)
	}

	switch {
	case *searchFlag != "":
		searchAndPrint(*searchFlag)
	case *urlFlag != "":
		if err := traversal.Validate(*urlFlag, task.DefaultFields(*urlFlag)); err != nil {
			fmt.Fprintln(os.Stderr, "无效的遍历参数:", err)
			os.Exit(2)
		}
		fetchAndShow(ctx, *urlFlag, *saveFlag, traversal)
	case *allProv || *provinceFlag != "" || *categoryFlag != "":
		urls := task.Expand(model.CrawlRequest{
			Site:     *siteFlag,
			Category: *categoryFlag,
			Province: *provinceFlag,
			AllProv:  *allProv,
		})
		if len(urls) == 0 {
			fmt.Fprintln(os.Stderr, "没有匹配的抓取目标，请检查 --site/--province/--category 参数")
			os.Exit(1)
		}
		for _, u := range urls {
			if err := traversal.Validate(u, task.DefaultFields(u)); err != nil {
				fmt.Fprintln(os.Stderr, "无效的遍历参数:", err)
				os.Exit(2)
			}
		}
		crawl(ctx, urls, *saveFlag)
	case *interactive:
		interactiveMenu(ctx, traversal)
	default:
		flag.Usage()
	}
}

// usage 打印命令行帮助。
func usage() {
	prog := filepath.Base(os.Args[0])
	fmt.Fprintf(os.Stderr, `Fetcher — 农产品价格抓取服务

用法:
  %s [flags]
  %s replay --file <archive> [--fields names]   离线回放单页归档
  %s export [flags]                             从 SQLite 导出最新结果或历史结果

示例:
  %s --site cnhnb --province 广西                抓惠农网辣椒（广西）
  %s --site cnhnb --all-provinces               抓惠农网辣椒（全国各省）
  %s --site all --all-provinces                 抓所有站点所有省份
  %s --site cnhnb --category 朝天椒 --all-provinces  抓全国各省的朝天椒
  %s --search 椒                                中文模糊搜索品种
  %s --url https://www.cnhnb.com/hangqing/lajiao/  直接抓指定 URL
  %s --save --site cnhnb --all-provinces        抓取并写入 SQLite
  %s export --format csv --output prices.csv    导出最新结果为 CSV

Flags:
`, prog, prog, prog, prog, prog, prog, prog, prog, prog, prog, prog)
	flag.PrintDefaults()
	fmt.Fprintf(os.Stderr, "\n运行 %s export --help 查看导出命令的完整参数。\n", prog)
}

// searchAndPrint 打印中文模糊搜索品种的结果。
func searchAndPrint(query string) {
	var total int
	for _, ext := range extractor.All() {
		cb, ok := ext.(extractor.CategoryURLBuilder)
		if !ok {
			continue
		}
		hits := cb.SearchCategories(query)
		if len(hits) == 0 {
			continue
		}
		total += len(hits)
		if n, ok := ext.(extractor.SiteNamer); ok {
			fmt.Printf("【%s】匹配 %d 个品种:\n", n.Name(), len(hits))
		}
		for _, h := range hits {
			fmt.Printf("  - %s\n", h)
		}
	}
	if total == 0 {
		fmt.Printf("未找到匹配「%s」的品种\n", query)
	}
}

// crawl 并发抓取多个 URL，跨站点并行、同站点错峰。
// 站点限流复用 middleware.RateLimiter，同站点两个请求之间至少间隔 2 秒。
func crawl(ctx context.Context, urls []string, save bool) {
	fmt.Printf("═══ 并发抓取 %d 个 URL ═══\n", len(urls))

	// 入库时复用单个 store，避免每个 URL 各建一次连接 + 迁移（并发 DDL 有锁竞争风险）
	var st *store.SQLiteStore
	if save {
		var err error
		st, err = store.NewSQLite("fetcher.db")
		if err != nil {
			fmt.Fprintf(os.Stderr, "❌ 打开数据库失败: %v\n", err)
			return
		}
		defer st.Close()
	}

	var wg sync.WaitGroup
	results := make(chan string, len(urls))
	limiter := middleware.NewRateLimiter(2*time.Second, task.SiteKey)
	ctx = orchestrator.WithPageLimiter(ctx, limiter.Wait)

	for i, u := range urls {
		wg.Add(1)
		go func(i int, u string) {
			defer wg.Done()

			if err := limiter.Wait(ctx, u); err != nil {
				results <- fmt.Sprintf("[%d] ❌ %s\n    %v", i+1, u, err)
				return
			}

			start := time.Now()
			result, err := execute(ctx, u)
			if err != nil {
				results <- fmt.Sprintf("[%d] ❌ %s\n    %v", i+1, u, err)
				return
			}

			// 提取失败（如反爬拦截）会以 result.Errors 形式返回，单列出来，
			// 避免把空结果当成功；这类结果不入库，防止污染数据库
			if len(result.Errors) > 0 {
				results <- fmt.Sprintf("[%d] ⚠️ %s\n    %d 个字段, %d 个错误（不入库）",
					i+1, u, len(result.Fields), len(result.Errors))
				return
			}

			if st != nil {
				if err := st.SaveResult(context.Background(), result); err != nil {
					results <- fmt.Sprintf("[%d] ❌ 入库失败 %s\n    %v", i+1, u, err)
					return
				}
			}

			results <- fmt.Sprintf("[%d] ✔ %s\n    %s\n    %d 个字段, 耗时 %v",
				i+1, u, summary(result), len(result.Fields), time.Since(start).Round(time.Millisecond))
		}(i, u)
	}

	wg.Wait()
	close(results)

	fmt.Println()
	for r := range results {
		fmt.Println(r)
		fmt.Println()
	}
	fmt.Println("═══ 抓取完成 ═══")
}

// fetchAndShow 抓取单个 URL 并展示结果。
func fetchAndShow(ctx context.Context, targetURL string, save bool, traversal model.Traversal) {
	if err := traversal.Validate(targetURL, task.DefaultFields(targetURL)); err != nil {
		fmt.Printf("❌ 无效的遍历参数: %v\n", err)
		return
	}
	fmt.Printf("\n═══ 抓取: %s ═══\n", targetURL)

	result, err := execute(ctx, targetURL)
	if err != nil {
		fmt.Printf("❌ 抓取失败: %v\n", err)
		return
	}
	fmt.Printf("✔ 完成，抓取 %v + 提取 %v\n\n",
		result.Metadata.FetchDuration.Round(time.Millisecond),
		result.Metadata.ExtractDuration.Round(time.Millisecond))

	for name, fr := range result.Fields {
		fmt.Printf("【%s】(%s)\n", name, fr.Type)
		printValue(fr.Value, "  ")
		fmt.Println()
	}
	if len(result.Errors) > 0 {
		fmt.Println("⚠️ 字段错误:")
		for _, e := range result.Errors {
			fmt.Printf("  - [%s] %s\n", e.Code, e.Message)
		}
		if save {
			fmt.Println("⚠️ 提取存在字段错误，结果未保存到 fetcher.db")
		}
		return
	}

	if save {
		if err := saveToStore(result); err != nil {
			fmt.Printf("❌ 入库失败: %v\n", err)
			return
		}
		fmt.Println("✔ 已保存到 fetcher.db")
	}
}

// execute 组装爬虫核心并对单个 URL 执行一次完整抓取。
func execute(ctx context.Context, targetURL string) (*model.ScrapeResult, error) {
	httpF := fetcher.NewHTTPFetcher(nil)
	pipe := pipeline.DefaultPipeline()
	var browser fetcher.Fetcher
	if ext := extractor.Match(targetURL); ext != nil && ext.FetcherType() == extractor.FetcherBrowser {
		b, err := fetcher.NewBrowserFetcher(fetcher.BrowserOptions{Headless: true})
		if err != nil {
			return nil, err
		}
		defer b.Close()
		browser = b
	}
	orch := orchestrator.New(httpF, browser, pipe)
	return orch.Execute(ctx, targetURL, task.DefaultFields(targetURL))
}

// saveToStore 把结果保存到 SQLite。
func saveToStore(result *model.ScrapeResult) error {
	st, err := store.NewSQLite("fetcher.db")
	if err != nil {
		return err
	}
	defer st.Close()
	return st.SaveResult(context.Background(), result)
}

// summary 生成结果的简要摘要。
func summary(result *model.ScrapeResult) string {
	var parts []string
	for name, fr := range result.Fields {
		parts = append(parts, fmt.Sprintf("%s=%s", name, briefValue(fr.Value)))
	}
	return strings.Join(parts, "  ")
}

// briefValue 生成值的简短表示。
func briefValue(v any) string {
	switch val := v.(type) {
	case []map[string]any:
		return fmt.Sprintf("[%d条]", len(val))
	case []any:
		return fmt.Sprintf("[%d条]", len(val))
	case string:
		if len(val) > 20 {
			return val[:20] + "..."
		}
		return val
	default:
		return fmt.Sprintf("%v", v)
	}
}

// printValue 递归打印值（支持 map / slice / 基本类型）。
func printValue(v any, indent string) {
	switch val := v.(type) {
	case map[string]any:
		for k, item := range val {
			fmt.Printf("%s%s: %v\n", indent, k, item)
		}
	case []map[string]any:
		for i, item := range val {
			fmt.Printf("%s[%d] ", indent, i+1)
			for k, itemV := range item {
				fmt.Printf("%s=%v  ", k, itemV)
			}
			fmt.Println()
		}
	case []any:
		for i, item := range val {
			fmt.Printf("%s[%d] %v\n", indent, i+1, item)
		}
	default:
		fmt.Printf("%s%v\n", indent, v)
	}
}

// interactiveMenu 提供简单的交互式站点选择菜单。
func interactiveMenu(ctx context.Context, traversal model.Traversal) {
	reader := bufio.NewReader(os.Stdin)
	for {
		fmt.Println("\n═══ Fetcher 交互菜单 ═══")
		fmt.Println("1. 惠农网  辣椒（全国）")
		fmt.Println("2. 惠农网  辣椒（广西）")
		fmt.Println("3. 肉交所  商品挂牌（天津）")
		fmt.Println("4. 搜索品种")
		fmt.Println("5. 自定义 URL")
		fmt.Println("0. 退出")
		fmt.Print("\n请选择: ")

		line, _ := reader.ReadString('\n')
		switch strings.TrimSpace(line) {
		case "1":
			fetchAndShow(ctx, "https://www.cnhnb.com/hangqing/cdlist-2000586-0-0-0-0-1/", false, traversal)
		case "2":
			fetchAndShow(ctx, "https://www.cnhnb.com/hangqing/cdlist-2000586-0-20-0-0-1/", false, traversal)
		case "3":
			fetchAndShow(ctx, "https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=3&minprice=0&maxprice=0", false, traversal)
		case "4":
			fmt.Print("输入品种关键词: ")
			q, _ := reader.ReadString('\n')
			searchAndPrint(strings.TrimSpace(q))
		case "5":
			fmt.Print("请输入完整 URL: ")
			u, _ := reader.ReadString('\n')
			fetchAndShow(ctx, strings.TrimSpace(u), false, traversal)
		case "0":
			fmt.Println("再见")
			return
		default:
			fmt.Println("无效选择")
		}
	}
}
