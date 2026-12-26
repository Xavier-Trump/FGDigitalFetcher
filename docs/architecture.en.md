# FGDigitalFetcher — Architecture

> This document describes the **implemented** architecture, directory layout, contracts, and data models. Design divergences and unimplemented items are listed under Planned at the end.

## 0. Positioning and Goals

FGDigitalFetcher is a Go scraping service for agricultural market prices (Huinong and Roujiaosuo). It persists results to SQLite and exposes an HTTP API plus a local dashboard.

- **Self-contained service**: built-in HTTP API and resident `Scheduler` with no external scheduler dependency
- **Semantic fields**: callers pass field names (`price_list`, `avg_price`); selectors stay inside each site's `Extractor`
- **Modular extension**: decoupled via interfaces and a registry so new sites avoid core edits
- **Dual fetch modes**: direct HTTP for server-rendered pages and headless browser (`chromedp` with Edge/Chrome) for JS-rendered pages
- **Single-node pragmatism**: single-file SQLite, per-site scheduling slots, and per-request pacing

## 1. Architecture Overview

```mermaid
flowchart TB
    subgraph CMD["Entrypoints"]
        cli["cmd/fetcher<br/>one-shot CLI"]
        daemon["cmd/fetcherd<br/>resident service"]
    end

    subgraph Service["Service layer"]
        api["HTTP API<br/>submit / query tasks / query results / query status<br/>+ dashboard (dashboard.html)"]
        sc["Scheduler (resident)<br/>poll tasks table → claim → execute concurrently → write back status"]
    end

    subgraph Crawler["Crawler layer"]
        orch["Orchestrator<br/>URL validation → routing → rate limit → fetch → extract → pipeline"]
        subgraph Fetch["Fetch layer"]
            http["HTTPFetcher<br/>(net/http)"]
            browser["BrowserFetcher<br/>(chromedp, manual launch + Job Object)"]
        end
        subgraph Extract["Extract layer ★core"]
            registry["ExtractorRegistry<br/>init() self-registration"]
        end
        subgraph Pipeline["Pipeline layer"]
            steps["Cleaner → ContentValidator → FieldValidator<br/>→ Transformer → Normalizer"]
        end
        mid["Middleware: per-site RateLimiter"]
        orch --> Fetch
        orch --> Extract
        orch --> Pipeline
        mid --> orch
    end

    subgraph Store["Store layer"]
        sqlite[("SQLite<br/>scrape_results + tasks")]
    end

    daemon --> api
    daemon --> sc
    api --> sqlite
    sc --> sqlite
    cli --> mid
    cli -->|--save| sqlite
    sc --> mid
```

The CLI expands targets and invokes the orchestrator directly (optionally writing to SQLite). `fetcherd` enqueues tasks in SQLite, where the scheduler handles deduplication, result persistence, and status updates.

## 2. Directory Layout

```text
FGDigitalFetcher/                        # project root
├── cmd/
│   ├── fetcher/
│   │   └── main.go                      # one-shot CLI (--site/--province/--category/--search/--url)
│   └── fetcherd/
│       └── main.go                      # resident service entry (HTTP API + Scheduler)
├── config/
│   └── config.go                        # Config struct, defaults, and YAML loader
├── config.yaml                          # sample configuration
├── internal/
│   ├── service/
│   │   ├── service.go                   # Service lifecycle (wires store, scheduler, orchestrator)
│   │   ├── scheduler.go                 # resident Scheduler and executor interface
│   │   ├── httpapi.go                   # HTTP routes and embedded dashboard handler
│   │   └── dashboard.html               # embedded dashboard UI
│   ├── store/
│   │   ├── interface.go                 # Store contract (results, tasks, dedup)
│   │   ├── sqlite.go                    # SQLiteStore result operations
│   │   ├── task_store.go                # SQLiteStore task operations
│   │   └── migration.go                 # schema and indexes
│   ├── crawler/
│   │   ├── orchestrator/
│   │   │   ├── orchestrator.go          # single-scrape orchestration
│   │   │   └── validate.go              # validateURL
│   │   ├── fetcher/
│   │   │   ├── interface.go             # Fetcher interface and FetchOptions
│   │   │   ├── http.go                  # HTTPFetcher
│   │   │   ├── browser.go               # BrowserFetcher (chromedp, Edge/Chrome)
│   │   │   ├── job_windows.go           # Windows Job Object process-tree cleanup
│   │   │   └── job_other.go             # non-Windows no-op
│   │   ├── extractor/
│   │   │   ├── interface.go             # Extractor and optional capability interfaces
│   │   │   ├── registry.go              # Register / Match / All
│   │   │   ├── base.go                  # shared helpers
│   │   │   └── sites/
│   │   │       ├── cnhnb/               # Huinong (CNY/jin)
│   │   │       └── roujiaosuo/          # Roujiaosuo (CNY/ton)
│   │   ├── pipeline/                    # 5-step cleaning pipeline
│   │   └── middleware/
│   │       └── ratelimit.go             # per-site rate limiter
│   ├── task/
│   │   └── expand.go                    # request-to-URL expansion (shared by CLI and API)
│   ├── geo/
│   │   └── provinces.go                 # province alias normalization
│   └── model/
│       ├── page.go                      # Page
│       ├── result.go                    # ScrapeResult / FieldResult / FieldError / ResultMeta
│       └── task.go                      # Task / TaskStatus / CrawlRequest
├── docs/
│   ├── architecture.en.md               # this document
│   └── dev-plan.en.md                   # development plan
└── LICENSE
```

## 3. Contracts and Configuration

- [Extractor](../internal/crawler/extractor/interface.go) handles URL matching, fetcher selection, base pacing, optional authentication, and field extraction. `SiteNamer`, `ProvinceURLBuilder`, and `CategoryURLBuilder` are optional capability interfaces.
- [HTTPFetcher](../internal/crawler/fetcher/http.go) supports headers, cookies, and per-request timeouts. It defaults to a 30-second timeout and a 10 MiB body limit.
- [BrowserFetcher](../internal/crawler/fetcher/browser.go) launches Edge or Chrome, resolves the DevTools WebSocket URL from `/json/version`, and cleans up process trees on Windows via a Job Object. A mutex serializes browser operations. The fetcher waits for a visible selector or, when unset, a ready `body`. Only the timeout option applies per request.
- The [default pipeline](../internal/crawler/pipeline/pipeline.go) runs cleaning, content validation, field validation, type conversion, and normalization. Content validation flags non-empty HTML under 100 bytes. Keyword filtering requires explicit patterns.
- [Store](../internal/store/interface.go) provides a common interface for result and task persistence. The [scheduler](../internal/service/scheduler.go) invokes the orchestrator through a single-method executor interface.
- [Configuration](../config/config.go) layers built-in defaults, [YAML settings](../config.yaml), and explicit [fetcherd](../cmd/fetcherd/main.go) flags, in that order. Browser keys are `headless`, `exec_path`, `wait_selector`, and `timeout`.

## 4. Data Model

[CrawlRequest](../internal/model/task.go) expands into one task per URL. Both sites accept `category`, and Roujiaosuo falls back to keyword search. Nationwide category queries can omit `province`. Default-product runs require a province or `all_provinces: true`. Empty expansions return HTTP 400.

[ScrapeResult](../internal/model/result.go) stores extracted fields, metadata, and field errors. Each URL maps to one current record referenced by `tasks.result_id` and updated on subsequent scrapes.

## 5. Execution Flows

### 5.1 Orchestrator.Execute

```text
validateURL → Match Extractor → per-site rate limit (jitter) → auth (if needed)
→ select Fetcher → fetch → Extract → Pipeline cleaning → assemble ScrapeResult
```

Callers should inspect both the returned error and `result.Errors`. Validation, routing, rate-limit waits, authentication, and fetch failures return an error. Extraction and pipeline issues are recorded on the result.

### 5.2 Scheduler.Run

1. Reset interrupted `running` tasks to `pending` on startup, then poll immediately and at the configured interval in priority order.
2. Reserve a concurrency slot and the URL before marking a task `running`. Competing tasks for the same URL remain pending for later polls within that scheduler.
3. Reuse a non-expired, visible, successful result only when it covers all requested fields. Otherwise, acquire a per-site slot before execution. CLI batch jobs use a fixed two-second interval. The service uses `scheduler.site_interval`. The orchestrator adds a separate randomized delay.
4. Validate and persist new results. Both reuse and fresh writes require a real `result_id` to mark a task `done`. Execution, validation, persistence, or lookup errors mark the task `failed`.

### 5.3 HTTP API

| Method | Path | Description |
|--------|------|-------------|
| POST | `/api/crawl` | Expand a semantic request and enqueue tasks |
| POST | `/api/tasks` | Enqueue a single URL task |
| GET | `/api/tasks` | List tasks (`?status=&limit=`, default status `pending`) |
| GET | `/api/tasks/{id}` | Fetch a single task |
| GET | `/api/results` | Query results by `?url=` or paginate with `offset` and `limit` (defaults 0 and 20) |
| GET | `/api/sites` | Return sites, categories, and provinces |
| GET | `/api/status` | Return active task count, last poll time, and error |
| GET | `/` | Serve the embedded dashboard |

## 6. SQLite Persistence

The [schema and indexes](../internal/store/migration.go) define `tasks` and `scrape_results`. [SQLiteStore](../internal/store/sqlite.go) uses WAL mode with a five-second busy timeout and JSON-encoded fields, metadata, and errors. Re-saving a URL preserves its ID and creation time, clears the soft-delete flag, and updates `updated_at`, which determines the TTL. Listings sort by `updated_at DESC, id DESC`.

## 7. Key Design Decisions

| Decision | Rationale |
|----------|-----------|
| Field names only in requests | Page changes stay isolated inside extractors |
| Registry and `init()` self-registration | New sites can reuse the core orchestration logic |
| Optional capability interfaces | Type assertions keep the core contract small |
| Executor interface in Scheduler | Decouples scheduling from execution for testability |
| Manual browser launch and Job Object | Addresses Edge and chromedp compatibility on Windows and enables process-tree cleanup |
| `tasks` table as source of truth | Pending work survives restarts and interrupted tasks can run again |
| Pipeline content checks | Separates URL format checks from response-body quality checks |

## 8. Adding a Site

1. Create a subpackage under `internal/crawler/extractor/sites/` (for example, `sites/your_site/`).
2. Implement `Extractor`, plus `ProvinceURLBuilder` or `CategoryURLBuilder` if province or category expansion is needed.
3. Call `extractor.Register(&YourExtractor{})` in `init()`.
4. Add blank imports in both `cmd/fetcher` and `cmd/fetcherd`.
5. Add real page fixtures under `testdata/` and cover parsing with tests.

## 9. Dependencies

```text
github.com/PuerkitoBio/goquery   # HTML selector parsing
github.com/chromedp/chromedp     # Headless browser driver
golang.org/x/sys                 # Windows Job Object process-tree cleanup
gopkg.in/yaml.v3                 # YAML config parsing
modernc.org/sqlite               # Pure-Go SQLite driver
```

## 10. Planned

- **Two-level scraping (list → detail)** would use a `ListExtractor`. Both current sites extract directly from listing pages.
- **Additional middleware** includes caching, proxy rotation, retry policies, and structured logging. Only the per-site `RateLimiter` is active today.
- **BrowserFetcher tab/session pool** would allow concurrent work. The current implementation serializes operations on a single browser context.
- **Timestamp persistence** would save and restore `ScrapeResult.Timestamp`. It currently reads back as the zero value.
- **Live SPA integration and acceptance** is pending. The BrowserFetcher framework and driver tests are in place, and end-to-end verification requires a live SPA site.
