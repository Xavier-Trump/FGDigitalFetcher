<h1 align="center">FGDigitalFetcher</h1>

<p align="center"><strong>定时采集农产品价格，随时查看历史行情</strong></p>

<p align="center">
  <a href="https://github.com/Xavier-Trump/FGDigitalFetcher/releases/latest"><img src="https://img.shields.io/github/v/release/Xavier-Trump/FGDigitalFetcher?style=flat-square&amp;logo=github&amp;logoColor=white&amp;label=Release&amp;color=2563eb" alt="最新版本"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.26.5-008FBA?style=flat-square&amp;logo=go&amp;logoColor=white" alt="Go 1.26.5"></a>
  <a href="https://pkg.go.dev/github.com/chromedp/chromedp@v0.15.1"><img src="https://img.shields.io/badge/chromedp-0.15.1-7952b3?style=flat-square&amp;logo=googlechrome&amp;logoColor=white" alt="chromedp 0.15.1"></a>
  <a href="https://pkg.go.dev/github.com/PuerkitoBio/goquery@v1.12.0"><img src="https://img.shields.io/badge/goquery-1.12.0-168255?style=flat-square" alt="goquery 1.12.0"></a>
  <a href="https://pkg.go.dev/modernc.org/sqlite@v1.56.0"><img src="https://img.shields.io/badge/SQLite-Pure%20Go-146792?style=flat-square" alt="SQLite · Pure Go"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache%202.0-d46724?style=flat-square" alt="Apache 2.0 license"></a>
</p>

<p align="center">
  <a href="README.en.md"><ins>English</ins></a> ·
  <a href="#快速开始"><ins>快速开始</ins></a> ·
  <a href="docs/architecture.md"><ins>架构文档</ins></a> ·
  <a href="docs/dev-plan.md"><ins>开发计划</ins></a>
</p>

> **背景**：FGDigitalFetcher 始于我实习期间参与的农产品价格抓取项目，当时主要负责 service 层与 crawler 层开发；此后我独立补全了自建 HTTP API、常驻调度器、SQLite 持久化、本地数据看板及 SPA 抓取框架（`BrowserFetcher`），形成完整的端到端架构。

FGDigitalFetcher 是基于 Go 的公开数据采集服务，支持惠农网（`cnhnb.com`）、肉交所（`roujiaosuo.com`）与动态练习页 [quotes.toscrape.com/scroll](https://quotes.toscrape.com/scroll)。默认以单机模式运行，也可由调度中心协调多个纯抓取 worker。它支持全国省份遍历、中文品种/关键词检索、HTTP/浏览器抓取、内置 Nuxt2 解包器、随机抖动限流、定时计划、历史快照、页面归档回放及 SQLite 持久化。

## 特性

- **多站点接入**：惠农网、肉交所与动态练习页均通过 Extractor 全局注册表接入
- **全国省份遍历**：各站维护独立「省份 → 站点 ID」映射，经 `internal/geo` 统一归一化简称与官方全称
- **中文检索**：惠农网支持 63 个顶级品类与辣椒 29 个子品种；肉交所支持 8 大肉类、约 100 个子分类及未命中时的 `kw` 关键词回退
- **语义化字段**：调用方仅传字段名（如 `price_list`、`avg_price`），选择器收敛在各站 Extractor 内部
- **Nuxt2 解包器**：纯 Go 解析并还原惠农网内嵌 JS 行情结构，无需浏览器或 Node.js
- **HTTP 与浏览器抓取**：行情页使用 `net/http`，动态页面通过本机 Edge/Chrome 渲染
- **肉交所遍历与断点**：显式设置列表页数与详情页数上限。服务任务持久化遍历游标，CLI 单次调用不落断点
- **请求节流**：支持站点级限流与随机抖动（`[-21%, +100%)`），降低高频抓取风险
- **清洗管线**：按顺序组合去空白、内容校验、字段校验、类型转换与归一化
- **SQLite 存储**：WAL 模式、软删除、每 URL 一条当前记录并追加成功历史快照，无 CGO 依赖
- **单机或分布式调度**：单机模式内置抓取与调度。分布式模式由调度中心持久化任务与结果，worker 只负责页面抓取和渲染
- **定时计划**：按固定间隔或服务器本地每日时刻周期采集，支持暂停、恢复与删除
- **历史快照**：每个 URL 保留当前结果，每次成功采样另追加历史记录
- **多格式导出**：按站点、URL 与时间范围导出 `json`、`jsonl` 或 `csv`
- **归档与回放**：可选保存 gzip JSON 页面归档并按保留期清理。`fetcher replay` 可离线重跑单页提取
- **重试与观测**：HTTP 抓取支持指数退避重试，失败任务可按原 ID 重新入队。状态接口提供进程级计数、站点采集健康和集群状态

## 技术栈

| 组件 | 选型 | 说明 |
|------|------|------|
| 语言 | Go 1.26.5 | 标准库、`goquery`、纯 Go SQLite |
| 抓取 | `net/http`、`chromedp` | 服务端渲染页面直取，动态页面经 Edge/Chrome 渲染 |
| HTML 解析 | `goquery` | CSS 选择器解析（如肉交所） |
| 数据结构 | `encoding/json` | `__NUXT__` 解包输出与结果序列化 |
| 存储 | `modernc.org/sqlite` | 无 CGO 驱动，便于跨平台编译 |

## 快速开始

```bash
go build ./...
go test ./...
go vet ./...
```

### CLI 用法

```bash
# 抓取惠农网辣椒（广西）
go run ./cmd/fetcher --site cnhnb --province 广西

# 遍历全国省份抓取惠农网默认品种（辣椒）
go run ./cmd/fetcher --site cnhnb --all-provinces

# 遍历全国省份抓取朝天椒
go run ./cmd/fetcher --site cnhnb --category 朝天椒 --all-provinces

# 模糊搜索中文品种
go run ./cmd/fetcher --search 椒

# 抓取指定 URL 并写入 SQLite
go run ./cmd/fetcher --url https://www.cnhnb.com/hangqing/lajiao/ --save
```

肉交所列表遍历必须显式开启，仅接受肉交所主机上的 `/mall/search.php`，且请求字段需包含 `item_list`。`--max-pages` 与 `--max-details` 的范围均为 `0`–`100`，按每个起始 URL 分别计数。零值保留普通单页行为，仅当 `--max-pages` 大于 `1` 或 `--max-details` 大于 `0` 时启用遍历。列表中的详情链接去重后，按上限抓取并合并到条目的 `detail` 字段。

```bash
# 肉交所最多抓 3 页列表，并为最多 10 个商品补抓详情
go run ./cmd/fetcher --url 'https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=3&minprice=0&maxprice=0' \
  --max-pages 3 --max-details 10 --save

# 动态练习页需本机安装 Edge 或 Chrome，quotes 每项含 text、author、tags，count 为数量
go run ./cmd/fetcher --url https://quotes.toscrape.com/scroll
```

动态练习页只提取首批渲染内容。该站点仅接受 `https://quotes.toscrape.com/scroll`（可带尾斜杠），不接受查询参数、端口或用户信息，可通过上述 CLI 或服务端 `POST /api/tasks` 提交，不参与按省份/品种的语义站点展开。其默认字段为 `quotes` 与 `count`。

`fetcher --archive-dir DIR` 在提取前保存每个已抓取页面。随后可用 `fetcher replay --file <归档文件> [--fields a,b]` 离线重放单页，向 stdout 输出 JSON，保留原抓取时间且不访问网络或数据库。回放不会重新执行多页遍历，缺失请求字段时会报错。

```bash
go run ./cmd/fetcher --url https://quotes.toscrape.com/scroll --archive-dir archives
go run ./cmd/fetcher replay --file "archives/<name>.json.gz" --fields quotes,count
```

### 本地数据看板

启动常驻服务后访问 [http://localhost:8080/](http://localhost:8080/)。

```bash
go run ./cmd/fetcherd
# 或指定配置文件：
go run ./cmd/fetcherd --config config.yaml
```

<p align="center">
  <img src="docs/dashboard-cnhnb.png" alt="惠农网行情" width="640">
</p>
<p align="center"><em>惠农网行情模块（元/斤）</em></p>

<p align="center">
  <img src="docs/dashboard-roujiaosuo.png" alt="肉交所行情" width="640">
</p>
<p align="center"><em>肉交所挂牌模块（元/吨）</em></p>

选择站点后，全国抓取需指定品种。使用默认品种时可选择单省或全部省份。任务完成后看板自动刷新，也可通过「刷新」回到最新记录，或用「加载更多结果」查看较早的记录。

### 配置与 API

配置优先级从高到低为显式命令行参数、[YAML 配置](config.yaml)、内置默认值。惠农网与肉交所行情页走 HTTP 抓取，动态练习页使用浏览器渲染（需本机安装 Edge 或 Chrome）。

服务端 HTTP 重试在 YAML 的 `server` 下配置：

| 配置项 | 默认值 | 说明 |
|--------|--------|------|
| `server.max_retries` | `2` | 首次请求失败后的最大重试次数；`0` 关闭重试 |
| `server.retry_base_delay` | `2s` | 指数退避的起始延迟；计算出的等待超过 `30s` 时停止重试 |

HTTP 临时网络错误及 `408`、`429`、`500`、`502`、`503`、`504` 会触发重试，实际等待取指数退避与 `Retry-After` 中较长者。

页面归档默认关闭。`store.archive_dir`（或 `fetcherd --archive-dir`）指定目录后，列表页与详情页都会在提取前归档。`store.archive_retention`（或 `fetcherd --archive-retention`）控制服务按保留期清理，`0` 表示永久保留。一次性 `fetcher --archive-dir` 不启动自动清理。

```bash
go run ./cmd/fetcherd --config config.yaml --port 8081 --db local.db

# 开启页面归档，并清理超过 168 小时的归档
go run ./cmd/fetcherd --archive-dir archives --archive-retention 168h
```

在另一个终端提交任务并查询结果。

```bash
curl -H 'Content-Type: application/json' \
  -d '{"site":"cnhnb","category":"辣椒","province":"广西"}' \
  http://localhost:8081/api/crawl

curl 'http://localhost:8081/api/results?offset=0&limit=20'

curl 'http://localhost:8081/api/history?from=2026-01-01T00:00:00Z&until=2026-02-01T00:00:00Z&offset=0&limit=100'

curl http://localhost:8081/api/status

curl -X POST http://localhost:8081/api/tasks/42/retry

curl -H 'Content-Type: application/json' \
  -d '{"url":"https://quotes.toscrape.com/scroll"}' \
  http://localhost:8081/api/tasks
```

`POST /api/tasks` 与 `POST /api/crawl` 接受 `max_pages` 和 `max_details`（均为 0–100），规则与 CLI 相同。

`POST /api/tasks/{id}/retry` 将 `failed` 任务按原 ID 重新入队。成功时返回 HTTP 202，响应中的 `task_id` 为整数。例如，重试任务 42 会返回 `{"task_id":42}`。ID 无效返回 400，任务不存在返回 404，任务状态不允许重试返回 409。

`GET /api/status` 的 `totals` 统计实际抓取成功数（`fetched`）、TTL 缓存命中数（`cached`）与失败数（`failed`）。进程重启后，计数归零。

肉交所遍历任务由服务执行时，每完成一个列表页或一条详情就会把游标写入 SQLite 的 `task_options.checkpoint`。进程重启恢复 `running` 任务，或重试 `failed` 任务时，从已保存进度继续并跳过已收集条目，任务成功后清除断点。CLI 单次执行不写断点。遍历任务不复用 TTL 缓存。

`fetcherd` 默认在同一进程内调度和抓取。每个 SQLite 库只供一个调度中心写入。服务启动时将中断的 `running` 任务恢复为 `pending`。采集期间可并行执行只读导出。

定时计划使用扁平抓取请求，`every`（Go duration，至少 `1s`）与 `daily_at`（服务器本地时间 `HH:MM`）必须二选一。计划到期后拆成普通抓取任务。错过的多个时隙合并执行，已有未完成任务时跳过重叠执行。恢复时跳过暂停期间的时隙，暂停或删除计划只影响后续派发。

```bash
curl -H 'Content-Type: application/json' \
  -d '{"site":"cnhnb","category":"辣椒","province":"广西","daily_at":"08:00"}' \
  http://localhost:8081/api/schedules

curl http://localhost:8081/api/schedules

curl -X PATCH -H 'Content-Type: application/json' \
  -d '{"paused":true}' \
  http://localhost:8081/api/schedules/1
```

### 分布式运行

在各终端设置相同的环境变量 `FG_WORKER_TOKEN`（须非空且不含空白字符）。先启动调度中心，再为每个 worker 单独开一个终端。

令牌用于 `/internal/worker/` 下的节点接口。跨机部署时，HTTPS 代理只需向节点开放这个路径，看板和 `/api/` 仅供可信客户端访问。

```bash
# 调度中心：独占 SQLite、提取、归档与结果持久化，不启动本机浏览器
go run ./cmd/fetcherd --distributed --port 8080 --db fetcher.db

# HTTP worker：只负责页面抓取
go run ./cmd/fetcherd worker --coordinator http://127.0.0.1:8080 --name node-a

# 可选的浏览器 worker：额外处理需要渲染的任务
go run ./cmd/fetcherd worker --coordinator http://127.0.0.1:8080 --name node-b --browser
```

调度中心通过 HTTP API 分派抓取任务，负责提取、清洗、归档与 SQLite 写入。每种任务至少需要一个能处理它的 worker。节点每次认领一页，默认处理 HTTP 任务，添加 `--browser` 后也能处理浏览器任务。

每个节点需要一个唯一名称，长度为 1–64 个字符。首字符须为 ASCII 字母或数字，其余字符还可使用 `_`、`.` 和 `-`。

worker 仅对回环地址允许明文 `http://`。跨机部署时，在调度中心前配置 TLS 反向代理，并将 `--coordinator` 指向代理的 `https://` 地址。

分布式模式只抓取公开页面。调度中心拒绝携带 Cookie 或自定义请求头的抓取请求。执行 HTTP 任务时，节点会拒绝跨主机、跨端口或从 HTTPS 降级至 HTTP 的重定向，目标 URL 也必须匹配已注册的提取器。执行浏览器任务时，重定向由浏览器处理。

分布式模式下，`GET /api/status` 另返回 `cluster`，包含 `waiting`、`leased`、`reassigned` 及 `workers`。每个节点的状态包含 `name`、`browser`、`online`、`busy`、`last_seen` 和 `completed`。租约保存在调度中心内存中，任务与遍历进度写入 SQLite。

### 数据导出

导出默认从 `fetcher.db` 读取各 URL 的当前结果，将 JSON 数组写到 stdout。`--format` 支持 `json`、`jsonl` 与 `csv`，`--site` 支持 `cnhnb`、`roujiaosuo` 与 `all`，`--url` 按 URL 精确筛选，`--output` 写入文件。`--history` 改为导出成功抓取历史；`--from`/`--until` 使用 RFC3339 且区间为 `[from, until)`，两参数必须与 `--history` 同用。

```bash
# 导出当前结果为 CSV
go run ./cmd/fetcher export --db local.db --format csv --output current.csv

# 导出指定站点在时间窗口内的历史快照
go run ./cmd/fetcher export --db local.db --format jsonl --history \
  --site cnhnb --from 2026-01-01T00:00:00Z --until 2026-02-01T00:00:00Z \
  --output cnhnb-history.jsonl
```

### 采集健康

`GET /api/status` 的 `site_health` 按站点列出本进程实际采集的 `successes`、`failures`、`consecutive_failures`、`checked_fields`、`missing_fields`、`avg_ms`、`last_success`、`last_count` 与 `warnings`（TTL 缓存命中不计入）。告警包括请求字段缺失（`missing_fields`）、连续失败至少 3 次（`failures`）、空列表（`empty`）及同一 URL/字段/页数上限的条数下降超过一半（`row_drop`）。健康数据仅保存在内存中，重启后清零。

### 能力与 API 端点

| 能力 | 方法 | 路径 | 说明 |
|------|------|------|------|
| 语义批量抓取 | POST | `/api/crawl` | 展开请求并入队，可携带肉交所遍历上限 |
| 单 URL 抓取 | POST | `/api/tasks` | 提交一个 URL 任务，可携带遍历上限，动态练习页走此入口 |
| 任务查询 | GET | `/api/tasks`、`/api/tasks/{id}` | 按 `status` 与 `limit` 列任务，或查询单个任务 |
| 失败任务重试 | POST | `/api/tasks/{id}/retry` | 仅 `failed` 可按原 ID 重新入队，成功返回 `202` |
| 当前结果 | GET | `/api/results` | `?url=` 精确查询，或用 `offset`、`limit` 分页 |
| 历史快照 | GET | `/api/history` | 可选 `url`、`from`、`until` 与分页参数，仅返回成功采样 |
| 计划管理 | GET、POST | `/api/schedules` | 列出或创建定时计划 |
| 计划变更 | PATCH、DELETE | `/api/schedules/{id}` | 暂停/恢复或删除计划 |
| 站点目录 | GET | `/api/sites` | 返回站点、品种与省份 |
| 服务状态 | GET | `/api/status` | 返回运行中任务数、轮询信息、进程级 `totals`、`site_health`，分布式模式另含 `cluster` |
| 数据看板 | GET | `/` | 返回内嵌页面 |

每个 URL 保留一条当前结果。临时单页任务可复用有效期内覆盖全部请求字段的成功结果，缓存命中不追加历史。周期采样和遍历任务绕过 TTL，重新抓取页面。每次成功采样会更新当前结果并追加历史快照。更多细节见[架构文档](docs/architecture.md)与[开发计划](docs/dev-plan.md)。

## 已接入站点

| 站点 | 目录 | 数据内容 | 价格单位 | 状态 |
|------|------|----------|----------|------|
| 惠农网（`cnhnb.com`） | [sites/cnhnb/](internal/crawler/extractor/sites/cnhnb/) | 各产地当日行情 | 元/斤 | 可用 |
| 肉交所（`roujiaosuo.com`） | [sites/roujiaosuo/](internal/crawler/extractor/sites/roujiaosuo/) | 肉类商品挂牌价 | 元/吨 | 可用 |
| 名言练习页（`quotes.toscrape.com`） | [extractor/quotes.go](internal/crawler/extractor/quotes.go) | 动态渲染的 `quotes` 与 `count` | — | 浏览器练习页 |

### 筛选与映射说明

两站省份编号不兼容，各自维护映射表并经 [internal/geo](internal/geo/) 归一化（例如「广西」与「广西壮族自治区」均映射为「广西」）。

| 站点 | 省份维度 | 映射文件 | 备注 |
|------|----------|----------|------|
| 惠农网 | `cdlist` 路由中的第 3 个 ID | [cnhnb/provinces.go](internal/crawler/extractor/sites/cnhnb/provinces.go) | 缺 1、2、9、22，直辖市为 45081–45084，广西 = 20 |
| 肉交所 | `cangku` 参数 | [roujiaosuo/provinces.go](internal/crawler/extractor/sites/roujiaosuo/provinces.go) | 0–34 连续（0 = 全部，天津 = 3，广西 = 21） |

- **惠农网品类**收录 63 个顶级品类与辣椒 29 个子品种。含 `cateId` 的走 `cdlist` 路由，缺失时仅支持全国 slug 页查询。[cnhnb/categories.go](internal/crawler/extractor/sites/cnhnb/categories.go)
- **肉交所品类**收录 8 大肉类及约 100 个子分类。未命中时回退到 `kw` 关键词检索，可处理「猪肉」「五花肉」等词。[roujiaosuo/categories.go](internal/crawler/extractor/sites/roujiaosuo/categories.go)

## 扩展新站点

在站点子包中实现并注册 `Extractor`，随后在 `cmd/fetcher` 与 `cmd/fetcherd` 中分别添加空导入。步骤见[架构文档第 8 节](docs/architecture.md#8-扩展新站点)。

## 合规说明

- 遵守目标站点的 `robots.txt` 与服务条款。
- 仅做限速抓取与合理抖动，不采用对抗性绕过手段。
- 仅采集公开数据，不涉及个人信息。

## 许可证

[Apache-2.0](LICENSE)
