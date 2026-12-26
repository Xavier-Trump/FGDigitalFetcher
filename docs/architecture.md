# FGDigitalFetcher — 架构文档

> 简体中文 | [English](architecture.en.md)
>
> 本文档说明 FGDigitalFetcher 的系统架构、目录结构、核心契约、数据模型与运行边界，涵盖从 v1.2 分页遍历到 v2.0 单调度中心、多 worker 的实现。后续演进见[规划中](#10-规划中)。

## 0. 定位与设计目标

FGDigitalFetcher 是基于 Go 的公开数据采集服务，从惠农网、肉交所与动态练习页提取结构化数据。默认以单进程运行，也可由一个调度中心向多个 worker 分派页面抓取任务。

- **单机模式**下，`fetcherd` 负责调度、HTTP 与浏览器抓取、SQLite 持久化，并提供 HTTP API 与本地看板。
- **分布式模式**下，`fetcherd --distributed` 负责调度、提取、归档与 SQLite 写入。多个 `fetcherd worker` 进程分别执行 HTTP 抓取或浏览器渲染。
- **有界列表遍历**按起始 URL 限制肉交所的列表页数和详情条数。服务将进度写入 `task_options`，重启后从最近的断点继续。
- **语义字段**让调用方按字段名请求数据。各站点的 Extractor 封装选择器与站点能力。
- **两种抓取方式**分别处理不同页面。服务端渲染页面使用 `net/http`，动态页面使用本机 Edge 或 Chrome，等待选择器随请求传入。
- **周期采集与运维**支持定时计划、成功历史、失败任务重新入队、当前结果与历史导出、压缩归档、离线回放和站点健康监测。
- **资源控制**包括站点限流、有界重试、浏览器实例内串行抓取以及调度中心管理的页面租约。

**各版本能力与限制**

| 版本 | 已落地能力 | 主要约束 |
|------|------------|----------|
| v1.2 | 肉交所多页列表与详情合并，`task_options.checkpoint` 保存服务任务断点 | 仅肉交所 `/mall/search.php`，每项上限 100 |
| v1.3 | 接入 [动态练习页](https://quotes.toscrape.com/scroll)，每次抓取使用独立标签页和请求指定的等待选择器 | 每个浏览器实例同时抓取一页，只提取首批渲染内容 |
| v1.4 | 可选 gzip JSON 页面归档、按期清理与 `fetcher replay` 离线回放 | 归档文件不进入 SQLite，回放不访问网络或数据库 |
| v1.5 | `GET /api/status` 返回站点采集质量、计数与异常告警，供看板展示 | 健康数据仅保存在当前进程内存 |
| v2.0 | 多个 HTTP 或浏览器 worker，支持 Bearer 鉴权、页面租约、心跳续租、超时重派与拒收迟到结果 | 单调度中心独占 SQLite 写入与归档目录，尚无自动选主机制 |

## 1. 整体架构

```mermaid
flowchart TB
    subgraph Entry["进程入口"]
        cli["cmd/fetcher<br/>一次性 CLI / export / replay"]
        standalone["cmd/fetcherd<br/>默认单机服务"]
        coordinator["cmd/fetcherd --distributed<br/>调度中心"]
        worker["cmd/fetcherd worker<br/>独立抓取节点"]
    end

    subgraph Service["Service 层"]
        api["HTTP API + 看板<br/>公开 /api/ 与内部 /internal/worker/"]
        scheduler["Scheduler<br/>任务 / 计划 / 并发 / 限流"]
        cluster["Cluster<br/>worker 表与内存页面租约"]
    end

    subgraph Crawler["Crawler 层"]
        orch["Orchestrator<br/>单页或肉交所列表→详情遍历"]
        subgraph Fetch["抓取适配"]
            localFetch["本地 HTTP / Browser Fetcher"]
            remoteFetch["Remote Fetcher 代理"]
            workerFetch["worker 本地 HTTP / 可选 Browser Fetcher"]
        end
        extract["ExtractorRegistry<br/>路由 / 选择器 / 可选遍历能力"]
        pipe["Pipeline<br/>清洗 → 内容校验 → 字段校验 → 转换 → 归一化"]
        orch -->|单机模式| localFetch
        orch -->|调度中心模式| remoteFetch
        orch --> extract
        orch --> pipe
    end

    subgraph Store["持久化与文件"]
        sqlite[("SQLite<br/>tasks + task_options + schedules +<br/>scrape_results + history")]
        archive[("归档目录<br/>每页一个 gzip JSON 文件")]
    end

    cli --> orch
    cli -->|export| sqlite
    standalone --> api
    standalone --> scheduler
    coordinator --> api
    coordinator --> scheduler
    scheduler --> orch
    scheduler --> sqlite
    api --> sqlite
    orch -->|启用归档时| archive
    remoteFetch -->|登记待抓页面| cluster
    cluster -->|交付页面或取消| remoteFetch
    worker -->|POST /internal/worker/*<br/>Bearer FG_WORKER_TOKEN| cluster
    cluster -->|任务与状态| worker
    worker --> workerFetch
```

单机模式下，`fetcherd` 直接装配本地 HTTP 和浏览器抓取器、SQLite 与 Scheduler。分布式模式下，调度中心通过 Remote Fetcher 向 worker 分派页面抓取任务。API、调度、编排、提取、清洗、归档与历史写入仍由调度中心负责。

调度中心随租约下发 URL、抓取类型、等待选择器、超时与重试参数。worker 回传页面或错误。调度中心只接受当前租约的首次有效回传，拒绝迟到或重复的结果。

## 2. 目录结构

```text
FGDigitalFetcher/                        # 项目根
├── cmd/
│   ├── fetcher/
│   │   ├── main.go                      # 一次性 CLI、遍历参数、可选 --archive-dir
│   │   ├── export.go                    # 当前结果/历史导出（CSV、JSON、JSONL）
│   │   └── replay.go                    # 读取单页归档并离线回放为 JSON
│   └── fetcherd/
│       ├── main.go                      # 单机/调度中心入口与归档清理
│       └── worker.go                    # worker 参数、令牌读取与启动
├── config/
│   └── config.go                        # Config、默认值、YAML 加载与校验
├── config.yaml                          # 配置示例
├── internal/
│   ├── service/
│   │   ├── service.go                   # Service 组装、生命周期与集群路由接入
│   │   ├── scheduler.go                 # 调度、执行、缓存复用与任务计数
│   │   ├── httpapi.go                   # 公开 /api/ 路由与看板入口
│   │   ├── schedules.go                 # 定时计划 HTTP 处理器
│   │   ├── health.go                    # 站点质量统计、同比基线与告警
│   │   ├── cluster.go                   # 内部路由、Bearer 校验、worker 状态与页面租约
│   │   ├── worker.go                    # worker 认领、心跳、抓取与回传循环
│   │   └── dashboard.html               # 内嵌数据看板
│   ├── store/
│   │   ├── interface.go                 # Store 接口
│   │   ├── sqlite.go                    # SQLiteStore 结果读写
│   │   ├── export.go                    # 只读流式导出
│   │   ├── history.go                   # 成功历史查询
│   │   ├── schedules.go                 # 计划、到期派发与任务关联
│   │   ├── task_store.go                # 任务状态、事务提交与中断恢复
│   │   ├── checkpoint.go                # task_options 断点加载与保存
│   │   ├── archive.go                   # gzip JSON 归档、校验、解压与清理
│   │   └── migration.go                 # 表结构与索引
│   ├── crawler/
│   │   ├── orchestrator/
│   │   │   ├── orchestrator.go          # 单页抓取、归档与离线 Replay
│   │   │   ├── traversal.go             # 肉交所列表分页、详情合并与断点推进
│   │   │   └── validate.go              # URL 校验
│   │   ├── fetcher/
│   │   │   ├── interface.go             # Fetcher、FetchOptions 与 WaitSelector
│   │   │   ├── http.go                  # HTTPFetcher 与有界重试
│   │   │   ├── browser.go               # chromedp、独立标签页与按实例串行信号量
│   │   │   ├── job_windows.go           # Windows Job Object 进程树管理
│   │   │   └── job_other.go             # 非 Windows 兜底实现
│   │   ├── extractor/
│   │   │   ├── interface.go             # Extractor 与可选能力接口
│   │   │   ├── registry.go              # Register / Match / All
│   │   │   ├── base.go                  # 共享辅助方法
│   │   │   ├── quotes.go                # 动态练习页、浏览器选择与字段提取
│   │   │   └── sites/
│   │   │       ├── cnhnb/               # 惠农网（元/斤）
│   │   │       └── roujiaosuo/          # 肉交所列表、分页与详情
│   │   ├── pipeline/                    # 5 步清洗校验管线
│   │   └── middleware/
│   │       └── ratelimit.go             # 站点级限流
│   ├── task/
│   │   └── expand.go                    # 语义请求展开与默认字段
│   ├── geo/
│   │   └── provinces.go                 # 省份别名归一化
│   └── model/
│       ├── page.go                      # Page
│       ├── result.go                    # ScrapeResult / FieldResult / ResultMeta
│       ├── schedule.go                  # Schedule 与触发时间
│       ├── task.go                      # Task / TaskStatus / CrawlRequest
│       └── traversal.go                 # Traversal 上限与适用性校验
├── docs/
│   ├── architecture.md                  # 本文档
│   ├── architecture.en.md               # 英文架构文档
│   ├── dev-plan.md                      # 开发计划
│   └── dev-plan.en.md                   # 英文开发计划
└── LICENSE
```

## 3. 核心契约与配置

- [Traversal](../internal/model/traversal.go) 通过 `max_pages` 与 `max_details` 限制列表页数和详情条数，两者均取 0–100。`max_pages > 1` 或 `max_details > 0` 时启用遍历，仅支持肉交所 `/mall/search.php`，请求字段须含 `item_list`。每个起始 URL 最多抓取 `max(max_pages, 1)` 页列表和 `max_details` 条详情。商品链接去重后，若本页无新增、下一页重复或已到末页，即停止翻页。
- [Extractor](../internal/crawler/extractor/interface.go) 负责 URL 匹配、Fetcher 选择、基础间隔、可选认证、字段抽取与按需能力。`SiteNamer`、`ProvinceURLBuilder`、`CategoryURLBuilder` 供语义展开与站点查询使用。动态等待选择器由 Extractor 提供，再随单次请求传入浏览器。
- [Orchestrator](../internal/crawler/orchestrator/orchestrator.go) 对普通 URL 执行单页流程。启用遍历后，[遍历编排](../internal/crawler/orchestrator/traversal.go)使用 `NextPage` 与 `DetailURL` 生成目标链接。列表页与详情页共用 URL 校验、站点限流、抓取、归档、提取与清洗流程。
- [HTTPFetcher](../internal/crawler/fetcher/http.go) 支持请求头、Cookie 与单次超时。默认总超时 30 秒（含重试与退避），响应体上限 10 MiB。对临时网络错误及 HTTP 408/429/500/502/503/504 按最多 `max_retries` 次、以 `retry_base_delay` 为起点的指数退避重试，并取计算退避与 `Retry-After` 的较大值。单次退避超过 30 秒即停止重试。
- [BrowserFetcher](../internal/crawler/fetcher/browser.go) 启动本机 Edge 或 Chrome，通过 `/json/version` 获取 DevTools WebSocket 地址。每次抓取新建标签页，优先等待请求指定的选择器可见，其次使用配置中的选择器。两者均未指定时，等待 `body` 就绪。取消抓取只关闭当前标签页。每个实例通过单槽信号量串行抓取，Windows 通过 Job Object 回收进程树。
- [Pipeline](../internal/crawler/pipeline/pipeline.go) 顺序执行清洗、内容校验、字段校验、类型转换与归一化。内容校验会标记非空但不足 100 字节的 HTML，关键词过滤需显式配置规则。
- [Store](../internal/store/interface.go) 统一结果、历史、任务、计划与遍历断点读写。[Scheduler](../internal/service/scheduler.go) 通过执行器接口调用 Orchestrator。服务任务启用 Traversal 时，调度器注入当前任务 ID、断点存储与跨页限流器。
- [任务选项与断点](../internal/store/checkpoint.go) 仅用于遍历任务。每完成一页列表或一条详情，服务就将 JSON 断点写入 `task_options`。成功提交时，清除断点、更新当前结果、追加历史与标记 `done` 在同一事务中完成。失败或中断时保留最近断点。
- [归档](../internal/store/archive.go) 由 Orchestrator 在页面抓取成功、字段提取之前调用。每个页面写成独立 `.json.gz`，记录版本、抓取时间、URL、状态码、Content-Type 与原始 HTML，不保存响应头、Cookie 或重试元信息。写入使用同目录临时文件、同步和重命名。
- [健康统计](../internal/service/health.go) 在 Scheduler 内按站点累计实际执行的成败、连续失败、字段检查/缺失、平均耗时、最近数量与告警。TTL 缓存命中不计作新采样。数据只在当前进程内有效。
- [Cluster](../internal/service/cluster.go) 在内存中记录 worker 心跳、忙碌状态、浏览器能力与页面租约。[worker 客户端](../internal/service/worker.go)每次认领一页，内部请求使用 `Authorization: Bearer <FG_WORKER_TOKEN>`。
- [配置](../config/config.go) 按内置默认值、YAML 配置与显式命令行参数依次覆盖。HTTP 重试由 `server.max_retries`（默认 2）和 `server.retry_base_delay`（默认 2 秒）控制。`store.archive_dir` 默认为空（禁用），`store.archive_retention` 为 0 表示永久保留。分布式模式只通过命令行参数 `--distributed` 开启。调度中心与 worker 都从环境变量 `FG_WORKER_TOKEN` 读取令牌，命令行不提供令牌参数。

页面租约固定为 15 秒，worker 在抓取与回传期间约每 5 秒续租一次。`fetcherd worker` 接收 `--coordinator`、`--name` 和可选的 `--browser`。节点名称长 1–64 个字符，首字符须为 ASCII 字母或数字，其余字符还可使用点、下划线与连字符。

## 4. 数据模型

[CrawlRequest](../internal/model/task.go) 是“站点 / 省份 / 品种或关键词”的语义请求，并可携带 `max_pages` 与 `max_details`。任务展开器为每个目标 URL 创建一个 [Task](../internal/model/task.go)。两站行情支持 `category`，肉交所支持关键词回退。指定品种查询全国时可省略省份，默认品种需传省份或 `all_provinces: true`。展开结果为空时公开 API 返回 HTTP 400。肉交所遍历在任务入队时写入 `task_options(max_pages, max_details)`，`checkpoint` 初始为空，由调度执行阶段维护。

[ScrapeResult](../internal/model/result.go) 包含字段集合、元信息与字段级错误。`ResultMeta` 额外记录 `PagesFetched`、`DetailsFetched`、抓取类型、耗时与重试次数。每个 URL 对应一条稳定的当前记录 `scrape_results`，任务的 `result_id` 指向该记录。每次成功采样追加一条 `result_history`。

每个定时计划保存一份扁平抓取请求，触发方式二选一。`every` 指定至少 1 秒的 Go 时长，`daily_at` 指定服务器本地时间（`HH:MM`）。计划到期后展开为普通任务，`scheduled_tasks` 记录任务所属的计划和时隙。

归档是 SQLite 之外的独立文件，版本 1 的逻辑结构为 `{version, captured_at, page: {url, status_code, content_type, raw_html}}`。归档不反写任务或历史，也没有数据库关联列。可通过文件本身和提取器路由离线重放。

健康指标、worker 状态与页面租约保存在调度中心内存中。重启后，SQLite 恢复任务与遍历断点，worker 需重新认领页面。

## 5. 关键流程

### 5.1 Orchestrator.Execute（单次抓取）

普通页面流程如下。

```text
validateURL → Match Extractor → 站点限流（含抖动）→ 认证（如需）
→ 选择 Fetcher → 抓取 → 可选归档 → Extract → Pipeline → 组装 ScrapeResult
```

启用 Traversal 时，肉交所搜索 URL 进入列表→详情流程。

1. 从 `task_options.checkpoint` 读取已抓页数、已收集条目与下一列表 URL。无断点则把起始 URL 作为第一页。
2. 逐页抓取列表，提取 `item_list`、`pages` 与当前页信息，规范化并去重商品详情链接。
3. 每完成一页列表就保存断点，并根据当前页和站内总页数计算下一页。遇到重复页、本页无新增条目或达到 `max_pages` 时停止翻页。
4. 依次抓取尚无 `detail` 的条目，直到成功详情数达到 `max_details`。每完成一个详情再次保存断点。
5. 将详情合并到对应列表条目的 `detail`，返回包含合并后 `item_list` 的 `ScrapeResult`。服务任务成功提交时清空断点，CLI 不注入断点存储，只在单次调用内完成遍历。

[动态练习页](https://quotes.toscrape.com/scroll)的 URL 可带尾斜杠。专用 Extractor 通过 `FetchOptions.WaitSelector` 将 `.quotes .quote .text` 传给本地或远端 `BrowserFetcher`，选择器可见后即可提取首批名言。

调用方须同时检查返回的 `error` 与 `result.Errors`。校验、路由、限流、认证、抓取或归档失败返回错误，提取与管线问题记录在结果中。

### 5.2 Scheduler.Run（常驻调度）

1. 启动时，将中断的 `running` 任务恢复为 `pending`。遍历任务从最近保存的列表页或详情断点继续。
2. 每次轮询派发到期计划，并按优先级认领任务。调度器先占用并发槽位和 URL 执行权，再将任务置为 `running`。同一 URL 的其他任务排队等待。
3. 将错过的多个时隙合并为一次执行。计划已有待处理或运行中任务时，跳过本轮派发。新增任务、写入 `scheduled_tasks` 和 `task_options`、推进 `next_run` 在同一事务内完成。
4. 临时单页任务可复用有效期内、覆盖全部请求字段的成功结果，并关联原 `result_id`。周期任务与遍历任务绕过 TTL，重新抓取页面。
5. 启用 Traversal 时，调度器向上下文注入任务上限、SQLite 断点适配器与跨页站点限流器。每个列表页和详情页都受站点间隔约束。
6. 结果校验通过后，当前结果、历史快照、任务完成与断点清除在同一事务提交。有效周期采样和首次抓取都必须取得真实 `result_id`。执行、校验、保存或结果查询失败则把任务置为 `failed`，保留最近断点供重试。

CLI 批量抓取间隔固定为 2 秒，服务使用 `scheduler.site_interval`，编排器另加随机等待。调度器在进程内累计 `fetched`、`cached`、`failed`，不写入 SQLite，重启后计数归零。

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
        SCH->>DB: 在事务内推进下次执行时间并检查未完成任务
        alt 上一轮仍有待执行或运行中的任务
            DB-->>SCH: 提交新执行时间，跳过本轮入队
        else 可以采集
            SCH->>DB: 写入任务、计划关联与可选遍历上限，提交事务
        end
        opt 成功认领待执行的周期任务
            SCH->>DB: 将 pending 任务置为 running
            SCH->>ORC: Execute(ctx, url, fields)
            loop 单页或遍历中的每一页
                ORC->>SITE: 抓取当前页
                SITE-->>ORC: 页面
                opt 启用遍历
                    ORC->>DB: 处理完列表页或详情页后保存 task_options.checkpoint
                end
            end
            ORC-->>SCH: ScrapeResult
            SCH->>DB: 事务写当前结果、历史、done 并清除断点
            DB-->>SCH: commit
        end
    end
    Note over SCH,DB: 周期采样与遍历绕过 TTL，临时缓存命中不新增历史
```

调度器为每个完成或失败的任务记录结构化日志，包含任务 ID、计划 ID、缓存命中、失败标记与耗时。

### 5.3 HTTP API

下表列出看板入口和公开 API。内部 `/internal/worker/*` 路由与鉴权见第 5.7 节。

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/crawl` | 语义化请求展开并批量入队，可带 `max_pages` 与 `max_details` |
| POST | `/api/tasks` | 提交单个 URL 任务，可带遍历上限 |
| GET | `/api/tasks` | 查询任务列表（`?status=&limit=`，默认状态为 `pending`） |
| GET | `/api/tasks/{id}` | 查询单个任务状态与遍历上限 |
| POST | `/api/tasks/{id}/retry` | 将 `failed` 任务按原 ID 重新置为 `pending`。成功返回 HTTP 202 和整数 `task_id`，例如 `{"task_id":42}`。ID 无效返回 400，任务不存在返回 404，状态冲突返回 409 |
| GET | `/api/results` | 查询结果（`?url=` 查单条，或用 `offset` 和 `limit` 分页，默认 0 与 20） |
| GET | `/api/history` | 查询成功抓取历史，可选 `url`、`from`、`until`（RFC3339，区间为 `[from, until)`），按 `offset` 和 `limit` 分页 |
| POST | `/api/schedules` | 用扁平抓取请求和唯一触发字段 `every` 或 `daily_at` 创建计划 |
| GET | `/api/schedules` | 列出定时计划 |
| PATCH | `/api/schedules/{id}` | 用 `{"paused":true}` 暂停计划，用 `{"paused":false}` 恢复计划 |
| DELETE | `/api/schedules/{id}` | 删除计划，停止未来派发。已入队的待处理任务不受影响 |
| GET | `/api/sites` | 返回带站点名称、品种与省份的语义站点列表 |
| GET | `/api/status` | 返回活动任务、轮询状态、进程计数、站点健康。调度中心模式另含 `cluster` 状态 |
| GET | `/` | 返回内嵌数据看板页面 |

`/api/status` 的 `totals` 记录进程内累计的 `fetched`、`cached` 和 `failed`，`site_health` 按站点列出健康指标。调度中心另返回 `cluster`，包含 `waiting`、`leased`、`reassigned` 以及各 worker 的在线状态、忙碌状态、抓取能力、完成数和最后心跳时间。

### 5.4 数据导出

`fetcher export` 以只读方式流式查询 SQLite，默认读取 `fetcher.db` 中每个 URL 的当前结果，兼容缺少历史表的旧库。用 `--db` 指定其他数据库，`--history` 导出成功历史，`--url` 精确匹配 URL，`--site cnhnb|roujiaosuo|all` 筛选站点。`--from` 与 `--until` 仅用于历史导出，按 RFC3339 表示半开区间 `[from, until)`。

输出格式由 `--format csv|json|jsonl` 选择（默认 JSON），默认写入标准输出。`--output` 使用同目录临时文件后重命名，并拒绝覆盖输入数据库。CSV 将 `price_list`/`item_list` 展开为行，JSON 与 JSONL 输出完整 `ScrapeResult`。

`fetcher replay --file <archive> [--fields a,b]` 校验单页 gzip JSON 归档，按 URL 匹配当前 Extractor，执行提取与清洗，并向标准输出写入 `ScrapeResult` JSON。省略 `--fields` 时使用该 URL 的默认字段。字段错误、字段缺失或归档格式不受支持时，命令以非零状态退出。回放仅读取本地归档，每次处理一页。

惠农网的 `date` 优先取行情列表中首个有效的 `collectDate`，将 Unix 毫秒时间戳转为北京时间。来源日期缺失或无效时，按本机时区取页面采集日期。实时抓取的 `Timestamp` 记录流程完成时刻，离线回放的 `Timestamp` 沿用归档的 `captured_at`。

### 5.5 页面归档与保留期

归档默认关闭。单机服务或调度中心可通过 `store.archive_dir` 或 `fetcherd --archive-dir` 开启，一次性 CLI 使用 `fetcher --archive-dir`。Orchestrator 在抓取成功后、提取前归档每个页面，包括行情页、列表页、详情页、浏览器渲染页与 worker 回传的页面。

版本 1 文件以 `.json.gz` 保存，包含 URL、HTTP 状态码、Content-Type 与原始 HTML。归档写入限制与读取防护如下。

- 单页原始 HTML 最多 10 MiB，解压后的记录最多 24 MiB，压缩文件最多 25 MiB
- 写入先到同目录临时文件，经 gzip 关闭、文件同步与重命名后发布。失败会清理临时文件
- 读取验证文件为普通文件、打开前后身份未变化、gzip/JSON 完整、版本受支持且抓取时间非零
- `archive_retention > 0` 时，常驻服务按周期清理文件名时间与记录抓取时间一致、已超过保留期的自有归档。0 表示永久保留
- 清理时跳过名称不匹配的文件、符号链接和校验失败的归档

一次性 CLI 使用 `--archive-dir` 时按永久保留写入文件，本身不运行后台清理。

### 5.6 站点健康与异常可见性

调度器只对实际执行的任务调用健康统计，缓存命中不重复计数。`site_health` 每项包含 `site`、`successes`、`failures`、`consecutive_failures`、`checked_fields`、`missing_fields`、`avg_ms`、可选的 `last_success` / `last_count` 与 `warnings`。

- 返回结果对象时，逐一检查请求字段。每个 `nil` 值或空字符串都会增加 `missing_fields` 计数并触发同名告警。
- 连续失败达到 3 次时触发 `failures` 告警，成功后连续失败次数归零。
- `price_list`、`item_list` 或 `quotes` 为空列表时触发 `empty` 告警。
- 在 URL、列表字段和页数上限相同的条件下，最新条数低于上次成功采样的一半时触发 `row_drop` 告警。基准表最多保留 1,024 项。

这些告警用于在 `GET /api/status` 与看板中提供站点级信号，不触发外部通知，也不写入历史。进程重启后全部统计与基准清零。

### 5.7 分布式调度、租约与内部路由

分布式模式使用一个调度中心。`fetcherd --distributed` 从 `FG_WORKER_TOKEN` 读取令牌，通过 Remote Fetcher 分派页面任务，统一执行调度、提取、清洗、归档与 SQLite 写入。节点以 `fetcherd worker --coordinator URL --name NAME [--browser]` 启动，负责校验任务、抓取页面和回传结果。

每个 worker 一次只认领一页。默认可认领 HTTP 任务，加上 `--browser` 后也能认领浏览器任务。多个 worker 可并行执行，任务并发数受 Scheduler 配置约束。

内部协议只有以下三个 POST 路由，均先做 Bearer 校验，再校验节点名与请求字段。

| 方法与路径 | 请求内容 | 结果 |
|------------|----------|------|
| `POST /internal/worker/claim` | worker 名称与是否具备浏览器能力 | `204` 无任务，`200` 返回页面任务、抓取参数与随机租约。忙碌或节点容量满时分别返回 `409` / `503` |
| `POST /internal/worker/heartbeat` | worker 名称与当前租约 | `204` 续租，`409` 表示租约已过期、已重派或页面已撤销 |
| `POST /internal/worker/complete` | worker 名称、租约与页面字节或错误 | `204` 接受当前租约，`409` 表示迟到、重复或已失效回传 |

租约与失败处理规则如下。

1. 调度中心从待认领页面中选择符合站点间隔和节点能力的任务，签发 15 秒租约，并将 worker 标记为忙碌。
2. worker 在抓取与回传期间按约 5 秒间隔续租。每次 claim、heartbeat、complete 与状态查询都会先清理过期租约。
3. 租约过期后，调度中心清除忙碌标记，将页面放回待认领队列并增加 `reassigned` 计数。下一次认领会获得新租约。
4. 使用旧租约续租或回传时，调度中心返回 `409`。worker 收到心跳冲突后，中止正在执行的抓取或回传重试。
5. 同一页面只接受当前租约的一次有效回传，随后才进入归档、提取、清洗与 SQLite 提交流程。
6. Remote Fetcher 的总等待上限为抓取超时加 60 秒。默认抓取超时为 30 秒，若 90 秒内仍未收到有效回传，任务按抓取失败处理。

worker 只接受 Fetcher 类型与站点 Extractor 声明一致的任务。回传前会拒绝非 2xx、正文超过 10 MiB、Content-Type 超过 1024 字节或重试次数为负的结果。错误文本最多保留 4096 字节。

```mermaid
sequenceDiagram
    participant W1 as Worker A
    participant W2 as Worker B
    participant C as Cluster（内存租约）
    participant S as Scheduler / Orchestrator
    participant DB as SQLite
    participant FS as Archive FS
    participant SITE as Target site

    S->>DB: 认领 pending 任务并置为 running
    S->>C: 登记待抓页面
    W1->>C: POST /internal/worker/claim + Bearer
    C-->>W1: 200 任务 + lease L1
    W1->>SITE: HTTP 或浏览器抓取
    loop 抓取与回传期间
        W1->>C: POST /internal/worker/heartbeat + L1
        C-->>W1: 204 续租
    end
    Note over C,W1: 心跳停止后 L1 过期，页面回到待认领并计入 reassigned
    W2->>C: POST /internal/worker/claim + Bearer
    C-->>W2: 200 同一页面 + lease L2
    W1->>C: POST /internal/worker/complete + Bearer + L1
    C-->>W1: 409 拒绝迟到回传
    W2->>SITE: HTTP 或浏览器抓取
    W2->>C: POST /internal/worker/complete + Bearer + L2 + 页面
    C-->>W2: 204 接受当前租约
    C-->>S: 仅交付一次页面
    opt 启用归档
        S->>FS: 保存 gzip JSON 页面
    end
    S->>S: 提取与清洗管线
    S->>DB: 事务写当前结果、历史、done 并清除断点
    Note over C,DB: 此调度中心以单主身份独占 SQLite 与归档
```

鉴权与传输边界如下。

- 调度中心与每个 worker 都从环境变量 `FG_WORKER_TOKEN` 读取同一个非空令牌。内部请求固定发送 `Authorization: Bearer <token>`，调度中心以常量时间比较，缺失或错误令牌返回 `401`
- 跨主机部署时，`--coordinator` 必须使用 HTTPS。客户端仅对回环地址允许明文 HTTP，拒绝 URL 用户信息、查询串、片段和 HTTP 重定向
- 程序内 HTTP 服务不终止 TLS。跨机部署由外部 HTTPS 反向代理终止 TLS 后转发到调度中心，反向代理与防火墙须阻止公网绕过代理直连内部端口
- 调度中心把 worker 名称作为节点身份键，因此同一集群中名称应唯一。worker 不持有数据库路径或凭据

同一数据库与归档目录只支持一个调度中心。重启后内存租约失效，旧回传得到 `409`。Scheduler 将中断的 `running` 任务恢复为 `pending`，按 SQLite 中最近提交的断点续跑。

## 6. SQLite 持久化

[建表及索引](../internal/store/migration.go) 定义 `tasks`、`scrape_results`，并以增量方式加入 `task_options`、`schedules`、`scheduled_tasks` 与 `result_history`。旧数据库只新增表与列定义所需结构，不伪造历史、计划或断点。`SQLiteStore` 启用 WAL 模式，写锁等待超时为 5 秒，字段、元信息与错误序列化为 JSON。

`scrape_results` 按 URL 保持一条稳定当前记录。再次保存保留原 `id` 与创建时间、清除软删除标记并刷新 `updated_at`。TTL 据此计算，列表按 `updated_at DESC, id DESC` 排序。没有字段错误且至少提取到一个字段的结果视为成功，会更新当前记录并向 `result_history` 追加带 `captured_ns` 的快照。历史行允许空的 `task_id`。

遍历任务在 `task_options` 中保存 `max_pages`、`max_details` 和可空的 JSON 断点 `checkpoint`。成功时，服务在同一事务中更新当前结果、追加历史、标记 `done` 并清除断点。失败重试与中断恢复均保留原始上限和最近断点。

```mermaid
erDiagram
    schedules |o--o{ scheduled_tasks : "plan and slots"
    tasks ||--o| scheduled_tasks : "task link"
    tasks ||--o| task_options : "bounds and checkpoint"
    scrape_results |o--o{ tasks : "result_id"
    tasks |o--o| result_history : "optional task_id"
    scrape_results ||--o{ result_history : "same URL"
```

图中的关系表达逻辑归属，SQLite 表不声明外键约束。`tasks.result_id`、`task_options.checkpoint` 与 `result_history.task_id` 都允许为空。当前结果与历史按 URL 关联，历史不会覆写稳定的当前结果行。归档文件、健康统计与集群租约不属于这套关系。

## 7. 关键设计决策

| 决策 | 原因 |
|------|------|
| 请求仅传字段名 | 页面改版仅修改 Extractor，保持 API 契约稳定 |
| 注册表与 `init()` 自注册 | 新增站点复用核心路由与编排 |
| 遍历上限显式且逐起始 URL 计算 | 将一次任务的最坏请求量限制在可控范围内 |
| 断点按页/详情边界持久化 | 重启或失败重试可继续，同时不跳过尚未完成的数据 |
| 等待选择器按请求传递、标签页独立、实例串行 | 动态站点可声明自身就绪条件，取消只破坏当前标签且不放大单机并发 |
| 归档使用独立 gzip 文件与原子重命名 | 大页面不膨胀 SQLite，半写文件不可见，读取可完整校验 |
| 回放只运行提取与管线 | 保持离线诊断确定性，不产生网络访问或数据库副作用 |
| 健康统计仅保存在内存 | 以低耦合方式提供即时质量信号，不改变任务历史语义 |
| Scheduler 依赖执行器接口 | 隔离调度与抓取执行，便于单测注入假实现 |
| 单调度中心独占 SQLite 与归档 | 保留 SQLite 的单一写入者边界，避免多主数据库与文件争用 |
| worker 只抓取、中心提取并提交 | 节点不持有数据库或业务写入权，提取规则与历史事务保持在一处 |
| 页面租约 + 随机租约值 | 超时任务可重派，旧 worker 的迟到结果由协议拒绝 |
| 令牌只经环境变量并由反向代理终止 TLS | 避免凭据出现在命令行参数，跨机传输不依赖明文 HTTP |
| 计划与任务通过关联表解耦 | 计划定义长期保留，实际执行复用统一任务队列与并发控制 |
| 成功结果、历史、完成与断点清理同事务 | 避免当前值、历史、任务状态和恢复边界彼此不一致 |
| 周期采样绕过 TTL | 区分固定频率观测与临时查询的缓存复用 |
| 导出使用临时文件后重命名 | 避免半写文件或覆盖输入数据库 |
| 手动启动浏览器并用 Job Object 管理进程树 | 处理 Windows 下 Edge 驱动兼容问题，关闭时可回收整棵浏览器进程树 |

## 8. 扩展新站点

1. 在 `internal/crawler/extractor/sites/` 下新建站点子包。只依赖根 `extractor` 可选能力的通用练习页也可与 `quotes.go` 一样直接放在根 `extractor` 包中。
2. 实现 `Extractor`，声明 URL 匹配、Fetcher 类型、间隔、认证与字段提取。需要语义展开时实现 `SiteNamer`、`ProvinceURLBuilder` 或 `CategoryURLBuilder`。
3. 为动态站点提供页面就绪选择器。Orchestrator 通过 `FetchOptions.WaitSelector` 将它传给浏览器抓取器。
4. 在 `init()` 中调用 `extractor.Register(&YourExtractor{})`。站点子包须在 `cmd/fetcher` 与 `cmd/fetcherd` 空导入，根 `extractor` 包内的 Extractor 随包导入注册。
5. 列表与详情遍历需要实现 `NextPage` 和 `DetailURL`，并将目前仅适用于肉交所的 URL 与字段校验扩展到新站点。
6. 补充真实页面样本、提取测试与 URL 约束测试。动态页面另加浏览器验收，HTTP/浏览器与归档回放测试各自覆盖。

## 9. 依赖说明

```text
github.com/PuerkitoBio/goquery   # HTML 选择器解析
github.com/chromedp/chromedp     # 无头浏览器驱动
golang.org/x/sys                 # Windows Job Object 进程树管理
gopkg.in/yaml.v3                 # YAML 配置解析
modernc.org/sqlite               # 纯 Go SQLite 驱动
```

分页遍历、gzip 归档、Bearer 鉴权与租约协议只使用 Go 标准库，没有新增第三方依赖。

## 10. 规划中

### 当前边界

- **遍历范围有限**，当前只支持肉交所 `/mall/search.php` 的列表与详情，两个上限均不超过 100。遍历校验包含站点特判，不是通用站点配置。CLI 与 `replay` 都不恢复跨进程断点或重放多页遍历。
- **动态页面**目前支持 [Quotes to Scrape](https://quotes.toscrape.com/scroll) 的首批内容。浏览器等待选择器可见，每个实例串行抓取。点击、滚动、表单交互和会话池属于后续工作。
- **归档是本地可选件**，仅保存页面 URL、状态码、Content-Type 与 HTML，不保存 Cookie、请求头、重试信息或完整网络轨迹。没有对象存储、中心备份或跨节点共享。回放依赖当前安装的 Extractor，Extractor 变化后旧归档可能提取失败。
- **健康状态不持久**，站点统计与列表量基准随进程重启清零。`row_drop` 只比较同 URL/字段/页数上限的上一次成功计数，属于启发式信号。当前没有持久时间序列、告警路由或自动降级。
- **分布式采用单主拓扑**。当前不提供选主、高可用、SQLite 复制、共享归档或防双主锁。调度中心重启会丢失内存租约并重派进行中的页面。一个 worker 同时只抓一页，浏览器能力需显式 `--browser`。
- **凭据共享且 TLS 位于外部**，所有节点共用一个静态 `FG_WORKER_TOKEN`，没有逐节点凭证、轮换流程或双向证书。程序不内置 TLS 终止，跨机 HTTPS 依赖部署方配置反向代理，并限制回环之外的明文 HTTP。
- **远端抓取**仅适用于公开页面。Remote Fetcher 拒绝携带 Cookie 或自定义请求头的任务。HTTP worker 仅跟随主机与端口相同、仍能匹配 Extractor 的 HTTP(S) 重定向，拒绝带用户信息的目标及 HTTPS 降级。浏览器渲染使用浏览器自身的重定向机制。

### 后续演进

- 通用列表→详情站点接口，以及能按归档序列恢复的多页离线回放
- 并行浏览器标签/会话池、按站点配额和更丰富的动态交互动作
- 持久化指标时间序列、告警通道与自动降级策略
- 调度中心高可用、共享持久化后端，或明确的单活保护
- 每节点证书/令牌、自动轮换与程序内 TLS
- 可插拔归档存储、索引与保留策略
- HTTP 响应缓存与代理池
