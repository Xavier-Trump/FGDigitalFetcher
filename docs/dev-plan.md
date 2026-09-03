# 爬虫核心 — 开发计划

> 基于 `docs/architecture.md` §15 的上手路径，聚焦于 Crawler 层的逐步实现。
> 当前进度：四个核心阶段（Fetcher / Extractor / Orchestrator / Pipeline / Store）全部完成 ✅

---

## 总体路线

```
Fetcher ✅ → Extractor ✅ → Orchestrator ✅ → Pipeline ✅ → Store ✅
                                                              │
                                                    Scheduler（接 API 层，待开发）
```

| 阶段 | 名称 | 目标 | 状态 |
|------|------|------|------|
| ✅ 阶段一 | Fetcher 抓取层 | HTTP GET → Page | 完成 |
| ✅ 阶段二 | Extractor 抽取层 | 按字段名提取结构化数据 | 完成 |
| ✅ 阶段三 | Orchestrator 编排中心 | 把 Fetcher + Extractor 串成完整流水线 | 完成 |
| ✅ 阶段四 | Pipeline 管线层 | 清洗 → 校验 → 转换 → 归一化 | 完成 |
| ✅ 阶段五 | Store 持久化层 | SQLite 存储 + 去重 + 查询 | 完成 |
| 🔜 阶段六 | Scheduler + APIClient | 对接 API 层，定时拉取任务 | 待开发 |
| 🔜 阶段七 | BrowserFetcher | chromedp 处理 SPA 页面 | 待开发 |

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

## 待开发阶段

### 阶段六：Scheduler + APIClient（对接 API 层）

**目标**：定时轮询 API 层拉取任务，执行后回传结果。

**子任务**：

| # | 文件 | 内容 |
|---|------|------|
| 6.1 | `apiclient/client.go` | API 通信：拉取任务 / 回传结果 |
| 6.2 | `service/scheduler.go` | 定时轮询 + 并发控制 + 去重 |
| 6.3 | `service/service.go` | 启动/停止/状态 |

**前置**：与 API 团队对齐接口契约（`RemoteTask` / `RemoteResult` 字段）。

### 阶段七：BrowserFetcher（SPA 页面）

**目标**：用 chromedp 处理需要 JS 渲染的页面。

**说明**：目前两个站点均为服务端渲染，HTTP 直取即可。遇到 SPA 站点时启用。

---

## 测试覆盖

| 包 | 测试 | 说明 |
|----|------|------|
| `extractor/sites` | 惠农网、肉交所 | 真实页面 fixture 验证 |
| `orchestrator` | 4 个用例 | 成功/无匹配/非法URL/提取失败 |
| `store` | 5 个用例 | 保存/去重/更新/软删除/分页 |

---

## 完成标准

接入 Scheduler + APIClient（阶段六）后，即为完整可部署的爬虫系统。

