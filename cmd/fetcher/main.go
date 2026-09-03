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
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/orchestrator"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/pipeline"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/store"

	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/cnhnb"      // 触发惠农网 Extractor 自注册
	_ "github.com/Xavier-Trump/FGDigitalFetcher/internal/crawler/extractor/sites/roujiaosuo" // 触发肉交所 Extractor 自注册
)

func main() {
	var (
		urlFlag      = flag.String("url", "", "直接抓取指定 URL")
		siteFlag     = flag.String("site", "all", "站点筛选：cnhnb | roujiaosuo | all")
		provinceFlag = flag.String("province", "", "省份（简称或官方全称，如 广西 / 广西壮族自治区）")
		allProv      = flag.Bool("all-provinces", false, "遍历该站点支持的所有省份")
		categoryFlag = flag.String("category", "", "品种中文名（仅惠农网，如 辣椒 / 朝天椒）")
		searchFlag   = flag.String("search", "", "按中文名模糊搜索品种并列出")
		saveFlag     = flag.Bool("save", false, "抓取结果写入 SQLite")
		interactive  = flag.Bool("interactive", false, "进入交互菜单")
	)
	flag.Usage = usage
	flag.Parse()

	ctx := context.Background()

	switch {
	case *searchFlag != "":
		searchAndPrint(*searchFlag)
	case *urlFlag != "":
		fetchAndShow(ctx, *urlFlag, *saveFlag)
	case *allProv || *provinceFlag != "" || *categoryFlag != "":
		urls := buildURLs(*siteFlag, *categoryFlag, *provinceFlag, *allProv)
		if len(urls) == 0 {
			fmt.Fprintln(os.Stderr, "没有匹配的抓取目标，请检查 --site/--province/--category 参数")
			os.Exit(1)
		}
		crawl(ctx, urls, *saveFlag)
	case *interactive:
		interactiveMenu(ctx)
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

示例:
  %s --site cnhnb --province 广西                抓惠农网辣椒（广西）
  %s --site cnhnb --all-provinces               抓惠农网辣椒（全国各省）
  %s --site all --all-provinces                 抓所有站点所有省份
  %s --site cnhnb --category 朝天椒 --all-provinces  抓全国各省的朝天椒
  %s --search 椒                                中文模糊搜索品种
  %s --url https://www.cnhnb.com/hangqing/lajiao/  直接抓指定 URL
  %s --save --site cnhnb --all-provinces        抓取并写入 SQLite

Flags:
`, prog, prog, prog, prog, prog, prog, prog, prog)
	flag.PrintDefaults()
}

// buildURLs 根据站点/品种/省份参数构造待抓取的 URL 列表。
//
// 站点遍历通过 extractor.All() + 可选接口完成，新增站点无需改这里：
//   - 实现了 ProvinceURLBuilder 的站点 → 按省份遍历（默认品种）
//   - 实现了 CategoryURLBuilder 的站点 → 按中文品种构造（仅惠农网）
func buildURLs(site, category, province string, allProvinces bool) []string {
	var urls []string
	for _, ext := range extractor.All() {
		if !siteMatches(site, ext) {
			continue
		}

		// 品种维度：优先用 CategoryURLBuilder 构造
		if category != "" {
			cb, ok := ext.(extractor.CategoryURLBuilder)
			if !ok {
				continue
			}
			if allProvinces {
				pb, ok := ext.(extractor.ProvinceURLBuilder)
				if !ok {
					continue
				}
				for _, p := range pb.Provinces() {
					if u, err := cb.BuildURL(category, p); err == nil {
						urls = append(urls, u)
					}
				}
			} else if u, err := cb.BuildURL(category, province); err == nil {
				urls = append(urls, u)
			}
			continue
		}

		// 省份维度：默认品种
		pb, ok := ext.(extractor.ProvinceURLBuilder)
		if !ok {
			continue
		}
		if allProvinces {
			for _, p := range pb.Provinces() {
				if u, ok := pb.ProvinceURL(p); ok {
					urls = append(urls, u)
				}
			}
		} else if province != "" {
			if u, ok := pb.ProvinceURL(province); ok {
				urls = append(urls, u)
			}
		}
	}
	return urls
}

// siteMatches 判断 extractor 是否属于 --site 筛选范围。
func siteMatches(site string, ext extractor.Extractor) bool {
	if site == "" || site == "all" {
		return true
	}
	if n, ok := ext.(extractor.SiteNamer); ok {
		return n.Name() == site
	}
	return false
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
//
// 同站点两个请求之间至少间隔 2 秒：用 map 记录每个站点的「最早可发起时间」，
// 锁内只计算并登记计划时间、锁外 sleep，避免持锁期间阻塞其它站点，
// 保证「--site all --all-provinces」时不同站点真正并行。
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

	var siteMu sync.Mutex
	nextFetch := map[string]time.Time{}

	for i, u := range urls {
		wg.Add(1)
		go func(i int, u string) {
			defer wg.Done()

			// 同站点错峰：锁内只登记「计划发起时间」，锁外 sleep
			site := siteName(u)
			siteMu.Lock()
			var wait time.Duration
			if t, ok := nextFetch[site]; ok {
				wait = time.Until(t)
			}
			nextFetch[site] = time.Now().Add(wait).Add(2 * time.Second)
			siteMu.Unlock()
			if wait > 0 {
				time.Sleep(wait)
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
func fetchAndShow(ctx context.Context, targetURL string, save bool) {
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
	orch := orchestrator.New(httpF, nil, pipe)
	return orch.Execute(ctx, targetURL, guessFields(targetURL))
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

// guessFields 根据 URL 猜测常用字段，供演示抓取使用。
func guessFields(url string) []string {
	if strings.Contains(url, "cnhnb.com") {
		return []string{"category", "avg_price", "price_list", "date"}
	}
	if strings.Contains(url, "roujiaosuo.com") {
		return []string{"item_list", "total", "pages", "warehouse", "page"}
	}
	return []string{"price_list", "avg_price", "item_list"}
}

// siteName 从 URL 提取站点名，用于站点级错峰。
func siteName(u string) string {
	switch {
	case strings.Contains(u, "cnhnb"):
		return "cnhnb"
	case strings.Contains(u, "roujiaosuo"):
		return "roujiaosuo"
	default:
		return "other"
	}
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
func interactiveMenu(ctx context.Context) {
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
			fetchAndShow(ctx, "https://www.cnhnb.com/hangqing/cdlist-2000586-0-0-0-0-1/", false)
		case "2":
			fetchAndShow(ctx, "https://www.cnhnb.com/hangqing/cdlist-2000586-0-20-0-0-1/", false)
		case "3":
			fetchAndShow(ctx, "https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=3&minprice=0&maxprice=0", false)
		case "4":
			fmt.Print("输入品种关键词: ")
			q, _ := reader.ReadString('\n')
			searchAndPrint(strings.TrimSpace(q))
		case "5":
			fmt.Print("请输入完整 URL: ")
			u, _ := reader.ReadString('\n')
			fetchAndShow(ctx, strings.TrimSpace(u), false)
		case "0":
			fmt.Println("再见")
			return
		default:
			fmt.Println("无效选择")
		}
	}
}
