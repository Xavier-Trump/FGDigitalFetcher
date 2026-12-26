[![English](https://img.shields.io/badge/English-blue)](README.en.md)

# FGDigitalFetcher — 农产品价格爬虫

> **背景**：FGDigitalFetcher 始于我实习期间参与的农产品价格抓取项目，当时主要负责 service 层与 crawler 层开发；此后我独立补全了自建 HTTP API、常驻调度器、SQLite 持久化、本地数据看板及 SPA 抓取框架（`BrowserFetcher`），形成完整的端到端架构。

FGDigitalFetcher 是基于 Go 的农产品行情采集服务，支持从惠农网（`cnhnb.com`）与肉交所（`roujiaosuo.com`）抓取行情数据，提供全国省份遍历、中文品种/关键词检索、内置 Nuxt2 解包器、随机抖动限流及 SQLite 持久化。

## 特性

- **多站点接入**：已支持惠农网与肉交所，Extractor 通过全局注册表接入
- **全国省份遍历**：各站维护独立「省份 → 站点 ID」映射，经 `internal/geo` 统一归一化简称与官方全称
- **中文检索**：惠农网支持 63 个顶级品类与辣椒 29 个子品种；肉交所支持 8 大肉类、约 100 个子分类及未命中时的 `kw` 关键词回退
- **语义化字段**：调用方仅传字段名（如 `price_list`、`avg_price`），选择器收敛在各站 Extractor 内部
- **Nuxt2 解包器**：纯 Go 解析并还原惠农网内嵌 JS 行情结构，无需浏览器或 Node.js
- **请求节流**：支持站点级限流与随机抖动（`[-21%, +100%)`），降低高频抓取风险
- **清洗管线**：按顺序组合去空白、内容校验、字段校验、类型转换与归一化
- **SQLite 存储**：WAL 模式、软删除、按 URL + TTL + 请求字段复用结果，无 CGO 依赖
- **拉取式调度**：内置 HTTP API 与常驻 `Scheduler`，自动完成入队、认领、抓取与回写

## 技术栈

| 组件 | 选型 | 说明 |
|------|------|------|
| 语言 | Go 1.26.5 | 标准库、`goquery`、纯 Go SQLite |
| 抓取 | `net/http` | 服务端渲染页面直取 |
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

配置优先级从高到低为显式命令行参数、[YAML 配置](config.yaml)、内置默认值。当前两个站点均走 HTTP 抓取。浏览器抓取需本机安装 Edge 或 Chrome。

```bash
go run ./cmd/fetcherd --config config.yaml --port 8081 --db local.db
```

在另一个终端提交任务并查询结果。

```bash
curl -H 'Content-Type: application/json' \
  -d '{"site":"cnhnb","category":"辣椒","province":"广西"}' \
  http://localhost:8081/api/crawl

curl 'http://localhost:8081/api/results?offset=0&limit=20'
```

每个 URL 保留一条当前结果。在 TTL 内，调度器会复用覆盖全部请求字段的成功结果。更多细节见[架构文档](docs/architecture.md)与[开发计划](docs/dev-plan.md)。

## 已接入站点

| 站点 | 目录 | 数据内容 | 价格单位 | 状态 |
|------|------|----------|----------|------|
| 惠农网（`cnhnb.com`） | [sites/cnhnb/](internal/crawler/extractor/sites/cnhnb/) | 各产地当日行情 | 元/斤 | 可用 |
| 肉交所（`roujiaosuo.com`） | [sites/roujiaosuo/](internal/crawler/extractor/sites/roujiaosuo/) | 肉类商品挂牌价 | 元/吨 | 可用 |

### 筛选与映射说明

两站省份编号不兼容，各自维护映射表并经 [internal/geo](internal/geo/) 归一化。例如「广西」与「广西壮族自治区」均映射为「广西」。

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
- 仅采集公开行情数据，不涉及个人信息。

## 许可证

[Apache-2.0](LICENSE)
