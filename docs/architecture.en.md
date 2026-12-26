# FGDigitalFetcher — Architecture

> This document describes the **implemented** architecture, directory layout, contracts, and data models. Design divergences and unimplemented items are listed under Planned at the end.

## 0. Positioning and Goals

FGDigitalFetcher is a Go scraping service for agricultural market prices (Huinong and Roujiaosuo). It persists results to SQLite and exposes an HTTP API plus a local dashboard.

- **Self-contained service**: built-in HTTP API and resident `Scheduler` with no external scheduler dependency
- **Periodic collection and history**: persisted scrape schedules create recurring tasks, and every successful sample is retained as a history snapshot
- **Semantic fields**: callers pass field names (`price_list`, `avg_price`); selectors stay inside each site's `Extractor`
- **Modular extension**: decoupled via interfaces and a registry so new sites avoid core edits
- **Dual fetch modes**: direct HTTP for server-rendered pages and headless browser (`chromedp` with Edge/Chrome) for JS-rendered pages
- **Automatic retry and export**: transient HTTP failures use bounded exponential backoff, and current or historical results export as CSV, JSON, or JSONL
- **Single-node pragmatism**: single-file SQLite, per-site scheduling slots, and per-request pacing

## 1. Architecture Overview

```mermaid
flowchart TB
    subgraph CMD["Entrypoints"]
        cli["cmd/fetcher<br/>one-shot CLI / export"]
        daemon["cmd/fetcherd<br/>resident service"]
    end

    subgraph Service["Service layer"]
        api["HTTP API<br/>tasks / results / history / schedules / status<br/>+ dashboard (dashboard.html)"]
        sc["Scheduler (resident)<br/>poll tasks and due schedules → enqueue / claim → execute concurrently → write back"]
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

The CLI expands targets and invokes the orchestrator directly (optionally writing to SQLite). `fetcherd` enqueues tasks in SQLite, where the scheduler handles deduplication, result persistence, and status updates.

## 2. Directory Layout

```text
FGDigitalFetcher/                        # project root
├── cmd/
│   ├── fetcher/
│   │   ├── main.go                      # one-shot CLI (--site/--province/--category/--search/--url)
│   │   └── export.go                    # current/history export (CSV, JSON, JSONL)
│   └── fetcherd/
│       └── main.go                      # resident service entry (HTTP API + Scheduler)
├── config/
│   └── config.go                        # Config struct, defaults, and YAML loader
├── config.yaml                          # sample configuration
├── internal/
│   ├── service/
│   │   ├── service.go                   # Service lifecycle (wires store, scheduler, orchestrator)
│   │   ├── scheduler.go                 # resident Scheduler, executor interface, process counters
│   │   ├── httpapi.go                   # HTTP routes and embedded dashboard handler
│   │   ├── schedules.go                 # schedule HTTP handlers
│   │   └── dashboard.html               # embedded dashboard UI
│   ├── store/
│   │   ├── interface.go                 # Store contract (results, history, tasks, schedules)
│   │   ├── sqlite.go                    # SQLiteStore result operations
│   │   ├── export.go                   # read-only SQLite export stream
│   │   ├── history.go                   # successful-result history queries
│   │   ├── schedules.go                 # plans, due dispatch, and task links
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
│       ├── schedule.go                  # Schedule / triggers and next run
│       └── task.go                      # Task / TaskStatus / CrawlRequest
├── docs/
│   ├── architecture.en.md               # this document
│   └── dev-plan.en.md                   # development plan
└── LICENSE
```

## 3. Contracts and Configuration

- [Extractor](../internal/crawler/extractor/interface.go) handles URL matching, fetcher selection, base pacing, optional authentication, and field extraction. `SiteNamer`, `ProvinceURLBuilder`, and `CategoryURLBuilder` are optional capability interfaces.
- [HTTPFetcher](../internal/crawler/fetcher/http.go) supports headers, cookies, and per-request timeouts. It defaults to a 30-second total timeout including retries and backoff and a 10 MiB body limit. Transient network errors and HTTP 408/429/500/502/503/504 are retried up to `max_retries` times with exponential backoff starting at `retry_base_delay`, using the greater of the computed delay and `Retry-After`. Retrying stops if one computed delay exceeds 30 seconds; `max_retries: 0` disables retries.
- [BrowserFetcher](../internal/crawler/fetcher/browser.go) launches Edge or Chrome, resolves the DevTools WebSocket URL from `/json/version`, and cleans up process trees on Windows via a Job Object. A mutex serializes browser operations. The fetcher waits for a visible selector or, when unset, a ready `body`. Only the timeout option applies per request.
- The [default pipeline](../internal/crawler/pipeline/pipeline.go) runs cleaning, content validation, field validation, type conversion, and normalization. Content validation flags non-empty HTML under 100 bytes. Keyword filtering requires explicit patterns.
- [Store](../internal/store/interface.go) provides a common interface for result, history, task, and schedule persistence. The [scheduler](../internal/service/scheduler.go) invokes the orchestrator through a single-method executor interface.
- [Configuration](../config/config.go) layers built-in defaults, [YAML settings](../config.yaml), and explicit [fetcherd](../cmd/fetcherd/main.go) flags, in that order. HTTP retries are controlled by `server.max_retries` (default 2) and `server.retry_base_delay` (default 2 seconds), both of which must be non-negative. Browser keys are `headless`, `exec_path`, `wait_selector`, and `timeout`.

## 4. Data Model

[CrawlRequest](../internal/model/task.go) expands into one task per URL. Both sites accept `category`, and Roujiaosuo falls back to keyword search. Nationwide category queries can omit `province`. Default-product runs require a province or `all_provinces: true`. Empty expansions return HTTP 400.

[ScrapeResult](../internal/model/result.go) stores extracted fields, metadata, and field errors. Each URL maps to one stable current record in `scrape_results`, referenced by `tasks.result_id` and updated on subsequent scrapes. Every successful sample also appends a `result_history` row that may identify the task that produced it. Reads restore `Timestamp` from the newest history row's `captured_ns`; when an old record has no history, it falls back to `updated_at` without inventing backfilled history.

A schedule stores one flat crawl request and exactly one trigger: `every` in Go duration format, at least one second (with the first run at `now+every`), or `daily_at` in `HH:MM` on the server's local clock. Due schedules expand into ordinary scrape tasks, while `scheduled_tasks` retains the task's association with its schedule and scheduled slot.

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
3. Each poll also checks due, unpaused schedules. Multiple missed slots coalesce into one execution; if that schedule already has a pending or running task, the overlapping run is skipped. A due schedule creates its tasks and `scheduled_tasks` rows and advances `next_run` in one transaction.
4. Ad hoc tasks reuse a non-expired, visible, successful result only when it covers all requested fields. Periodic samples bypass the URL TTL so every due sample performs a real scrape. A cache hit for an ad hoc task does not append history.
5. Validate scraped results first. On success, the current result, history snapshot, and completed task state are written in one transaction. Both periodic samples and fresh scrapes require a real `result_id` to mark a task `done`. Execution, validation, persistence, or lookup errors mark the task `failed`.

CLI batch jobs use a fixed two-second interval. The service uses `scheduler.site_interval`. The orchestrator adds a separate randomized delay.

The scheduler maintains process-local cumulative task counters: completed real scrapes increment `fetched`, ad hoc cache hits increment `cached`, and failures increment `failed`. The counters are not stored in SQLite and reset when the process restarts; `GET /api/status` returns them as `totals {fetched,cached,failed}`.

```mermaid
sequenceDiagram
    participant API as HTTP API
    participant SCH as Scheduler
    participant DB as SQLite
    participant ORC as Orchestrator
    participant SITE as Target site

    API->>DB: POST /api/schedules saves schedule and next_run
    loop scheduling poll
        SCH->>DB: Find due, unpaused schedules
        DB-->>SCH: Due schedules
        SCH->>DB: Coalesce missed slots and advance next_run in one transaction
        alt Previous batch still active
            DB-->>SCH: Commit without adding tasks
        else Ready to collect
            SCH->>DB: Insert tasks and scheduled_tasks, then commit
            DB-->>SCH: Pending task (periodic-sample marker)
            SCH->>ORC: Execute(url, fields)
            ORC->>SITE: Fetch
            SITE-->>ORC: Page
            ORC-->>SCH: ScrapeResult
            SCH->>DB: Transaction: update scrape_results + append result_history + complete task
            DB-->>SCH: Commit
        end
    end
    Note over SCH,DB: Periodic samples bypass URL TTL. Ad hoc cache hits add no snapshots
```

### 5.3 HTTP API

| Method | Path | Description |
|--------|------|-------------|
| POST | `/api/crawl` | Expand a semantic request and enqueue tasks |
| POST | `/api/tasks` | Enqueue a single URL task |
| GET | `/api/tasks` | List tasks (`?status=&limit=`, default status `pending`) |
| GET | `/api/tasks/{id}` | Fetch a single task |
| POST | `/api/tasks/{id}/retry` | Re-enqueue only a `failed` task under the same ID; returns `202 {"task_id": id}`, 404 when missing, and 409 for other statuses |
| GET | `/api/results` | Query results by `?url=` or paginate with `offset` and `limit` (defaults 0 and 20) |
| GET | `/api/history` | Query successful scrape history with optional `url`, `from`, and `until` (RFC3339, interval `[from, until)`), paginated with `offset` and `limit` |
| POST | `/api/schedules` | Create a schedule from a flat crawl request plus exactly one trigger, `every` or `daily_at` |
| GET | `/api/schedules` | List schedules |
| PATCH | `/api/schedules/{id}` | Pause or resume a schedule with `{"paused": bool}` |
| DELETE | `/api/schedules/{id}` | Delete a schedule and stop future dispatch; already pending tasks are unaffected |
| GET | `/api/sites` | Return sites, categories, and provinces |
| GET | `/api/status` | Return active task count, last poll time and error, plus process-local `totals {fetched,cached,failed}` |
| GET | `/` | Serve the embedded dashboard |

The scheduler writes a structured log entry for each completed or failed task, including the task and schedule IDs, cache hit, failure flag, and elapsed time.

### 5.4 Data Export

`fetcher export` streams each URL's current result through one read-only SQLite query. It also accepts older databases without a history table. With `--history`, it exports successful history instead, optionally filtered by exact `--url` and `--site cnhnb|roujiaosuo|all`. `--from` and `--until` accept RFC3339, define the `[from, until)` interval, and require `--history`.

`--format csv|json|jsonl` selects the format (default JSON). Output goes to stdout unless `--output` names a file; file output writes a temporary file in the destination directory before renaming it and rejects replacing the input database. CSV expands `price_list` and `item_list` into rows, while JSON and JSONL contain complete `ScrapeResult` objects.

For CNHNB, `date` uses the first valid `collectDate` in the market list, converted from Unix milliseconds to UTC+8. Missing or invalid source dates fall back to the server date. `Timestamp` records when the fetch pipeline finished.

## 6. SQLite Persistence

The [schema and indexes](../internal/store/migration.go) define `tasks` and `scrape_results`, then add `schedules`, `scheduled_tasks`, and `result_history` through additive migrations. Existing databases only gain tables; no history or schedule records are fabricated. [SQLiteStore](../internal/store/sqlite.go) uses WAL mode with a five-second busy timeout and JSON-encoded fields, metadata, and errors.

`scrape_results` keeps one stable current record per URL. Re-saving preserves its ID and creation time, clears the soft-delete flag, and updates `updated_at`, which determines the TTL. Listings sort by `updated_at DESC, id DESC`. A result with no field errors and at least one extracted field counts as successful, updating the current record and appending a snapshot with `captured_ns` to `result_history`. History rows allow a null `task_id`, so successful writes from the CLI, API, or outside tasks can also be recorded. For scheduler tasks, the current-result update, history append, and task-completion write commit in the same transaction.

```mermaid
erDiagram
    schedules |o--o{ scheduled_tasks : "plan and slot"
    tasks ||--o| scheduled_tasks : "task link"
    scrape_results |o--o{ tasks : "result_id"
    tasks |o--o| result_history : "optional task_id"
    scrape_results ||--o{ result_history : "same URL"
```

The relationships express logical ownership, and the SQLite tables declare no foreign-key constraints; both `tasks.result_id` and `result_history.task_id` are nullable. Current results and history associate by URL, and history never overwrites the stable current-result row.

## 7. Key Design Decisions

| Decision | Rationale |
|----------|-----------|
| Field names only in requests | Page changes stay isolated inside extractors |
| Registry and `init()` self-registration | New sites can reuse the core orchestration logic |
| Optional capability interfaces | Type assertions keep the core contract small |
| Executor interface in Scheduler | Decouples scheduling from execution for testability |
| HTTP retries have count and per-wait limits | Absorbs transient failures while bounding task blocking and retry storms |
| Plans linked to tasks through a join table | Definitions persist long term while execution reuses the common task queue and concurrency controls |
| Successful result and history share a transaction | Keeps the current value, history snapshot, and task completion consistent |
| Periodic samples bypass TTL | Separates fixed-interval observations from cache reuse for ad hoc queries |
| Export writes a temporary file before renaming the destination | Reuses current/history semantics and avoids partial output or overwriting the input database |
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
- **Additional middleware** includes proxy rotation and similar concerns. Only the per-site `RateLimiter` is active today; HTTP retries live in `HTTPFetcher`, and result caching is handled by the scheduler.
- **BrowserFetcher tab/session pool** would allow concurrent work. The current implementation serializes operations on a single browser context.
- **Live SPA integration and acceptance** is pending. The BrowserFetcher framework and driver tests are in place, and end-to-end verification requires a live SPA site.
