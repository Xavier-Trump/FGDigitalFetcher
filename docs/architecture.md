# FGDigitalFetcher — 架构文档

> 本文档描述当前**实际实现**的架构、目录结构、核心接口与数据模型。
> 演进过程中与最初设计的差异，以及尚未实现的规划项，统一收在文末「规划中」一节。

## 0. 定位与设计目标

FGDigitalFetcher 是一个 Go 编写的农产品价格抓取服务，从惠农网、肉交所等站点抓取当日行情，持久化到 SQLite，并对外提供 HTTP 接口与数据看板。

- **自建 API 层**：不再依赖外部团队——服务自带 HTTP API（提交任务 / 查任务 / 查结果 / 查状态），由内部 Scheduler 常驻调度
- **语义化字段**：调用方只传字段名（如 `price_list`、`avg_price`），CSS 选择器由站点 Extractor 内部维护，页面改版只改 Extractor 一处
- **模块化**：每个组件一个职责，通过接口解耦，新增站点零侵入核心代码
- **双模式抓取**：HTTP 直取（服务端渲染页面）+ Headless 浏览器（SPA/JS 渲染页面，chromedp 驱动 Edge/Chrome）
- **单人/中等规模**：SQLite 单文件零运维，全局限流 + 站点级错峰对抗反爬

## 1. 整体架构

```mermaid
flowchart TB
    subgraph CMD["入口"]
        cli["cmd/fetcher<br/>一次性 CLI"]
        daemon["cmd/fetcherd<br/>常驻服务"]
    end

    subgraph Service["Service 层"]
        api["HTTP API<br/>提交任务 / 查任务 / 查结果 / 查状态<br/>+ 数据看板 dashboard.html"]
        sc["Scheduler 常驻调度器<br/>轮询 tasks 表 → 认领 → 并发执行 → 回写状态"]
        api --> sc
    end

    subgraph Crawler["Crawler 层"]
        orch["Orchestrator 编排中心<br/>URL校验 → 路由 → 限流 → 抓取 → 提取 → 管线"]
        subgraph Fetch["Fetch 抓取层"]
            http["HTTPFetcher<br/>(net/http)"]
            browser["BrowserFetcher<br/>(chromedp，手动启动 + Job Object)"]
        end
        subgraph Extract["Extract 抽取层 ★核心"]
            registry["ExtractorRegistry<br/>init() 自动注册"]
        end
        subgraph Pipeline["Pipeline 管线层"]
            steps["Cleaner → ContentValidator → FieldValidator<br/>→ Transformer → Normalizer"]
        end
        mid["Middleware：站点级 RateLimiter"]
        orch --> Fetch
        orch --> Extract
        orch --> Pipeline
        orch --> mid
    end

    subgraph Store["Store 持久化层"]
        sqlite[("SQLite<br/>scrape_results + tasks")]
    end

    Service --> Crawler
    Crawler --> Store
    Service --> Store
```

**数据流一句话总结：**

> HTTP API（或 CLI）提交任务 → Scheduler 轮询 `tasks` 表认领 pending 任务 → Orchestrator 校验 URL 并路由到匹配的 Extractor → Fetcher 拿页面 → Extractor 按字段名提取 → Pipeline 清洗校验 → 结果写入 `scrape_results` 并回写任务状态。

## 2. 目录结构

```
FGDigitalFetcher/                        # 项目根
├── cmd/
│   ├── fetcher/
│   │   └── main.go                      # 一次性 CLI（--site/--province/--category/--search/--url）
│   └── fetcherd/
│       └── main.go                      # 常驻服务入口（HTTP API + Scheduler）
├── config/
│   └── config.go                        # Config 结构 + Default + Load(YAML)
├── config.yaml                          # 配置文件示例
├── internal/
│   ├── service/                         # Service 层
│   │   ├── service.go                   # Service：Start / Stop（组装 store+scheduler+orchestrator）
│   │   ├── scheduler.go                 # Scheduler 常驻调度器 + executor 接口
│   │   ├── httpapi.go                   # HTTP 路由 + 数据看板（embed dashboard.html）
│   │   └── dashboard.html               # 数据看板页面（embed 进二进制）
│   ├── store/                           # 持久化层
│   │   ├── interface.go                 # Store 接口（结果 + 任务 + 去重）
│   │   ├── sqlite.go                    # SQLiteStore（结果相关）
│   │   ├── task_store.go                # SQLiteStore（任务相关）
│   │   └── migration.go                 # 建表 & 索引
│   ├── crawler/
│   │   ├── orchestrator/
│   │   │   ├── orchestrator.go          # 编排中心：URL校验→路由→限流→抓取→提取→管线
│   │   │   └── validate.go              # validateURL
│   │   ├── fetcher/
│   │   │   ├── interface.go             # Fetcher 接口 + FetchOptions
│   │   │   ├── http.go                  # HTTPFetcher
│   │   │   ├── browser.go               # BrowserFetcher（chromedp，Edge/Chrome）
│   │   │   ├── job_windows.go           # Windows Job Object（杀浏览器进程树）
│   │   │   └── job_other.go             # 非 Windows no-op
│   │   ├── extractor/
│   │   │   ├── interface.go             # Extractor + 可选接口（SiteNamer/ProvinceURLBuilder/CategoryURLBuilder）
│   │   │   ├── registry.go              # 注册表：Register / Match / All
│   │   │   ├── base.go                  # 公共工具方法
│   │   │   └── sites/
│   │   │       ├── cnhnb/               # 惠农网（元/斤）
│   │   │       └── roujiaosuo/          # 肉交所（元/吨）
│   │   ├── pipeline/                    # 清洗管线：5 个 Step
│   │   └── middleware/
│   │       └── ratelimit.go             # 站点级限流器（跨并发任务错峰）
│   ├── task/
│   │   └── expand.go                    # 语义请求 → URL 列表展开（CLI 与 API 共用）
│   ├── geo/
│   │   └── provinces.go                 # 省份别名归一化
│   └── model/
│       ├── page.go                      # Page
│       ├── result.go                    # ScrapeResult / FieldResult / FieldError / ResultMeta
│       └── task.go                      # Task / TaskStatus / CrawlRequest
├── docs/
│   ├── architecture.md                  # 本文档
│   └── dev-plan.md                      # 开发计划
└── LICENSE
```

## 3. 核心接口设计

### 3.1 Extractor 接口（核心扩展点）

```go
// internal/crawler/extractor/interface.go

type Extractor interface {
    Match(rawURL string) bool                       // 是否由本提取器负责该 URL
    FetcherType() FetcherType                       // 推荐抓取方式
    Extract(page *model.Page, fields []string) (map[string]any, error) // 按字段名提取
    RateLimit() time.Duration                       // 站点请求间隔
    AuthProvider() AuthProvider                     // 登录认证，无需则 nil
}

type FetcherType int
const (
    FetcherHTTP    FetcherType = iota // net/http 直取
    FetcherBrowser                    // Headless 浏览器
)

type AuthProvider interface {
    GetCookies(ctx context.Context) ([]*http.Cookie, error)
    Invalidate()
}
```

**可选能力接口**（驱动层用类型断言探测，新增站点按需实现）：

```go
// 站点标识（用于 --site 筛选、日志、看板分组）
type SiteNamer interface { Name() string }

// 按省份构造抓取 URL
type ProvinceURLBuilder interface {
    ProvinceURL(province string) (url string, ok bool)
    Provinces() []string
}

// 按中文品种名构造 URL
type CategoryURLBuilder interface {
    BuildURL(category, province string) (url string, err error)
    SearchCategories(query string) []string   // 子串模糊搜索（空串返回空）
    AllCategories() []string                  // 全部品种（供看板品种选择器）
}
```

### 3.2 Fetcher 接口

```go
// internal/crawler/fetcher/interface.go

type Fetcher interface {
    Fetch(ctx context.Context, url string, opts FetchOptions) (*model.Page, error)
    Name() string
}

type FetchOptions struct {
    Timeout time.Duration
    Headers http.Header
    Cookies []*http.Cookie
}
```

两个实现：
- **HTTPFetcher**：`net/http` 直取，10MB 响应体上限、30s 超时兜底
- **BrowserFetcher**：chromedp 驱动 headless 浏览器。注意 chromedp 自带的 ExecAllocator 依赖浏览器把 DevTools 地址打到 stdout，但 Edge 在 Windows 上不这么干，因此改为**手动启动浏览器 + 轮询 `/json/version` 拿 WebSocket 地址 + `chromedp.NewRemoteAllocator` 连接**；进程清理用 **Windows Job Object（KILL_ON_JOB_CLOSE）**，只杀本浏览器进程树、不误伤用户其它浏览器

### 3.3 Store 接口

```go
// internal/store/interface.go

type Store interface {
    // --- 抓取结果 ---
    SaveResult(ctx context.Context, r *model.ScrapeResult) error
    GetResult(ctx context.Context, id int64) (*model.ScrapeResult, error)
    GetResultByURL(ctx context.Context, url string) (*model.ScrapeResult, error)
    ListResults(ctx context.Context, offset, limit int) ([]*model.ScrapeResult, error)
    DeleteResult(ctx context.Context, id int64) error

    // --- 任务 ---
    EnqueueTask(ctx context.Context, t *model.Task) (int64, error)
    ListTasks(ctx context.Context, status model.TaskStatus, limit int) ([]*model.Task, error)
    GetTask(ctx context.Context, id int64) (*model.Task, error)
    UpdateTaskStatus(ctx context.Context, id int64, status model.TaskStatus, resultID int64, errMsg string) error
    GetResultIDByURL(ctx context.Context, url string) (int64, error)

    // --- 去重 ---
    IsDuplicate(ctx context.Context, url string, ttl time.Duration) (bool, error)
}
```

### 3.4 executor（Scheduler 内部依赖的最小执行接口）

```go
// internal/service/scheduler.go

// Scheduler 只依赖这个最小接口而非具体 Orchestrator，
// 既解耦「调度」与「抓取执行」，也便于单测注入假实现。
type executor interface {
    Execute(ctx context.Context, url string, fields []string) (*model.ScrapeResult, error)
}
```

### 3.5 配置结构

```go
// config/config.go

type Config struct {
    Server    ServerConfig    `yaml:"server"`
    Scheduler SchedulerConfig `yaml:"scheduler"`
    Store     StoreConfig     `yaml:"store"`
    Browser   BrowserConfig   `yaml:"browser"`
}

type ServerConfig struct { Port int }
type SchedulerConfig struct {
    PollInterval   time.Duration // 轮询 pending 任务的间隔
    MaxConcurrency int           // 最大并发执行数
    ResultTTL      time.Duration // URL 去重有效期
    SiteInterval   time.Duration // 同一站点两次请求最小间隔
}
type StoreConfig struct { Path string }
type BrowserConfig struct {
    Headless     bool          // 无头模式
    ExecPath     string        // 浏览器路径，空则自动探测 Edge/Chrome
    WaitSelector string        // 渲染完成判定：等待该选择器可见
    Timeout      time.Duration // 单次抓取超时
}
```

`Default()` 提供开箱即用默认值；`Load(path)` 从 YAML 加载（以默认值为底、文件覆盖，支持 `5s`/`24h` 这类 duration 字符串）；命令行 flag 可在加载后再覆盖（见 `cmd/fetcherd` 的 `applyFlagOverrides`）。

## 4. 数据模型

```go
// internal/model/task.go

type TaskStatus string
const (
    TaskPending   TaskStatus = "pending"
    TaskRunning   TaskStatus = "running"
    TaskDone      TaskStatus = "done"
    TaskFailed    TaskStatus = "failed"
    TaskCancelled TaskStatus = "cancelled"
)

type Task struct {
    ID        int64
    URL       string
    Fields    []string
    Status    TaskStatus
    Priority  int
    ResultID  int64      // 成功后关联 scrape_results.id
    ErrorMsg  string
    CreatedAt time.Time
    UpdatedAt time.Time
}

// CrawlRequest 是 HTTP API 提交的语义化抓取请求，可展开成多个 Task
type CrawlRequest struct {
    Site     string   `json:"site"`
    Province string   `json:"province"`
    AllProv  bool     `json:"all_provinces"`
    Category string   `json:"category"`
    Fields   []string `json:"fields"`
}
```

```go
// internal/model/result.go

type ScrapeResult struct {
    URL       string
    Fields    map[string]FieldResult
    Metadata  ResultMeta
    Errors    []FieldError
    Timestamp time.Time
}

type FieldResult struct { Name string; Value any; Type string; Raw string }
type FieldError  struct { Field string; Code string; Message string }
type ResultMeta   struct {
    FetcherType     string        // "http" | "browser"
    FetchDuration   time.Duration
    ExtractDuration time.Duration
    RetryCount      int
    Cached          bool
}
```

```go
// internal/model/page.go

type Page struct {
    URL         string
    StatusCode  int
    RawHTML     string        // HTTP 直取或浏览器渲染后的 HTML
    Headers     http.Header
    Cookies     []*http.Cookie
    ContentType string
}
```

## 5. 关键流程

### 5.1 Orchestrator.Execute（单次抓取）

```
validateURL → Match Extractor → 站点限流（含抖动）→ 认证（如需）
→ 选择 Fetcher → 抓取 → Extract 提取 → Pipeline 清洗 → 组装 ScrapeResult
```

要点：
- `Execute` 永远返回非 nil 的 `ScrapeResult`，整体失败也带 `Errors`，调用方统一处理
- `ErrNoExtractor` 哨兵错误，`errors.Is` 可判断
- 限流抖动 `[-21%, +100%)`，时序接近真人防反爬
- `selectFetcher` 按 `FetcherType` 路由，`FetcherBrowser` 时若 `browserFetcher` 为 nil 返回明确错误

### 5.2 Scheduler.Run（常驻调度）

```
recoverStaleRunning（把残留 running 重置为 pending）
  → 立即 poll 一轮，之后每 PollInterval poll 一次
  → poll：取 pending 任务 → 先占并发槽位 → 认领(标记 running) → goroutine 执行
  → 执行：IsDuplicate 去重 → limiter.Wait 站点错峰 → executor.Execute
         → SaveResult + GetResultIDByURL → UpdateTaskStatus(done/failed)
```

要点：
- `tasks` 表是唯一事实来源，重启后 pending 任务不丢
- worker pool + 信号量控制并发；先占槽位再认领，避免「标记 running 却没在跑」
- 提取失败（`result.Errors` 非空）不入库、任务标 `failed`；单任务异常不影响调度器整体运行

### 5.3 HTTP API

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/crawl` | 语义化抓取请求，展开成 N 个任务入队 |
| POST | `/api/tasks` | 提交单个 URL 任务 |
| GET  | `/api/tasks` | 列出任务（`?status=&limit=`，默认 pending） |
| GET  | `/api/tasks/{id}` | 查询单任务状态 |
| GET  | `/api/results` | 查询结果（`?url=` 单条 / 分页） |
| GET  | `/api/sites` | 站点 + 全部品种 + 省份（供看板选择器） |
| GET  | `/api/status` | 服务状态（运行中任务数、上次轮询） |
| GET  | `/` | 数据看板页面（embed 的 dashboard.html） |

## 6. 数据持久化（SQLite）

### 6.1 表结构

```sql
CREATE TABLE IF NOT EXISTS scrape_results (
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

CREATE TABLE IF NOT EXISTS tasks (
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
```

要点：
- 字段用 JSON 列存储（不同站点字段名不同）；`domain` 冗余列方便按站点查询
- 软删除 `is_deleted` 标记代替真删
- 连接参数 `_journal_mode=WAL`（读不阻塞写）+ `_busy_timeout=5000`（写锁等待）
- 驱动用 `modernc.org/sqlite`（纯 Go、无 CGO）

### 6.2 为什么选 SQLite

单人开发、无 DBA，日几万条规模，SQLite 零运维（一个 `.db` 文件）、`database/sql` 标准接口换库无痛。

## 7. 关键设计决策

| 决策 | 原因 |
|------|------|
| **API 只传字段名，不传选择器** | 页面改版只改 Extractor，调用方不受影响 |
| **Extractor 接口化 + 注册表** | 新增站点零侵入核心代码，init() 自注册 |
| **可选接口（SiteNamer/ProvinceURLBuilder/CategoryURLBuilder）** | 能力按需声明，驱动层类型断言探测，核心接口保持精简 |
| **Scheduler 依赖 executor 接口而非具体 Orchestrator** | 解耦调度与执行，单测可注入假实现绕开真实限流 |
| **BrowserFetcher 手动启动 + Job Object** | 规避 Edge 在 Windows 上的 chromedp 兼容问题，且精确杀进程树不误伤用户浏览器 |
| **tasks 表是任务唯一事实来源** | 重启后 pending 不丢，状态机可回放 |
| **内容校验放 Pipeline 而非前置** | 前置做 URL 格式检查，后置做内容质量检查，能拦「请求成功但内容是垃圾」 |

## 8. 扩展一个新站点

1. 在 `internal/crawler/extractor/sites/` 下新建站点子包（如 `sites/your_site/`）
2. 实现 `Extractor` 接口；如需按省份/品种遍历，再实现 `ProvinceURLBuilder` / `CategoryURLBuilder`
3. `init()` 中 `extractor.Register(&YourExtractor{})` 自注册
4. 在 `cmd/fetcher` 和 `cmd/fetcherd` 的 import 里各加一行空导入触发自注册
5. 子包 `testdata/` 放真实页面 fixture 写测试

## 9. 依赖

```
github.com/PuerkitoBio/goquery   # HTML 解析（肉交所等 HTML 站点）
github.com/chromedp/chromedp     # Headless 浏览器（SPA 站点）
golang.org/x/sys                 # Windows Job Object（浏览器进程树清理）
gopkg.in/yaml.v3                 # 配置文件解析
modernc.org/sqlite               # 纯 Go SQLite 驱动
```

## 10. 规划中（尚未实现）

以下为最初设计预留、当前未实现的能力，接入对应场景时再补：

- **两级抓取（列表页 → 详情页）**：设计上由 Orchestrator + ListExtractor 处理，当前两个站点都是列表页直接出数据，暂未实现
- **CachedFetcher / 代理池 / 重试策略 / 结构化日志**：middleware 层预留的横切能力，当前只有站点级 RateLimiter 落地
- **BrowserFetcher 并发（tab pool）**：当前单浏览器 context + 互斥串行，多 SPA 站点并发时再升级
- **结果 Timestamp 持久化**：`ScrapeResult.Timestamp` 目前未落库，读回时为零值
- **接入真实 SPA 站点**：BrowserFetcher 框架与 Edge 驱动已就绪，尚缺一个真实 SPA 站点做端到端闭环
