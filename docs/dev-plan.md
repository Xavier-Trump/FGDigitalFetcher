# 爬虫核心 — 开发计划

> 基于 `docs/architecture.md` §15 的上手路径，聚焦于 Crawler 层的逐步实现。
> 当前进度：全部阶段（Fetcher / Extractor / Orchestrator / Pipeline / Store / Service / BrowserFetcher）完成 ✅

---

## 总体路线

```
Fetcher ✅ → Extractor ✅ → Orchestrator ✅ → Pipeline ✅ → Store ✅
                                                              │
                                                    Service 层（HTTP API + Scheduler，自建）✅
```

| 阶段 | 名称 | 目标 | 状态 |
|------|------|------|------|
| ✅ 阶段一 | Fetcher 抓取层 | HTTP GET → Page | 完成 |
| ✅ 阶段二 | Extractor 抽取层 | 按字段名提取结构化数据 | 完成 |
| ✅ 阶段三 | Orchestrator 编排中心 | 把 Fetcher + Extractor 串成完整流水线 | 完成 |
| ✅ 阶段四 | Pipeline 管线层 | 清洗 → 校验 → 转换 → 归一化 | 完成 |
| ✅ 阶段五 | Store 持久化层 | SQLite 存储 + 去重 + 查询 | 完成 |
| ✅ 阶段六 | Service + 自建 API 层 | HTTP 服务 + 常驻调度，形成完整可部署系统 | 完成 |
| ✅ 阶段七 | BrowserFetcher | chromedp 处理 SPA 页面（Edge/Chrome） | 完成 |

---

## 已完成的实现

### 阶段一：Fetcher 抓取层

**实现文件**：`internal/crawler/fetcher/`

| 文件 | 内容 |
|------|------|
| `interface.go` | `Fetcher` 接口 + `FetchOptions` |
| `http.go` | `HTTPFetcher`：GET 抓取、10MB 上限、超时控制、UA 设置 |

**关键设计**：
- 10MB 响应体上限（`io.LimitReader` + 二次确认，避免 OOM）
- 30s 默认超时兜底，可按请求覆盖
- `FetchOptions` 值类型，零值即默认行为

### 阶段二：Extractor 抽取层 ★核心

**实现文件**：`internal/crawler/extractor/`

| 文件 | 内容 |
|------|------|
| `interface.go` | `Extractor` 接口 + `FetcherType` + `AuthProvider` |
| `registry.go` | 全局注册表：`Register` / `Match`（读写锁保护） |
| `base.go` | 公共工具：`ParseNumber` / `ParseDate` / `StripTags` / `TrimSpace` |
| `sites/` | 站点实现（惠农网、肉交所） |

**已接入站点**：

| 站点 | 文件 | 数据 | 价格单位 |
|------|------|------|---------|
| 惠农网 `cnhnb.com` | `sites/cnhnb/` | 各产地当日行情 | 元/斤 |
| 肉交所 `roujiaosuo.com` | `sites/roujiaosuo/` | 肉类商品挂牌价 | 元/吨 |

**关键攻坚**：惠农网行情数据在 `window.__NUXT__` 压缩 IIFE 中（非纯 JSON），实现纯 Go 解包器还原为 JSON（参数名提取 → 调用参数提取 → 标识符替换 → 数字归一 → 键加引号）。

### 阶段三：Orchestrator 编排中心

**实现文件**：`internal/crawler/orchestrator/`

| 文件 | 内容 |
|------|------|
| `orchestrator.go` | `Execute` 完整流水线 + `waitRateLimit` 抖动 |
| `validate.go` | `validateURL` 基础校验 |

**核心流程**：

```
validateURL → Match Extractor → 限流(抖动) → 认证 → 抓取 → 提取 → Pipeline → ScrapeResult
```

**关键设计**：
- `Execute` 永远返回非 nil 的 `ScrapeResult`，整体失败也带 Errors
- `ErrNoExtractor` 哨兵错误，`errors.Is` 可判断
- 限流抖动：`[-21%, +100%)` 随机，时序接近真人防反爬
- 耗时分 `FetchDuration` / `ExtractDuration` 记录

### 阶段四：Pipeline 管线层

**实现文件**：`internal/crawler/pipeline/`

| 文件 | 步骤 |
|------|------|
| `cleaner.go` | CleanerStep：去空白、压缩连续空白 |
| `content_validator.go` | ContentValidator：响应体大小、屏蔽关键词 |
| `field_validator.go` | FieldValidator：空值校验 |
| `transformer.go` | TransformerStep：字符串数字 → float64 |
| `normalizer.go` | NormalizerStep：货币符号归一 |
| `pipeline.go` | Pipeline 执行器 + Step 接口 + DefaultPipeline |

**默认管线**：`Cleaner → ContentValidator → FieldValidator → Transformer → Normalizer`

### 阶段五：Store 持久化层

**实现文件**：`internal/store/`

| 文件 | 内容 |
|------|------|
| `interface.go` | `Store` 接口（CRUD + 去重） |
| `migration.go` | 建表 SQL + 索引 |
| `sqlite.go` | `SQLiteStore` 实现（modernc 纯 Go 驱动） |

**关键设计**：
- WAL 模式 + busy_timeout（读不阻塞写）
- 字段用 JSON 列存储（不同站点字段名不同）
- 软删除（`is_deleted`）可恢复
- URL 去重（TTL 内重复跳过）

---

## 阶段六、七的实现

### 阶段六：Service 层 + 自建 API 层（HTTP 服务 + 常驻调度）

**背景变化**：原设计假设「API 层」由其他团队提供（下发任务、接收结果）。现独立开发，
因此把 API 层也纳入本项目自建：对外暴露 HTTP 接口，内部由 Scheduler 常驻调度，
任务与结果全部落到本地 SQLite，形成一套无需外部依赖的完整爬虫系统。

**架构（自建后）**：

```mermaid
flowchart LR
    U["调用方 / curl / 脚本"] -->|"POST /api/crawl"| API["HTTP API（自建）"]
    API --> TASKS[("tasks 表<br/>任务队列")]
    SC["Scheduler 常驻调度器"] -->|"轮询 pending 任务"| TASKS
    SC --> ORCH["Orchestrator 编排中心"]
    ORCH --> RES[("scrape_results 表<br/>抓取结果")]
    SC -->|"写回状态"| TASKS
    API -->|"GET /api/results"| RES
```

**子任务拆解**（按实现顺序）：

| # | 文件 | 内容 |
|---|------|------|
| 6.1 | `internal/model/task.go` | 任务模型 `Task` + 状态常量 + `CrawlRequest`（语义化抓取请求） |
| 6.2 | `internal/store/task_store.go` | `tasks` 表迁移 + 任务 CRUD（入队 / 取 pending / 更新状态） |
| 6.3 | `internal/task/expand.go` | 把 site/province/category 语义参数展开成 URL 列表（从 `cmd/fetcher` 的 `buildURLs` 抽出，CLI 与 API 共用） |
| 6.4 | `internal/crawler/middleware/ratelimit.go` | 站点级限流器：跨并发任务错峰（泛化 `cmd/fetcher` 的 `nextFetch` 逻辑） |
| 6.5 | `internal/service/scheduler.go` | 常驻调度器：取 pending 任务 → worker pool 并发执行 → 回写状态 |
| 6.6 | `internal/service/service.go` | Service 入口：`Start` / `Stop` / `Status`，组装 store + scheduler + orchestrator |
| 6.7 | `internal/service/httpapi.go` | HTTP 路由：提交任务 / 查任务 / 查结果 / 查状态 |
| 6.8 | `config/config.go` + `config.yaml` | 配置结构 & 加载（端口、轮询间隔、并发数、去重 TTL 等） |
| 6.9 | `cmd/fetcherd/main.go` | 常驻服务入口（独立于一次性 CLI 的 `fetcher`） |

**任务模型**：

```go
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
    URL       string    // 目标 URL
    Fields    []string  // 语义字段名列表
    Status    TaskStatus
    Priority  int       // 越大越优先
    ResultID  int64     // 成功后关联 scrape_results.id
    ErrorMsg  string    // 失败原因
    CreatedAt time.Time
    UpdatedAt time.Time
}

// CrawlRequest 是 HTTP API 提交的语义化抓取请求，可展开成多个 Task
type CrawlRequest struct {
    Site     string   `json:"site"`           // cnhnb | roujiaosuo | all
    Province string   `json:"province"`       // 省份短名，空=不限
    AllProv  bool     `json:"all_provinces"`  // 遍历全国各省
    Category string   `json:"category"`       // 品种中文名（仅惠农网）
    Fields   []string `json:"fields"`         // 空则用站点默认字段
}
```

**tasks 表**：

```sql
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
CREATE INDEX IF NOT EXISTS idx_tasks_status  ON tasks(status);
CREATE INDEX IF NOT EXISTS idx_tasks_created ON tasks(created_at);
```

**HTTP API**（`net/http` 标准库即可）：

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/crawl` | 提交语义化抓取请求，展开成 N 个任务入队，返回任务 ID 列表 |
| POST | `/api/tasks` | 提交单个 URL 任务 |
| GET  | `/api/tasks` | 列出任务（`?status=pending&limit=` 过滤分页） |
| GET  | `/api/tasks/{id}` | 查询单个任务状态 |
| GET  | `/api/results` | 查询结果（`?url=` / `?domain=` / 分页） |
| GET  | `/api/status` | 服务状态（运行中任务数、队列长度、上次轮询时间） |

**Scheduler 关键行为**：

- **持久化任务队列**：`tasks` 表是唯一事实来源，重启后 pending 任务不丢
- **worker pool + 信号量**：最多同时执行 `MaxConcurrency` 个任务
- **站点级限流**：同一站点的并发请求错峰（复用 Orchestrator 抖动 + 跨任务限流器）
- **去重**：执行前用 `Store.IsDuplicate` 检查，`ResultTTL` 内已成功抓过则直接标记 done 跳过
- **结果必回写**：成功 → `status=done` + `result_id`；失败 → `status=failed` + `error_msg`；
  单任务异常不影响调度器整体运行

**配置示例**（`config.yaml`）：

```yaml
server:
  port: 8080
scheduler:
  poll_interval: 5s     # 轮询 pending 任务的间隔
  max_concurrency: 4    # 最大并发执行数
  result_ttl: 24h       # URL 去重有效期
store:
  path: fetcher.db
```

**阶段六完成标准**：启动 `fetcherd` 后，`POST /api/crawl` 提交任务 → Scheduler 自动抓取
→ 结果写入 SQLite 且可经 `GET /api/results` 查询、`GET /api/status` 查看运行状态。

### 阶段七：BrowserFetcher（SPA 页面）

**目标**：用 chromedp 实现 Headless 浏览器抓取，支持需要 JS 渲染的 SPA 页面。

**背景**：当前两个站点（惠农网、肉交所）都是服务端渲染，HTTP 直取即可。接入 SPA 站点后，
由 Extractor 声明 `FetcherBrowser`，Orchestrator 的 `selectFetcher` 会路由到 BrowserFetcher。
Orchestrator 已预留 `browserFetcher` 字段，接口占位就绪，本阶段已补上实现并接入。

**子任务拆解**（按实现顺序）：

| # | 文件 | 内容 |
|---|------|------|
| 7.1 | `go.mod` | 引入 `github.com/chromedp/chromedp` 依赖 |
| 7.2 | `internal/crawler/fetcher/browser.go` | `BrowserFetcher` 实现 `Fetcher` 接口：`Name()` 返回 "browser"；`Fetch` 用 chromedp 导航、等渲染完成、抓 `document.documentElement.outerHTML` 填入 `Page.RawHTML` |
| 7.3 | `internal/crawler/fetcher/browser.go` | 渲染完成判定：等待目标选择器出现 / 网络空闲 / 超时兜底（可配置） |
| 7.4 | `internal/crawler/fetcher/browser.go` | 浏览器实例生命周期：复用 Chrome（allocator context 持有），优雅关闭，避免每次抓取都冷启动 |
| 7.5 | `internal/crawler/orchestrator/orchestrator.go` + `cmd/fetcherd/main.go` | 组装注入：`orchestrator.New(httpF, browserF, pipe)`，`FetcherBrowser` 站点真正走浏览器 |
| 7.6 | `config/config.go` + `config.yaml` | Browser 配置：`headless` / `pool_size` / `default_timeout` / `wait_selector` |
| 7.7 | `internal/crawler/fetcher/browser_test.go` | 测试：headless Chrome 或 mock 验证渲染后 HTML 提取 + 等待超时分支 |

**关键设计**：

- **复用浏览器进程**：chromedp 的 allocator context 可复用同一个 Chrome 进程，多次抓取共享，避免每次冷启动的秒级开销
- **渲染完成判定三选一**：等目标选择器（最准）→ 等网络空闲（通用）→ 固定超时（兜底）
- **与 HTTPFetcher 同接口**：实现 `Fetcher` 接口即可，Orchestrator/Extractor 无需感知差异

**阶段七完成标准**：有一个 SPA 站点的 Extractor 声明 `FetcherBrowser`，`fetcherd` 抓该站时
经 BrowserFetcher 渲染后成功提取字段，结果入库。

**实现说明**：chromedp 自带的 ExecAllocator 依赖浏览器把 DevTools 地址打到 stdout，但 Edge 在
Windows 上不这么干（父进程秒退、不打印、也不写 DevToolsActivePort 文件），会报 `chrome failed
to start`。因此 BrowserFetcher 改为手动启动浏览器 + 轮询 `/json/version` 拿 WebSocket 地址 +
`chromedp.NewRemoteAllocator` 连接，Edge/Chrome 通用（已用 Edge 152 实测通过）。

---

## 测试覆盖

| 包 | 测试 | 说明 |
|----|------|------|
| `extractor/sites` | 惠农网、肉交所 | 真实页面 fixture 验证 |
| `orchestrator` | 4 个用例 | 成功/无匹配/非法URL/提取失败 |
| `store` | 结果 CRUD + 任务 CRUD | 保存/去重/更新/软删除/分页 + 任务生命周期/结果ID反查 |
| `service` | 18 个用例 | Scheduler 全生命周期 + HTTP API 端点 |
| `middleware` | 7 个用例 | 站点限流/并发错峰/预留累积/ctx 取消 |
| `config` | 3 个用例 | 默认值 / YAML 加载 / 部分覆盖 |
| `task` | 2 个用例 | 语义请求展开（省份/全国） |
| `fetcher` | 1 个用例 | BrowserFetcher 渲染后 HTML 提取（无浏览器则跳过） |

---

## 完成标准

✅ 已达成：自建 Service 层 + HTTP API + BrowserFetcher 完成后，本系统已是完整可部署、无需外部依赖的爬虫系统。

