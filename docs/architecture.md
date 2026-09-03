# 爬虫数据抓取模块 — 架构设计方案

## 0. 设计目标

- **主动拉取模式**：爬虫侧定时调用 API 层接口获取待执行任务，执行完毕后将结果回传
- **语义化字段**：API 层只传字段名（如 `"title"`、`"price"`），不传 CSS 选择器。选择器由爬虫侧站点 Extractor 维护，页面结构变了只需改 Extractor，API 层不受影响
- **模块化**：每个组件只有一个职责，通过接口解耦，新增站点无需动核心代码
- **双模式抓取**：HTTP 直取（服务端渲染页面）+ Headless 浏览器（SPA/JS 渲染页面）
- **中等规模支撑**：每日几万级页面，支持两级抓取（列表页 → 详情页），有分页、登录态、反爬对抗能力
- **核心路径清晰**：加一个新站点只需写一个 Extractor 文件

---

## 1. 整体架构：分层 Pipeline + Extractor 注册表模式

```mermaid
flowchart TB
    subgraph API["API 层"]
        api["任务接口<br/>提供待抓取任务 / 接收结果回传"]
    end

    subgraph Service["Service 层"]
        direction TB
        sc["Scheduler（调度器）<br/>定时轮询 API 拉取任务"]
        tm["TaskManager<br/>任务排队 & 生命周期管理"]
        rs["ResultStore<br/>结果落库 & 去重"]
        orch["Orchestrator（编排中心）<br/>URL校验 → 路由 → 限流 → 认证 → 抓取 → 抽取 → 管线 → 结果"]
        reporter["ResultReporter<br/>结果回传 API 层"]
        sc -->|拉取任务| API
        sc --> tm
        tm --> orch
        orch --> rs
        orch --> reporter
        reporter -->|回传结果| API
    end

    subgraph Crawler["Crawler 层"]
        direction TB
        subgraph Fetch["Fetch 抓取层"]
            http["HTTPFetcher<br/>(net/http)"]
            browser["BrowserFetcher<br/>(chromedp)"]
            cached["CachedFetcher<br/>(本地/Redis)"]
        end

        subgraph Extract["Extract 抽取层 ★核心"]
            registry["ExtractorRegistry<br/>init() 自动注册"]
            iface["Extractor Interface<br/>Match() / Extract() / FetcherType() / RateLimit()"]
            registry --> iface
        end

        subgraph Pipeline["Pipeline 管线层"]
            steps["Cleaner → ContentValidator → FieldValidator<br/>→ Transformer → Normalizer"]
        end

        subgraph Middleware["Middleware 横切"]
            rl["RateLimiter<br/>全局限流"]
            proxy["ProxyPool<br/>代理轮换"]
            retry["RetryPolicy<br/>指数退避"]
            log["Logger<br/>结构化日志"]
        end

        Fetch --> Extract
        Extract --> Pipeline
    end

    subgraph Store["Store 持久化层"]
        sqlite[("SQLite<br/>抓取结果 + 任务记录")]
    end

    Service --> Crawler
    Crawler --> Store
```

**数据流一句话总结：**

> Scheduler 定时轮询 API 层拉取任务 → TaskManager 管理任务生命周期 → Orchestrator 校验 URL 并路由到匹配的 Extractor → Fetcher 拿页面 → Extractor 按字段名提取 → Pipeline 清洗校验 → 结果落库（SQLite）+ 回传 API 层

---

## 2. 目录结构

```
fetcher/                                # 项目根
├── cmd/
│   └── fetcher/
│       └── main.go                     # 启动入口
│
├── internal/
│   ├── service/                        # Service 层（调度 & 编排）
│   │   ├── service.go                  # 核心入口：Start / Stop / Status
│   │   ├── scheduler.go                # 定时轮询 API 拉取任务
│   │   └── reporter.go                 # 结果回传 API 层
│   │
│   ├── apiclient/                      # API 层通信
│   │   ├── client.go                   # HTTP 客户端：拉取任务 / 回传结果
│   │   └── types.go                    # 与 API 层约定的数据结构
│   │
│   ├── store/                          # 数据持久化层
│   │   ├── interface.go                # Store 接口（CRUD + 去重）
│   │   ├── sqlite.go                   # SQLite 实现
│   │   └── migration.go                # 建表 & 迁移
│   │
│   ├── crawler/
│   │   ├── orchestrator/
│   │   │   └── orchestrator.go         # 编排中心：URL校验→路由→限流→认证→抓取→抽取→管线
│   │   │
│   │   ├── fetcher/
│   │   │   ├── interface.go            # Fetcher 接口
│   │   │   ├── http.go                 # HTTP 直连抓取
│   │   │   ├── browser.go              # Headless 浏览器抓取（chromedp）
│   │   │   └── cached.go               # 缓存装饰器：先查缓存，miss 再抓
│   │   │
│   │   ├── extractor/
│   │   │   ├── interface.go            # Extractor 接口
│   │   │   ├── registry.go             # 注册表（init() 自注册）
│   │   │   ├── base.go                 # BaseExtractor：公共工具方法
│   │   │   └── sites/
│   │   │       ├── example_com.go      # example.com
│   │   │       └── ...                 # 每新增一个站点加一个文件
│   │   │
│   │   ├── pipeline/
│   │   │   ├── pipeline.go             # Pipeline 执行器
│   │   │   ├── cleaner.go              # 数据清洗（去空白、HTML 标签剥离）
│   │   │   ├── content_validator.go    # 内容合法性校验（是否抓到了有效内容）
│   │   │   ├── field_validator.go      # 字段校验（必填、类型、正则）
│   │   │   ├── transformer.go          # 类型转换（string→int, 日期格式化）
│   │   │   └── normalizer.go           # 归一化（货币符号、单位统一）
│   │   │
│   │   └── middleware/
│   │       ├── ratelimit.go            # 全局限流 + 站点级限流
│   │       ├── proxy.go                # 代理池管理
│   │       ├── retry.go                # 重试策略（指数退避）
│   │       └── logger.go               # 结构化日志
│   │
│   └── model/
│       ├── page.go                     # Page{URL, RawHTML, RenderedHTML, JSON, Meta}
│       ├── field.go                    # Field{Name, Value, Type}
│       └── task.go                     # ScrapeTask 模型
│
├── config/
│   └── config.go                       # 配置结构 & 加载
│
├── config.yaml                         # 默认配置文件
└── go.mod
```

---

## 3. 核心接口设计

### 3.1 Service 层入口（对上游暴露的接口）

```go
// internal/service/service.go

package service

import "context"

// Service 是爬虫模块的核心调度入口。
// 它不对外暴露提交任务的接口——任务由 Scheduler 主动从 API 层拉取。
type Service interface {
    // Start 启动调度器，开始定时轮询 API 获取任务并执行
    Start(ctx context.Context) error

    // Stop 优雅关闭：等待进行中的任务完成，不再拉取新任务
    Stop() error

    // Status 返回当前运行状态（运行中任务数、队列长度等）
    Status() *ServiceStatus
}
```

### 3.2 请求 / 响应模型

和 API 层的数据结构由两个团队共同约定。以下为爬虫内部使用的模型，同时也是和 API 层交互的契约基础。

```go
// internal/model/task.go

// ---- 从 API 拉取任务 ----

// RemoteTask 是从 API 层拉取到的抓取任务
type RemoteTask struct {
    TaskID       string            `json:"task_id"`       // API 层的任务 ID
    URL          string            `json:"url"`           // 目标页面 URL
    Fields       []string          `json:"fields"`        // 语义化字段名，如 ["title", "price"]
    ForceBrowser bool              `json:"force_browser"` // 是否强制浏览器渲染
    Priority     int               `json:"priority"`      // 优先级（越大越优先）
    Metadata     map[string]string `json:"metadata"`      // 透传字段
}

// ---- 回传 API 的结果 ----

// RemoteResult 是回传给 API 层的抓取结果
type RemoteResult struct {
    TaskID    string         `json:"task_id"`
    URL       string         `json:"url"`
    Status    string         `json:"status"`  // "success" | "partial" | "failed"
    Fields    map[string]any `json:"fields"`  // 提取到的字段
    Errors    []FieldError   `json:"errors"`  // 字段级错误
    Meta      ResultMeta     `json:"meta"`    // 抓取元信息
    Timestamp time.Time      `json:"timestamp"`
}

// ---- 内部模型 ----

// ScrapeResult 是单次抓取的内部结果（也用于入库）
type ScrapeResult struct {
    URL       string                 // 目标 URL
    Fields    map[string]FieldResult // name → result
    Metadata  ResultMeta             // 抓取元信息（调试用）
    Errors    []FieldError           // 字段级错误（不影响其他字段）
    Timestamp time.Time
}

type FieldResult struct {
    Name  string // 字段名
    Value any    // 实际值
    Type  string // "string" | "number" | "date" | "html"
    Raw   string // 原始提取文本（调试用，上线后可关闭）
}

type FieldError struct {
    Field   string // 哪个字段出错
    Code    string // "missing" | "type_mismatch" | "parse_error" | "content_invalid"
    Message string // 人类可读的错误描述
}

type ResultMeta struct {
    FetcherType     string        // "http" | "browser"
    FetchDuration   time.Duration // 抓取耗时
    ExtractDuration time.Duration // 提取耗时
    RetryCount      int           // 重试次数
    Cached          bool          // 是否命中缓存
}

// ServiceStatus 是调度器的运行状态快照
type ServiceStatus struct {
    Running       bool      // 调度器是否在运行
    ActiveTasks   int       // 正在执行的任务数
    QueueLen      int       // 排队中的任务数
    LastPollAt    time.Time // 上次轮询 API 时间
    LastPollError string    // 上次轮询错误（如有）
}

**设计要点：**

- API 层只传语义字段名（`["title", "price"]`），具体用哪个 CSS 选择器提取，完全由站点 Extractor 内部维护。页面改版时只需要改 Extractor 一个文件，API 层不受影响
- `RemoteTask` 是爬虫轮询 API 拉到的任务格式，`RemoteResult` 是执行完毕后回传给 API 的结果格式——这两个结构需要和 API 团队共同约定
- `ScrapeResult` 是内部流转的结果模型，出库时转换为 `RemoteResult` 回传，两者独立，API 契约变化不影响内部模型
- 后续可以扩展：API 传 `["辣椒"]`，Extractor 内部做模糊语义匹配（"辣椒" ↔ "辣椒粉" ↔ "干辣椒"），这属于 Extractor 的内部实现，不影响接口契约

### 3.3 Fetcher 接口

```go
// internal/crawler/fetcher/interface.go

type Fetcher interface {
    // Fetch 抓取页面，返回统一 Page 结构
    Fetch(ctx context.Context, url string, opts FetchOptions) (*model.Page, error)
    // Name 返回抓取器标识
    Name() string
}

type FetchOptions struct {
    Timeout time.Duration
    Headers map[string]string
    Cookies []http.Cookie
    Proxy   string
}
```

```go
// internal/model/page.go

type Page struct {
    URL          string
    StatusCode   int
    RawHTML      string     // HTTP 直取到的原始 HTML
    RenderedHTML string     // 浏览器渲染后的 HTML（BrowserFetcher 填充）
    JSON         string     // 如果页面直接返回 JSON
    Headers      http.Header
    Cookies      []http.Cookie
}
```

### 3.4 Extractor 接口（核心扩展点）

```go
// internal/crawler/extractor/interface.go

type Extractor interface {
    // Match 判断此提取器是否负责该 URL
    // 典型实现：url.Host == "www.example.com" 或正则匹配
    Match(rawURL string) bool

    // FetcherType 返回该站点推荐的抓取方式
    FetcherType() FetcherType

    // Extract 执行字段提取
    // fields 是 API 传入的语义字段名列表，Extractor 内部知道对应的选择器
    Extract(page *model.Page, fields []string) (map[string]any, error)

    // RateLimit 返回该站点的请求间隔
    RateLimit() time.Duration

    // AuthProvider 如需要登录，返回认证方式；不需要则返回 nil
    AuthProvider() AuthProvider
}

type FetcherType int

const (
    FetcherHTTP    FetcherType = iota // 普通 HTTP
    FetcherBrowser                    // Headless 浏览器
)

// AuthProvider 提供登录认证。
// 实现方自己负责判断 cookie 是否过期、是否需要重新登录。
type AuthProvider interface {
    // GetCookies 获取当前有效的登录凭证
    GetCookies(ctx context.Context) ([]http.Cookie, error)
    // Invalidate 标记当前凭证失效，强制下次 GetCookies 时重新登录
    Invalidate()
}
```

### 3.5 API 通信层

```go
// internal/apiclient/client.go

package apiclient

import "context"

// Client 是与 API 层通信的 HTTP 客户端。
// 爬虫通过它拉取待执行任务、回传执行结果。
type Client interface {
    // FetchTasks 从 API 层拉取待执行的抓取任务
    // limit 是单次拉取的任务数量上限
    FetchTasks(ctx context.Context, limit int) ([]RemoteTask, error)

    // ReportResult 将单个任务的执行结果回传给 API 层
    ReportResult(ctx context.Context, result RemoteResult) error

    // ReportResults 批量回传结果
    ReportResults(ctx context.Context, results []RemoteResult) error
}
```

与 API 层的交互协议（REST 或 gRPC）由双方约定，`Client` 接口隔离具体实现。初期先硬编码 API 地址 + HTTP JSON，后续可换成 gRPC 或消息队列，不影响 Scheduler 和 Service 层逻辑。

### 3.6 Scheduler（调度器）

```go
// internal/service/scheduler.go

package service

// Scheduler 负责定时轮询 API 层获取任务并投入执行队列。
// 它是整个爬虫系统的"心跳"。
type Scheduler struct {
    apiClient   apiclient.Client
    orchestrator *orchestrator.Orchestrator
    store       store.Store
    config      SchedulerConfig
}

type SchedulerConfig struct {
    PollInterval   time.Duration // 轮询间隔，例如 5 秒
    FetchLimit     int           // 每轮最多拉取任务数，例如 10
    MaxConcurrency int           // 最大并发执行数
    ResultTTL      time.Duration // URL 去重有效期
}

func (s *Scheduler) Run(ctx context.Context) error {
    ticker := time.NewTicker(s.config.PollInterval)
    defer ticker.Stop()

    // 控制并发的信号量
    sem := make(chan struct{}, s.config.MaxConcurrency)

    for {
        select {
        case <-ctx.Done():
            return ctx.Err()
        case <-ticker.C:
            // 拉取任务
            tasks, err := s.apiClient.FetchTasks(ctx, s.config.FetchLimit)
            if err != nil {
                log.Printf("fetch tasks failed: %v", err)
                continue // 不因为单次拉取失败而退出
            }

            for _, task := range tasks {
                // 去重检查：URL 在 TTL 内已经成功抓取过就跳过
                if dup, _ := s.store.IsDuplicate(ctx, task.URL, s.config.ResultTTL); dup {
                    s.reportSkipped(ctx, task.TaskID, task.URL)
                    continue
                }

                sem <- struct{}{} // 获取信号量
                go func(t RemoteTask) {
                    defer func() { <-sem }() // 释放信号量
                    s.executeTask(ctx, t)
                }(task)
            }
        }
    }
}

func (s *Scheduler) executeTask(ctx context.Context, task RemoteTask) {
    result, err := s.orchestrator.Execute(ctx, task)

    // 无论成功失败，都回传结果
    remoteResult := toRemoteResult(task.TaskID, result, err)
    if reportErr := s.apiClient.ReportResult(ctx, remoteResult); reportErr != nil {
        log.Printf("report result failed: task=%s, err=%v", task.TaskID, reportErr)
    }

    // 入库（异步、不影响回传）
    if result != nil {
        s.store.SaveResult(ctx, result)
    }
}
```

**Scheduler 的关键行为：**

- **轮询拉取**：每隔 `PollInterval`（如 5s）调用一次 API 的 `FetchTasks`，拿到一批任务放入队列
- **并发控制**：用 channel 作为信号量，最多同时执行 `MaxConcurrency` 个任务
- **去重**：执行前检查 SQLite，如果该 URL 在 `ResultTTL` 内已成功抓取，跳过并直接回传"已存在"状态
- **拉取失败不退出**：单次 API 超时或报错只记录日志，下个间隔继续拉，不中断调度器
- **结果一定会回传**：无论抓取成功、部分成功还是完全失败，都会调用 `ReportResult` 告知 API 层

---

## 4. URL 校验 & 内容过滤

整套系统为团队内部使用，没有外部暴露面，因此不设独立的域名/IP 黑白名单安全模块。防护改为两层轻量校验，分别作用于请求前后：

### 4.1 请求前：URL 基本校验（Orchestrator 内置）

作为 Orchestrator 流程的第一步，对每个传入的 URL 做最基础的合法性检查。不涉及 DNS 解析和 IP 网段判断——那些在内网环境里属于过度设计。

```go
// internal/crawler/orchestrator/validate.go

// validateURL 对传入的 URL 做基本合法性检查。
// 这不是安全模块，只是兜底拦截明显非法的输入。
func validateURL(rawURL string) error {
    u, err := url.Parse(rawURL)
    if err != nil {
        return fmt.Errorf("invalid url: %w", err)
    }

    // 只允许 http/https
    if u.Scheme != "http" && u.Scheme != "https" {
        return fmt.Errorf("unsupported scheme: %s", u.Scheme)
    }

    // 拒绝空 Host
    if u.Host == "" {
        return fmt.Errorf("empty host")
    }

    return nil
}
```

### 4.2 请求后：内容合法性校验（Pipeline 内置）

请求已经发出并拿到响应后，由 Pipeline 中的 `ContentValidator` 检查拿到的内容是否有效。这是真正有业务价值的一层——防止以下情况污染数据：

- 目标服务器返回了错误页/空白页（状态码 200 但内容是"服务器内部错误"）
- HTML 体积极小（可能是反爬拦截页面或跳转页）
- 返回的是 JSON 错误信息而非预期数据（API 类站点）
- 目标 URL 其实是内网服务的响应（比如误传了内网地址，返回了某个内网管理后台的页面）

```go
// internal/crawler/pipeline/content_validator.go

type ContentValidator struct {
    // MinHTMLSize 是有效 HTML 的最小字节数，低于此值视为无效内容
    MinHTMLSize int // 默认 100 bytes
    // MinJSONSize 是有效 JSON 响应的最小字节数
    MinJSONSize int // 默认 10 bytes
    // BlockPatterns 是内容中不应出现的敏感关键词列表
    // 如 ["Internal Server Error", "nginx", "php-fpm"]
    BlockPatterns []string
}

func (c *ContentValidator) Name() string { return "content_validator" }

func (c *ContentValidator) Process(fields map[string]any, specs []string, page *model.Page) (map[string]any, []FieldError) {
    var errs []FieldError

    // 检查 HTML 内容长度
    if page.RawHTML != "" && len(page.RawHTML) < c.MinHTMLSize {
        errs = append(errs, FieldError{
            Field:   "*",
            Code:    "content_invalid",
            Message: fmt.Sprintf("html body too small (%d bytes), likely an error page", len(page.RawHTML)),
        })
    }

    // 检查 JSON 内容长度
    if page.JSON != "" && len(page.JSON) < c.MinJSONSize {
        errs = append(errs, FieldError{
            Field:   "*",
            Code:    "content_invalid",
            Message: fmt.Sprintf("json body too small (%d bytes)", len(page.JSON)),
        })
    }

    // 检查是否命中屏蔽关键词
    for _, pattern := range c.BlockPatterns {
        if strings.Contains(page.RawHTML, pattern) {
            errs = append(errs, FieldError{
                Field:   "*",
                Code:    "content_invalid",
                Message: fmt.Sprintf("response contains blocked pattern: %q", pattern),
            })
        }
    }

    return fields, errs
}
```

**两层的关系：**

```
请求前: validateURL()     → 拦明显非法的 URL（file://、空 Host）
          │
          ▼ 通过
       发起 HTTP 请求
          │
          ▼
请求后: ContentValidator  → 拦无效/异常/内网响应内容
```

这两层加起来约 60 行代码，零配置成本，不引入独立的 security 包，但能在数据入库前过滤掉噪音和异常。如果将来系统对外暴露或接入不可信上游，再补 DNS 级 IP 校验即可。

---

## 5. Orchestrator（编排中心）

```go
// internal/crawler/orchestrator/orchestrator.go（伪代码）

func (o *Orchestrator) Execute(ctx context.Context, task RemoteTask) (*ScrapeResult, error) {
    // Step 0: URL 基本校验
    if err := validateURL(task.URL); err != nil {
        return nil, fmt.Errorf("url rejected: %w", err)
    }

    // Step 1: 路由——找到匹配的 Extractor
    ext := o.registry.Match(task.URL)
    if ext == nil {
        return nil, fmt.Errorf("no extractor for url: %s", task.URL)
    }

    // Step 2: 站点级限流
    if err := o.rateLimiter.WaitSite(ctx, task.URL, ext.RateLimit()); err != nil {
        return nil, err
    }

    // Step 3: 认证（如需要）
    var cookies []http.Cookie
    if auth := ext.AuthProvider(); auth != nil {
        var err error
        cookies, err = auth.GetCookies(ctx)
        if err != nil {
            return nil, fmt.Errorf("auth failed: %w", err)
        }
    }

    // Step 4: 选择 Fetcher 并抓取（带重试）
    fetcher := o.selectFetcher(ext.FetcherType(), task.ForceBrowser)
    page, err := o.fetchWithRetry(ctx, fetcher, task.URL, cookies)
    if err != nil {
        return nil, fmt.Errorf("fetch failed: %w", err)
    }

    // Step 5: Extractor 提取字段
    fields, extractErrors := ext.Extract(page, task.Fields)

    // Step 6: Pipeline 清洗校验（含内容合法性检查）
    cleaned, pipeErrors := o.pipeline.Process(ctx, fields, task.Fields, page)

    // Step 7: 合并错误 & 组装结果
    allErrors := append(extractErrors, pipeErrors...)

    return &ScrapeResult{
        URL:    task.URL,
        Fields: cleaned,
        Errors: allErrors,
        Metadata: ResultMeta{
            FetcherType:   fetcher.Name(),
            FetchDuration: fetchDuration,
            RetryCount:    retryCount,
        },
    }, nil
}
```

---

## 6. 两级抓取：列表页 → 详情页

商品行情采集的真实场景几乎都是两级：先抓列表页拿到一批商品/文章的 URL，再对每条去详情页抓完整字段。

```go
// 两级抓取的执行流程（伪代码）

// ListExtractor 是列表页的提取器
type ListExtractor interface {
    Extractor // 继承基础接口

    // ExtractDetailURLs 从列表页提取所有详情页的 URL
    ExtractDetailURLs(page *model.Page) ([]string, error)

    // HasNextPage 判断是否有下一页
    HasNextPage(page *model.Page) bool

    // NextPageURL 返回下一页的 URL
    NextPageURL(page *model.Page, currentPage int) (string, error)
}

// Orchestrator 处理两级抓取
func (o *Orchestrator) ExecuteTwoLevel(ctx context.Context, listURL string, detailFields []string) ([]ScrapeResult, error) {
    var allResults []ScrapeResult

    currentURL := listURL
    for currentURL != "" {
        // 抓列表页
        listPage, _ := o.fetchPage(ctx, currentURL)
        listExt := o.registry.Match(currentURL).(ListExtractor)

        // 提取详情页 URL
        detailURLs, _ := listExt.ExtractDetailURLs(listPage)

        // 并发抓取所有详情页（受全局限流控制）
        results := o.fetchDetailsConcurrently(ctx, detailURLs, detailFields)
        allResults = append(allResults, results...)

        // 检查是否有下一页
        if listExt.HasNextPage(listPage) {
            currentURL, _ = listExt.NextPageURL(listPage, currentPage)
        } else {
            currentURL = ""
        }
    }

    return allResults, nil
}
```

列表页到详情页的翻页/递归是爬虫内部的事，不应该暴露给 API 层。API 层只需说"我要这个列表页下所有商品的 title 和 price"，剩下的由 Orchestrator + Extractor 自己完成。

---

## 7. 扩展机制：如何新增一个站点

只需要在 `extractor/sites/` 下加一个文件，实现 `Extractor` 接口。以抓取 example.com 的商品页为例：

```go
// internal/crawler/extractor/sites/example_com.go

package sites

import (
    "strings"
    "github.com/PuerkitoBio/goquery"
    "your-project/internal/crawler/extractor"
    "your-project/internal/crawler/model"
)

// init() 自注册
func init() {
    extractor.Register(&ExampleExtractor{})
}

type ExampleExtractor struct {
    extractor.Base // 继承公共方法（ParsePrice, ParseDate 等）
}

func (e *ExampleExtractor) Match(rawURL string) bool {
    u, _ := url.Parse(rawURL)
    return u.Host == "www.example.com"
}

func (e *ExampleExtractor) FetcherType() extractor.FetcherType {
    return extractor.FetcherHTTP
}

func (e *ExampleExtractor) RateLimit() time.Duration {
    return 2 * time.Second
}

func (e *ExampleExtractor) AuthProvider() extractor.AuthProvider {
    return nil
}

// Extract 只接收字段名，选择器由 Extractor 内部维护
func (e *ExampleExtractor) Extract(page *model.Page, fields []string) (map[string]any, error) {
    doc, err := goquery.NewDocumentFromReader(strings.NewReader(page.RawHTML))
    if err != nil {
        return nil, err
    }

    result := make(map[string]any, len(fields))
    for _, fieldName := range fields {
        switch fieldName {
        case "title":
            result["title"] = strings.TrimSpace(doc.Find("h1.product-title").First().Text())
        case "price":
            raw := doc.Find("span.price-current").First().Text()
            result["price"] = e.ParsePrice(raw)
        case "description":
            html, _ := doc.Find("div.product-desc").First().Html()
            result["description"] = html
        case "image_url":
            src, _ := doc.Find("img.product-main-image").First().Attr("src")
            result["image_url"] = src
        }
    }
    return result, nil
}
```

就这样。不用改任何其他文件。编译后自动生效。

---

## 8. Pipeline：数据处理管线

```go
// internal/crawler/pipeline/pipeline.go

type Pipeline struct {
    steps []Step
}

type Step interface {
    Name() string
    Process(fields map[string]any, specs []string, page *model.Page) (map[string]any, []FieldError)
}

// 内置步骤（按顺序执行）：
// 1. CleanerStep         — 去首尾空白、HTML 标签剥离、全角半角转换
// 2. ContentValidatorStep — 内容合法性校验（响应体大小、屏蔽关键词、是否为错误页）
// 3. FieldValidatorStep   — 字段校验（必填、类型、自定义正则）
// 4. TransformerStep      — 类型转换（string→int, string→float, 日期格式统一为 RFC3339）
// 5. NormalizerStep       — 归一化（货币符号统一、单位归一化）

func DefaultPipeline() *Pipeline {
    return &Pipeline{
        steps: []Step{
            &CleanerStep{},
            &ContentValidator{MinHTMLSize: 100, MinJSONSize: 10},
            &FieldValidatorStep{},
            &TransformerStep{},
            &NormalizerStep{},
        },
    }
}
```

Pipeline 各步骤之间通过 `map[string]any` 传递数据，每个 Step 可以修改 fields、追加 FieldError。如果 `ContentValidator` 检测到内容无效，后续的 `FieldValidator` 依然会运行（不阻断管线），但结果中的 Errors 会带上 `content_invalid` 标记，Service 层可以根据这个标记决定是否丢弃该结果。

---

## 9. 关键设计决策 & 为什么

| 决策 | 原因 |
|------|------|
| **API 只传字段名，不传选择器** | 页面结构变化只需改 Extractor，API 层不受影响。耦合度最低 |
| **Extractor 接口化 + 注册表** | 新增站点零侵入核心代码，init() 自注册，不会忘记注册 |
| **Extractor 直接负责 HTML 解析** | 解析和提取是紧耦合操作，放在同一层比拆成两层更直观，减少中间数据结构 |
| **Fetcher 分为 HTTP / Browser** | 传统页面用 HTTP 快且省资源，SPA 页面用 chromedp 渲染后再提取 |
| **Extractor 自己声明 FetcherType** | 每个站点知道自己是什么类型，外面不需要判断 |
| **Pipeline 可插拔** | 不同站点可能有不同的清洗/校验需求，按需组装管线 |
| **BaseExtractor 提供公共方法** | 减少样板代码，`ParsePrice`、`ParseDate` 等方法直接复用 |
| **内容校验放在 Pipeline 而非前置** | 请求前后的校验职责不同：前置做 URL 格式检查，后置做内容质量检查。后置能拦截"请求成功但内容是垃圾"的情况 |
| **Service 层独立于 Crawler 层** | 任务管理、结果落库是业务逻辑，不应耦合在爬虫核心里 |

---

## 10. 数据持久化（SQLite）

### 10.1 为什么选 SQLite

| 考量 | 我们的场景 | SQLite 表现 |
|------|-----------|-------------|
| 数据规模 | 日几万条，年千万级以内 | 单表千万行无压力 |
| 并发写入 | 受限于全局限流，每秒几十条 | 单写锁完全够用 |
| 部署运维 | 单人开发，无专职 DBA | 零运维：一个 `.db` 文件，无需安装服务、配端口、管权限 |
| 网络访问 | 仅本地爬虫服务使用 | 不需要网络连接能力 |
| 开发调试 | 快速迭代 | 测试用 `:memory:` 内存数据库，跑完就消失，不污染环境 |
| 迁移成本 | 未来可能换库 | `database/sql` 标准接口，换驱动和连接串即可，业务代码不动 |

### 10.2 SQLite vs PostgreSQL / MySQL

| | SQLite | PostgreSQL / MySQL |
|---|---|---|
| **部署** | 零依赖，一个文件，可编译进 Go 二进制 | 需要独立安装数据库服务，配端口、用户、权限 |
| **运维** | 无进程守护，无连接池，备份即 `cp` | 需要备份策略、连接数管理、慢查询优化、版本升级 |
| **并发写入** | 单写锁，同时只有一个连接写入（读可并发） | 支持高并发读写，几百连接同时写入 |
| **数据量** | 几百 MB 到几 GB 很舒适，TB 级开始吃力 | 几十 TB 不成问题 |
| **网络访问** | 不支持，仅本机进程内访问 | 多个服务可通过网络连接同一库 |
| **功能** | JSON 函数、窗口函数、CTE 都有，缺存储过程和用户管理 | 全套：存储过程、触发器、视图、角色权限、扩展插件 |
| **速度** | 零网络开销，小数据量下通常比 PG/MySQL 快 | 数据量上去后加上索引优化才显出优势 |

### 10.3 Store 接口

```go
// internal/store/interface.go

package store

import (
    "context"
    "time"
)

// Store 是所有数据持久化操作的抽象接口。
// 目前唯一的实现是 SQLite，但通过接口隔离开，将来换库只需改实现。
type Store interface {
    // --- 抓取结果 ---

    // SaveResult 保存一条抓取结果，如果 URL 已存在则更新（upsert）
    SaveResult(ctx context.Context, r *ScrapeResult) error

    // GetResult 根据 ID 查询单条结果
    GetResult(ctx context.Context, id int64) (*ScrapeResult, error)

    // GetResultByURL 根据 URL 查询最新的抓取结果
    GetResultByURL(ctx context.Context, url string) (*ScrapeResult, error)

    // ListResults 分页查询结果列表
    ListResults(ctx context.Context, offset, limit int) ([]*ScrapeResult, error)

    // DeleteResult 删除一条结果（软删除，打标记不真删）
    DeleteResult(ctx context.Context, id int64) error

    // --- 任务记录 ---

    // SaveTask 保存或更新任务状态
    SaveTask(ctx context.Context, t *TaskRecord) error

    // GetTask 根据任务 ID 查询
    GetTask(ctx context.Context, taskID string) (*TaskRecord, error)

    // ListTasks 分页查询任务列表
    ListTasks(ctx context.Context, offset, limit int) ([]*TaskRecord, error)

    // --- 去重 ---

    // IsDuplicate 判断 URL 是否已成功抓取过（在有效期内）
    // ttl 是去重有效期，过期后可重新抓取
    IsDuplicate(ctx context.Context, url string, ttl time.Duration) (bool, error)
}
```

### 10.4 表结构

```sql
-- 抓取结果表
CREATE TABLE IF NOT EXISTS scrape_results (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    url           TEXT NOT NULL UNIQUE,
    domain        TEXT NOT NULL,              -- 从 URL 解析的域名，方便按站点查询
    fields_json   TEXT NOT NULL,              -- 提取的字段，JSON 格式存储
    raw_html      TEXT,                       -- 原始 HTML（可选保留，调试用；上线后可关）
    meta_json     TEXT,                       -- ResultMeta 的 JSON
    errors_json   TEXT,                       -- FieldError 列表的 JSON（如有）
    is_deleted    INTEGER DEFAULT 0,          -- 软删除标记：0=正常，1=已删除
    created_at    DATETIME NOT NULL,
    updated_at    DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_results_domain ON scrape_results(domain);
CREATE INDEX IF NOT EXISTS idx_results_created ON scrape_results(created_at);
CREATE INDEX IF NOT EXISTS idx_results_deleted ON scrape_results(is_deleted);

-- 任务记录表
CREATE TABLE IF NOT EXISTS tasks (
    task_id       TEXT PRIMARY KEY,           -- UUID
    status        TEXT NOT NULL DEFAULT 'pending',  -- pending | running | done | failed | cancelled
    request_json  TEXT NOT NULL,              -- ScrapeRequest 的 JSON
    result_ids    TEXT,                       -- 关联的 scrape_results.id，逗号分隔
    error_msg     TEXT,
    created_at    DATETIME NOT NULL,
    updated_at    DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status);
CREATE INDEX IF NOT EXISTS idx_tasks_created ON tasks(created_at);
```

**表结构说明：**

- **字段用 JSON 存而不是单独列**——不同站点提取的字段名和数量都不一样（商品页有 "price"，新闻页有 "author"），没法用固定列。SQLite 的 JSON 函数（`json_extract`、`json_each`）可以查询 JSON 内部的字段值，需要结构化查询时也不成问题
- **`raw_html` 可选**——调试阶段保留原始 HTML 很有用，上线后通过配置关掉，节省磁盘
- **软删除**——`is_deleted` 标记代替真删，误删了能恢复。定期清理任务可以扫这个字段
- **`domain` 冗余列**——从 URL 提取出来单独存，方便按站点统计和查询，不用每次 `LIKE '%domain%'`

### 10.5 SQLite 实现要点

```go
// internal/store/sqlite.go

package store

import (
    "context"
    "database/sql"
    "encoding/json"
    "time"

    _ "github.com/mattn/go-sqlite3"
)

type SQLiteStore struct {
    db *sql.DB
}

func NewSQLite(path string) (*SQLiteStore, error) {
    db, err := sql.Open("sqlite3", path+"?_journal_mode=WAL&_busy_timeout=5000")
    if err != nil {
        return nil, fmt.Errorf("open sqlite: %w", err)
    }

    // WAL 模式：写入和读取可以并发，不互相阻塞
    // busy_timeout：遇到锁时等待最多 5 秒而不是立即报错

    if err := migrate(db); err != nil {
        return nil, fmt.Errorf("migrate: %w", err)
    }

    return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) Close() error {
    return s.db.Close()
}

func (s *SQLiteStore) SaveResult(ctx context.Context, r *ScrapeResult) error {
    fieldsJSON, _ := json.Marshal(r.Fields)
    metaJSON, _ := json.Marshal(r.Metadata)
    errorsJSON, _ := json.Marshal(r.Errors)
    domain := extractDomain(r.URL)
    now := time.Now()

    _, err := s.db.ExecContext(ctx, `
        INSERT INTO scrape_results (url, domain, fields_json, raw_html, meta_json, errors_json, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT(url) DO UPDATE SET
            fields_json = excluded.fields_json,
            raw_html    = excluded.raw_html,
            meta_json   = excluded.meta_json,
            errors_json = excluded.errors_json,
            updated_at  = excluded.updated_at
    `, r.URL, domain, string(fieldsJSON), "", string(metaJSON), string(errorsJSON), now, now)

    return err
}

func (s *SQLiteStore) IsDuplicate(ctx context.Context, url string, ttl time.Duration) (bool, error) {
    var count int
    err := s.db.QueryRowContext(ctx, `
        SELECT COUNT(*) FROM scrape_results
        WHERE url = ? AND is_deleted = 0 AND created_at > ?
    `, url, time.Now().Add(-ttl)).Scan(&count)
    return count > 0, err
}
```

两个重要的连接参数：

- **`_journal_mode=WAL`**——Write-Ahead Logging，让读操作不会被写操作阻塞。爬虫在写入上一条结果的同时可以查询下一条 URL 是否已存在（去重）
- **`_busy_timeout=5000`**——遇到写锁时等待 5 秒而不是立即报 `database is locked`。你们的写入频率下基本不会触发，加它是以防万一

### 10.6 数据流中的位置

```
Orchestrator.Execute()
    │
    ├─ Fetch    → 拿页面
    ├─ Extract  → 提取字段
    ├─ Pipeline → 清洗校验
    │
    ├─ Store.SaveResult()   ← 持久化入库
    │
    └─ return ScrapeResult  ← 返回给 API 层
```

每次抓取无论成功还是部分失败都入库。内容严重异常的（`ContentValidator` 报 `content_invalid`）也入库但标记对应错误，供后续排查。Service 层在返回结果给 API 层的同时已经完成了持久化，无需额外步骤。

---

## 11. 依赖库推荐

```
github.com/PuerkitoBio/goquery   # jQuery 风格的 HTML 解析（基于 net/html）
github.com/chromedp/chromedp     # Headless Chrome 控制
github.com/tidwall/gjson         # JSONPath 解析（API 返回 JSON 时使用）
github.com/antchfx/htmlquery     # XPath 支持
github.com/mattn/go-sqlite3      # SQLite 驱动（纯 Go，无 CGO 依赖时用 modernc.org/sqlite）
github.com/go-redis/redis/v9     # 缓存 & 去重 & 任务队列（需要时引入）
```

---

## 12. 配置结构

```go
// config/config.go

type Config struct {
    Server struct {
        Port        int           `yaml:"port"`
        ReadTimeout time.Duration `yaml:"read_timeout"`
    }

    Crawler struct {
        MaxConcurrency int           `yaml:"max_concurrency"` // 全局并发上限（与 Scheduler.MaxConcurrency 协同）
        DefaultTimeout time.Duration `yaml:"default_timeout"`
        DefaultRetry   int           `yaml:"default_retry"`
        UserAgentPool  []string      `yaml:"user_agent_pool"`
    }

    Scheduler struct {
        PollInterval   time.Duration `yaml:"poll_interval"`    // 轮询 API 间隔，例如 5s
        FetchLimit     int           `yaml:"fetch_limit"`      // 单次拉取任务数上限
        MaxConcurrency int           `yaml:"max_concurrency"`  // 最大并发执行数
        ResultTTL      time.Duration `yaml:"result_ttl"`       // URL 去重有效期，例如 24h
    }

    APIClient struct {
        BaseURL    string        `yaml:"base_url"`
        Timeout    time.Duration `yaml:"timeout"`
        MaxRetries int           `yaml:"max_retries"`
        AuthToken  string        `yaml:"auth_token"`  // 如有鉴权需求
    }

    RateLimit struct {
        GlobalPerSecond int `yaml:"global_per_second"` // 全局限流
    }

    Proxy struct {
        Enabled  bool     `yaml:"enabled"`
        Pool     []string `yaml:"pool"`
        Strategy string   `yaml:"strategy"` // "round_robin" | "random"
    }

    Browser struct {
        Headless       bool          `yaml:"headless"`
        PoolSize       int           `yaml:"pool_size"`
        DefaultTimeout time.Duration `yaml:"default_timeout"`
    }

    // 内容合法性校验
    ContentValidation struct {
        MinHTMLSize    int      `yaml:"min_html_size"`    // 有效 HTML 最小字节数，默认 100
        MinJSONSize    int      `yaml:"min_json_size"`    // 有效 JSON 最小字节数，默认 10
        BlockPatterns  []string `yaml:"block_patterns"`   // 内容中不应出现的关键词
    }

    // 站点级覆盖配置
    Sites []SiteConfig `yaml:"sites"`
}

type SiteConfig struct {
    Domain    string        `yaml:"domain"`
    RateLimit time.Duration `yaml:"rate_limit"`
    Fetcher   string        `yaml:"fetcher"` // "http" | "browser"
    Auth      *AuthConfig   `yaml:"auth"`
}
```

---

## 13. 常见场景应对

| 场景 | 解决方案 |
|------|----------|
| **分页（列表→详情）** | 由 Orchestrator 内部处理，ListExtractor 提供 `HasNextPage` / `NextPageURL`。API 层只提交一个列表页 URL |
| **登录态** | Extractor 实现 `AuthProvider`，内部管理 cookie 过期刷新。Orchestrator 抓取前调用 `GetCookies()` |
| **反爬 / 限速** | middleware 层做 UA 轮换 + 代理切换。遵守目标网站的 robots.txt 和服务条款，限速而非对抗式绕过 |
| **动态渲染页面（SPA）** | Extractor 声明 `FetcherBrowser`，BrowserFetcher 用 chromedp 等待目标选择器出现后再返回 |
| **字段多且有依赖** | Extractor 内可以有多步提取逻辑（比如先拿列表，再对每个 item 拿详情） |
| **字段提取失败** | Pipeline 的 FieldValidator 标记 FieldError，结果里带 Errors 返回，不阻断其他字段 |
| **抓到了错误页/空页** | Pipeline 的 ContentValidator 检测响应体大小和屏蔽关键词，标记 `content_invalid`，Service 层可据此丢弃或重试 |
| **调试困难** | ResultMeta 记录每一步耗时、重试次数、Fetcher 类型；FieldResult.Raw 保留原始提取值 |
