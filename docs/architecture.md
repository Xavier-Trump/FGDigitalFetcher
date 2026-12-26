# FGDigitalFetcher — 架构文档

> 本文档描述当前**已实现**的系统架构、目录结构、核心契约与数据模型。设计演进差异及尚未落地的能力见末尾「规划中」。

## 0. 定位与设计目标

FGDigitalFetcher 是用 Go 编写的行情采集服务，面向惠农网与肉交所抓取公开价格，写入 SQLite，并通过 HTTP API 与本地看板对外提供任务提交与结果查询。

- **自建服务闭环**：内置 HTTP API 与常驻 `Scheduler`，不依赖外部调度服务
- **周期采集与历史**：持久化抓取计划，按周期生成任务，并保留每次成功采样的历史快照
- **语义字段解耦**：请求仅声明字段名（如 `price_list`、`avg_price`），选择器封装在各站 Extractor 内
- **模块化扩展**：核心层通过接口与注册表解耦，接入新站点无需修改编排主干
- **双抓取模式**：HTTP 直取（服务端渲染）与无头浏览器（SPA/JS 渲染，`chromedp` 驱动 Edge/Chrome）
- **自动重试与导出**：HTTP 瞬时失败按有界指数退避重试，历史与当前结果可导出为 CSV、JSON 或 JSONL
- **单机可控**：SQLite 单文件存储，按站点分配时隙并叠加单次抓取等待

## 1. 整体架构

```mermaid
flowchart TB
    subgraph CMD["入口"]
        cli["cmd/fetcher<br/>一次性 CLI / 导出"]
        daemon["cmd/fetcherd<br/>常驻服务"]
    end

    subgraph Service["Service 层"]
        api["HTTP API<br/>任务 / 结果 / 历史 / 定时计划 / 状态<br/>+ 数据看板 dashboard.html"]
        sc["Scheduler 常驻调度器<br/>轮询 tasks 与到期计划 → 入队 / 认领 → 并发执行 → 回写"]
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
        mid --> orch
    end

    subgraph Store["Store 持久化层"]
        sqlite[("SQLite<br/>tasks + scrape_results +<br/>schedules + scheduled_tasks + result_history")]
    end

    daemon --> api
    daemon --> sc
    api --> sqlite
    sc --> sqlite
    cli --> mid
    cli -->|--save / export| sqlite
    sc --> mid
```

CLI 展开请求后直接调用编排器（可选落库）；`fetcherd` 将任务写入 SQLite，由调度器完成去重、结果保存与状态回写。

## 2. 目录结构

```text
FGDigitalFetcher/                        # 项目根
├── cmd/
│   ├── fetcher/
│   │   ├── main.go                      # 一次性 CLI（--site/--province/--category/--search/--url）
│   │   └── export.go                    # 当前结果/历史导出（CSV、JSON、JSONL）
│   └── fetcherd/
│       └── main.go                      # 常驻服务入口（HTTP API + Scheduler）
├── config/
│   └── config.go                        # Config 结构、默认值与 YAML 加载
├── config.yaml                          # 配置示例
├── internal/
│   ├── service/
│   │   ├── service.go                   # Service 生命周期（装配 store、scheduler、orchestrator）
│   │   ├── scheduler.go                 # 常驻 Scheduler、executor 接口与进程累计计数
│   │   ├── httpapi.go                   # HTTP 路由与内嵌看板入口
│   │   ├── schedules.go                 # 定时计划 HTTP 处理器
│   │   └── dashboard.html               # 内嵌前端看板
│   ├── store/
│   │   ├── interface.go                 # Store 接口（结果、历史、任务、计划）
│   │   ├── sqlite.go                    # SQLiteStore（结果读写）
│   │   ├── export.go                   # SQLite 只读流式导出
│   │   ├── history.go                   # 成功结果历史查询
│   │   ├── schedules.go                 # 计划、到期派发与任务关联
│   │   ├── task_store.go                # SQLiteStore（任务读写）
│   │   └── migration.go                 # 表结构与索引
│   ├── crawler/
│   │   ├── orchestrator/
│   │   │   ├── orchestrator.go          # 单次抓取编排主流程
│   │   │   └── validate.go              # validateURL
│   │   ├── fetcher/
│   │   │   ├── interface.go             # Fetcher 接口与 FetchOptions
│   │   │   ├── http.go                  # HTTPFetcher
│   │   │   ├── browser.go               # BrowserFetcher（chromedp，Edge/Chrome）
│   │   │   ├── job_windows.go           # Windows Job Object 进程树清理
│   │   │   └── job_other.go             # 非 Windows 空实现
│   │   ├── extractor/
│   │   │   ├── interface.go             # Extractor 及可选能力接口
│   │   │   ├── registry.go              # Register / Match / All
│   │   │   ├── base.go                  # 共享辅助方法
│   │   │   └── sites/
│   │   │       ├── cnhnb/               # 惠农网（元/斤）
│   │   │       └── roujiaosuo/          # 肉交所（元/吨）
│   │   ├── pipeline/                    # 5 步清洗管线
│   │   └── middleware/
│   │       └── ratelimit.go             # 站点级限流器
│   ├── task/
│   │   └── expand.go                    # 语义请求展开（CLI 与 API 共用）
│   ├── geo/
│   │   └── provinces.go                 # 省份别名归一化
│   └── model/
│       ├── page.go                      # Page
│       ├── result.go                    # ScrapeResult / FieldResult / FieldError / ResultMeta
│       ├── schedule.go                  # Schedule / 触发与下次运行时间
│       └── task.go                      # Task / TaskStatus / CrawlRequest
├── docs/
│   ├── architecture.md                  # 本文档
│   └── dev-plan.md                      # 开发计划
└── LICENSE
```

## 3. 核心契约与配置

- [Extractor](../internal/crawler/extractor/interface.go) 负责 URL 匹配、抓取模式选择、基础间隔声明、可选认证与字段抽取。`SiteNamer`、`ProvinceURLBuilder`、`CategoryURLBuilder` 为按需扩展接口。
- [HTTPFetcher](../internal/crawler/fetcher/http.go) 支持请求头、Cookie 与单次超时。默认总超时 30 秒（含重试与退避），响应体上限 10 MiB。对临时网络错误及 HTTP 408/429/500/502/503/504 按最多 `max_retries` 次、以 `retry_base_delay` 为起点的指数退避重试，并取计算退避与 `Retry-After` 的较大值。单次退避超过 30 秒即停止重试；`max_retries: 0` 禁用重试。
- [BrowserFetcher](../internal/crawler/fetcher/browser.go) 拉起本机 Edge 或 Chrome，从 `/json/version` 获取 DevTools WebSocket 地址。Windows 通过 Job Object 回收进程树。内部以互斥锁串行执行，等待指定选择器可见，未配置时等待 `body` 就绪。请求级选项中仅超时参数生效。
- [默认管线](../internal/crawler/pipeline/pipeline.go) 执行清洗、内容校验、字段校验、类型转换与归一化。内容校验会标记非空但不足 100 字节的 HTML，关键词过滤需显式配置规则。
- [Store](../internal/store/interface.go) 统一结果、历史、任务与定时计划的存储接口，[调度器](../internal/service/scheduler.go) 通过单方法执行器接口调用编排器。
- [配置](../config/config.go) 按内置默认值、[YAML 配置](../config.yaml)、[fetcherd](../cmd/fetcherd/main.go) 显式参数依次覆盖。HTTP 重试由 `server.max_retries`（默认 2）和 `server.retry_base_delay`（默认 2 秒）控制，两者均不得为负。浏览器配置项包括 `headless`、`exec_path`、`wait_selector` 与 `timeout`。

## 4. 数据模型

[CrawlRequest](../internal/model/task.go) 按目标 URL 拆分为任务。两站均支持 `category`，肉交所支持关键词回退。指定品种查询全国时可省略省份，使用默认品种时需传省份或 `all_provinces: true`。展开结果为空时返回 HTTP 400。

[ScrapeResult](../internal/model/result.go) 包含字段集合、元信息与字段级错误。每个 URL 对应一条稳定的当前记录 `scrape_results`，任务的 `result_id` 指向该记录，后续抓取会更新记录内容；每次成功采样另追加一条 `result_history`，可选关联产生它的任务。读取时的 `Timestamp` 取最新历史记录的 `captured_ns`，旧数据没有历史记录时回退到 `updated_at`，不回填臆造的历史。

定时计划保存一份扁平抓取请求，以及且仅一种触发方式：Go duration 格式的 `every` 且不小于 1 秒（首次为 `now+every`），或按服务器本地时间每日执行的 `daily_at`（`HH:MM`）。计划到期后拆成普通抓取任务，并通过 `scheduled_tasks` 保留任务与计划、计划时隙的关联。

## 5. 关键流程

### 5.1 Orchestrator.Execute（单次抓取）

```text
validateURL → Match Extractor → 站点限流（含抖动）→ 认证（如需）
→ 选择 Fetcher → 抓取 → Extract 提取 → Pipeline 清洗 → 组装 ScrapeResult
```

调用方须同时检查返回的 `error` 与 `result.Errors`。校验、路由、等待、认证、抓取失败返回 `error`，提取与管线错误记录在结果中。

### 5.2 Scheduler.Run（常驻调度）

1. 启动时将中断的 `running` 任务重置为 `pending`，随后立即轮询并按配置间隔与优先级认领任务。
2. 占用并发槽位与 URL 执行权后再置为 `running`。同一调度器内同 URL 的其余任务保持 `pending`，留待后续轮询。
3. 每次轮询同时检查到期且未暂停的计划。错过的多个时隙合并为一次执行；若该计划已有待处理或运行中的任务则跳过重叠的执行。应执行的计划在一个事务内创建任务与 `scheduled_tasks`，并推进 `next_run`。
4. 临时任务仅当存在有效期内的可见成功结果且覆盖全部请求字段时复用；周期采样绕过 URL TTL，确保每次到期采样都实际抓取。临时任务缓存命中不追写历史。
5. 抓取后先校验结果。成功时，当前结果、历史快照与任务完成状态在同一事务内写入；周期采样与新抓取均须拿到有效 `result_id` 才置为 `done`。执行、校验、保存或结果查询失败时置为 `failed`。

CLI 批量抓取间隔固定为 2 秒，服务使用 `scheduler.site_interval`，编排器另加随机等待。

调度器在内存中维护本进程累计任务计数：实际抓取完成计入 `fetched`，临时任务命中缓存计入 `cached`，失败计入 `failed`。计数不写入 SQLite，进程重启后归零；`GET /api/status` 以 `totals {fetched,cached,failed}` 返回。

```mermaid
sequenceDiagram
    participant API as HTTP API
    participant SCH as Scheduler
    participant DB as SQLite
    participant ORC as Orchestrator
    participant SITE as Target site

    API->>DB: POST /api/schedules 保存计划与 next_run
    loop 调度轮询
        SCH->>DB: 查询到期且未暂停的计划
        DB-->>SCH: 到期计划
        SCH->>DB: 事务内合并错过的时段并推进 next_run
        alt 上一轮仍有待执行或运行中的任务
            DB-->>SCH: 提交本轮进度，跳过入队
        else 可以采集
            SCH->>DB: 写入 tasks 和 scheduled_tasks，提交事务
            DB-->>SCH: pending 任务（周期采样标记）
            SCH->>ORC: Execute(url, fields)
            ORC->>SITE: 抓取
            SITE-->>ORC: 页面
            ORC-->>SCH: ScrapeResult
            SCH->>DB: 事务：更新 scrape_results + 追加 result_history + 完成任务
            DB-->>SCH: commit
        end
    end
    Note over SCH,DB: 周期采样绕过 URL TTL；临时任务缓存命中不新增历史
```

### 5.3 HTTP API

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/crawl` | 语义化请求展开并批量入队 |
| POST | `/api/tasks` | 提交单个 URL 任务 |
| GET | `/api/tasks` | 查询任务列表（`?status=&limit=`，默认状态为 `pending`） |
| GET | `/api/tasks/{id}` | 查询单个任务状态 |
| POST | `/api/tasks/{id}/retry` | 仅将 `failed` 任务按原 ID 重新置为 `pending`；返回 `202 {"task_id": id}`，任务不存在返回 404，非失败状态返回 409 |
| GET | `/api/results` | 查询结果（`?url=` 查单条，或用 `offset` 和 `limit` 分页，默认 0 与 20） |
| GET | `/api/history` | 查询成功抓取历史；可选 `url`、`from`、`until`（RFC3339，区间为 `[from, until)`），按 `offset` 和 `limit` 分页 |
| POST | `/api/schedules` | 用扁平抓取请求和唯一触发字段 `every` 或 `daily_at` 创建计划 |
| GET | `/api/schedules` | 列出定时计划 |
| PATCH | `/api/schedules/{id}` | 以 `{"paused": bool}` 暂停或恢复计划 |
| DELETE | `/api/schedules/{id}` | 删除计划，停止未来派发；已入队的待处理任务不受影响 |
| GET | `/api/sites` | 返回站点、品种与省份列表 |
| GET | `/api/status` | 返回运行中任务数、上次轮询时间与错误，以及本进程累计 `totals {fetched,cached,failed}` |
| GET | `/` | 返回内嵌数据看板页面 |

调度器为每个完成或失败的任务记录结构化日志，包含任务 ID、计划 ID、缓存命中、失败标记与耗时。

### 5.4 数据导出

`fetcher export` 通过单个只读查询逐行读取 SQLite 数据，兼容缺少历史表的旧库，默认输出各 URL 的当前结果，指定 `--history` 后改为导出成功历史，并可按精确 `--url` 与 `--site cnhnb|roujiaosuo|all` 筛选。`--from` 与 `--until` 使用 RFC3339、区间为 `[from, until)`，且只能与 `--history` 一起使用。

输出格式由 `--format csv|json|jsonl` 选择（默认 JSON），默认写入标准输出；`--output` 写文件时使用同目录临时文件后重命名，并拒绝覆盖输入数据库。CSV 将 `price_list`/`item_list` 展开为行，JSON 与 JSONL 输出完整 `ScrapeResult`。

惠农网的 `date` 优先读取行情列表中首个有效的 `collectDate`，将 Unix 毫秒时间戳转换为北京时间。来源日期缺失或无效时回退到服务器当天日期。`Timestamp` 记录采集流程完成时刻。

## 6. SQLite 持久化

[建表及索引](../internal/store/migration.go) 定义 `tasks`、`scrape_results`，并以增量迁移增加 `schedules`、`scheduled_tasks` 与 `result_history`。旧数据库只新增表，不伪造历史或计划记录。[SQLiteStore](../internal/store/sqlite.go) 启用 WAL 模式，写锁等待超时为 5 秒，字段、元信息与错误序列化为 JSON。

`scrape_results` 按 URL 保持一条稳定当前记录。再次保存保留原 `id` 与创建时间、清除软删除标记并刷新 `updated_at`；TTL 据此计算，列表按 `updated_at DESC, id DESC` 排序。没有字段错误且至少提取到一个字段的结果视为成功，会更新当前记录并向 `result_history` 追加带 `captured_ns` 的快照。历史行允许空的 `task_id`，因此 CLI、API 与任务之外的写入也可记录成功结果。调度任务的当前结果更新、历史追加与任务完成回写在同一个事务中提交。

```mermaid
erDiagram
    schedules |o--o{ scheduled_tasks : "计划与时隙"
    tasks ||--o| scheduled_tasks : "任务关联"
    scrape_results |o--o{ tasks : "result_id"
    tasks |o--o| result_history : "可选 task_id"
    scrape_results ||--o{ result_history : "同一 URL"
```

图中的关系表达逻辑归属，SQLite 表不声明外键约束；`tasks.result_id` 与 `result_history.task_id` 都可以为空。当前结果与历史的对应以 URL 关联，历史不会覆写稳定的当前结果行。

## 7. 关键设计决策

| 决策 | 原因 |
|------|------|
| 请求仅传字段名 | 页面改版仅修改 Extractor，保持 API 契约稳定 |
| 注册表与 `init()` 自注册 | 新增站点可复用核心编排与路由 |
| 可选能力接口 | 按需声明站点、省份、品种能力，驱动层通过类型断言探测 |
| Scheduler 依赖执行器接口 | 隔离调度与抓取执行，便于单测注入假实现 |
| HTTP 重试有次数与单次等待上限 | 吸收临时故障，同时限制单任务阻塞和重试风暴 |
| 计划与任务通过关联表解耦 | 计划定义可长期保留，实际执行仍复用统一任务队列与并发控制 |
| 成功结果与历史同事务写入 | 避免当前值、历史快照和任务完成状态彼此不一致 |
| 周期采样绕过 TTL | 明确区分固定频率观测与临时查询的缓存复用 |
| 导出通过临时文件生成后再重命名目标 | 复用当前结果/历史语义，避免半写文件或误覆盖输入数据库 |
| 手动启动浏览器与 Job Object | 处理 Windows 下的 Edge 驱动兼容问题，精准回收进程树 |
| `tasks` 表作为单一事实源 | 进程重启后待处理任务可恢复，中断任务可重新执行 |
| 内容校验后置到 Pipeline | 抓取前检查 URL 格式，抓取后检查响应内容质量 |

## 8. 扩展新站点

1. 在 `internal/crawler/extractor/sites/` 下新建子包（如 `sites/your_site/`）。
2. 实现 `Extractor`。如需按省或品种生成 URL，实现 `ProvinceURLBuilder` 或 `CategoryURLBuilder`。
3. 在 `init()` 中调用 `extractor.Register(&YourExtractor{})`。
4. 在 `cmd/fetcher` 与 `cmd/fetcherd` 中分别添加该子包的空导入。
5. 在 `testdata/` 补充真实页面样本并编写解析测试。

## 9. 依赖说明

```text
github.com/PuerkitoBio/goquery   # HTML 选择器解析
github.com/chromedp/chromedp     # 无头浏览器驱动
golang.org/x/sys                 # Windows Job Object 进程树管理
gopkg.in/yaml.v3                 # YAML 配置解析
modernc.org/sqlite               # 纯 Go SQLite 驱动
```

## 10. 规划中

- **两级抓取（列表 → 详情）** 规划通过 `ListExtractor` 实现，当前两站均在列表页直接产出数据。
- **扩展中间件** 包括代理池等，当前仅有站点级 `RateLimiter`；HTTP 重试位于 `HTTPFetcher`，结果缓存由调度器处理。
- **BrowserFetcher 并发池** 将用于多 SPA 并发抓取，当前为单浏览器上下文加互斥锁串行执行。
- **真实 SPA 站点接入与验收** 尚待完成。BrowserFetcher 框架与驱动测试已就绪，仍需真实 SPA 站点做端到端验证。
