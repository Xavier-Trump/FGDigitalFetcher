# FGDigitalFetcher — Architecture

> [简体中文](architecture.md) | English
>
> This document describes the implemented architecture, directory layout, contracts, data model, and operating boundaries from bounded traversal in v1.2 through the single-coordinator multi-worker design in v2.0. Future work is listed under Planned at the end.

## 0. Positioning and Goals

FGDigitalFetcher is a Go service for collecting public structured data from Huinong, Roujiaosuo, and a dynamic practice page. It runs as a single process by default and can also use one coordinator to dispatch page fetches to multiple workers.

- **Single-node mode** uses the default `fetcherd` for scheduling, HTTP/browser retrieval, SQLite persistence, an HTTP API, and a local dashboard
- **Distributed mode** has `fetcherd --distributed` exclusively own SQLite, scheduling, extraction, and archiving while `fetcherd worker` processes perform HTTP or browser retrieval
- **Bounded list traversal** lets Roujiaosuo mall search pages use explicit page and detail limits. Service tasks persist their cursor in `task_options` and resume from the last completed boundary after restart
- **Semantic fields** let callers request field names while selectors and site capabilities stay inside each Extractor
- **Dual fetch modes** use `net/http` for server-rendered pages and local Edge/Chrome for dynamic pages with a request-specific readiness selector
- **Collection operations** cover persistent schedules, successful history, failed-task requeue, current/history export, compressed page archives, offline replay, and per-site health signals
- **Resource controls** combine site pacing, bounded retries, serialized browser access, in-memory page leases, and a single-coordinator boundary

The current implementation spans the following versions.

| Version | Implemented capability | Main boundary |
|---------|------------------------|---------------|
| v1.2 | Roujiaosuo paginated lists and merged details, with service-task checkpoints in `task_options.checkpoint` | Only Roujiaosuo `/mall/search.php`, with a limit of 100 for each counter |
| v1.3 | `https://quotes.toscrape.com/scroll` integration, per-request browser wait selectors, and a dedicated tab for each fetch | One fetch executes at a time per browser instance |
| v1.4 | Optional gzip JSON page archives, retention cleanup, and `fetcher replay` | Archive files live outside SQLite, and replay uses no network or database |
| v1.5 | Site collection quality, counts, and warnings exposed through `GET /api/status` for the dashboard | Health data is process-local memory |
| v2.0 | One coordinator plus HTTP/browser workers, Bearer authentication, page leases, heartbeat, timeout reassignment, and stale-result rejection | Single-primary coordinator, leader election outside the current model, exclusive coordinator ownership of SQLite and archives |

## 1. Architecture Overview

```mermaid
flowchart TB
    subgraph Entry["Entrypoints"]
        cli["cmd/fetcher<br/>one-shot CLI / export / replay"]
        standalone["cmd/fetcherd<br/>default single-node service"]
        coordinator["cmd/fetcherd --distributed<br/>coordinator"]
        worker["cmd/fetcherd worker<br/>independent fetch node"]
    end

    subgraph Service["Service layer"]
        api["HTTP API + dashboard<br/>public /api/ and internal /internal/worker/"]
        scheduler["Scheduler<br/>tasks / schedules / concurrency / pacing"]
        cluster["Cluster<br/>worker table and in-memory page leases"]
    end

    subgraph Crawler["Crawler layer"]
        orch["Orchestrator<br/>single page or Roujiaosuo list-to-detail traversal"]
        subgraph Fetch["Fetch adapters"]
            localFetch["local HTTP / Browser Fetcher"]
            remoteFetch["Remote Fetcher proxy"]
            workerFetch["worker-local HTTP / optional Browser Fetcher"]
        end
        extract["ExtractorRegistry<br/>routing / selectors / optional traversal"]
        pipe["Pipeline<br/>clean → content check → field check → transform → normalize"]
        orch -->|single-node mode| localFetch
        orch -->|coordinator mode| remoteFetch
        orch --> extract
        orch --> pipe
    end

    subgraph Store["Persistence and files"]
        sqlite[("SQLite<br/>tasks + task_options + schedules +<br/>scrape_results + history")]
        archive[("Archive directory<br/>one gzip JSON file per page")]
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
    orch -->|when archiving is enabled| archive
    remoteFetch -->|register pending page| cluster
    cluster -->|deliver page or cancel| remoteFetch
    worker -->|POST /internal/worker/*<br/>Bearer FG_WORKER_TOKEN| cluster
    cluster -->|job and status| worker
    worker --> workerFetch
```

In standalone mode, `fetcherd` wires local HTTP/Browser Fetchers, SQLite, and the Scheduler together. In distributed mode, the coordinator continues to run the API, Scheduler, Orchestrator, Extractor, Pipeline, and archive logic, replacing only the layer that obtains page bytes with the Remote Fetcher. Workers do not open the database or perform extraction, cleaning, history writes, or scheduling.

Requests between nodes carry the task URL, fetch kind, wait selector, retry settings, and page result. They do not carry database locations, request headers, or cookies. The coordinator delivers a page reply only through the matching lease, so stale or duplicate replies cannot enter the result-writing path.

## 2. Directory Layout

```text
FGDigitalFetcher/                        # project root
├── cmd/
│   ├── fetcher/
│   │   ├── main.go                      # one-shot CLI, traversal flags, optional --archive-dir
│   │   ├── export.go                    # current/history export (CSV, JSON, JSONL)
│   │   └── replay.go                    # read and replay one archive as offline JSON
│   └── fetcherd/
│       ├── main.go                      # standalone/coordinator entry and archive cleanup
│       └── worker.go                    # worker flags, token lookup, and startup
├── config/
│   └── config.go                        # Config, defaults, YAML loading, and validation
├── config.yaml                          # sample configuration
├── internal/
│   ├── service/
│   │   ├── service.go                   # Service wiring, lifecycle, and cluster routes
│   │   ├── scheduler.go                 # dispatch, execution, reuse, and task counters
│   │   ├── httpapi.go                   # public /api/ routes and dashboard entry
│   │   ├── schedules.go                 # schedule HTTP handlers
│   │   ├── health.go                    # site quality counters, baselines, and warnings
│   │   ├── cluster.go                   # internal routes, Bearer check, workers, and leases
│   │   ├── worker.go                    # worker claim, heartbeat, fetch, and reply loop
│   │   └── dashboard.html               # embedded dashboard
│   ├── store/
│   │   ├── interface.go                 # Store contract
│   │   ├── sqlite.go                    # SQLiteStore result operations
│   │   ├── export.go                    # read-only streaming export
│   │   ├── history.go                   # successful-history queries
│   │   ├── schedules.go                 # plans, due dispatch, and task links
│   │   ├── task_store.go                # task state, transactions, and recovery
│   │   ├── checkpoint.go                # task_options checkpoint load/save
│   │   ├── archive.go                   # gzip JSON archive, validation, decode, cleanup
│   │   └── migration.go                 # schema and indexes
│   ├── crawler/
│   │   ├── orchestrator/
│   │   │   ├── orchestrator.go          # single-page fetch, archive, and offline Replay
│   │   │   ├── traversal.go             # list pagination, detail merge, checkpoint progress
│   │   │   └── validate.go              # URL validation
│   │   ├── fetcher/
│   │   │   ├── interface.go             # Fetcher, FetchOptions, and WaitSelector
│   │   │   ├── http.go                  # HTTPFetcher and bounded retries
│   │   │   ├── browser.go               # chromedp, separate tabs, per-instance semaphore
│   │   │   ├── job_windows.go           # Windows Job Object process tree
│   │   │   └── job_other.go             # fallback for other platforms
│   │   ├── extractor/
│   │   │   ├── interface.go             # Extractor and optional capability contracts
│   │   │   ├── registry.go              # Register / Match / All
│   │   │   ├── base.go                  # shared helpers
│   │   │   ├── quotes.go                # dynamic practice page, browser selector, fields
│   │   │   └── sites/
│   │   │       ├── cnhnb/               # Huinong (CNY/jin)
│   │   │       └── roujiaosuo/          # Roujiaosuo lists, pagination, details
│   │   ├── pipeline/                    # five-step cleaning and validation
│   │   └── middleware/
│   │       └── ratelimit.go             # per-site limiter
│   ├── task/
│   │   └── expand.go                    # semantic request expansion and default fields
│   ├── geo/
│   │   └── provinces.go                 # province alias normalization
│   └── model/
│       ├── page.go                      # Page
│       ├── result.go                    # ScrapeResult / FieldResult / ResultMeta
│       ├── schedule.go                  # Schedule and trigger times
│       ├── task.go                      # Task / TaskStatus / CrawlRequest
│       └── traversal.go                 # Traversal bounds and applicability checks
├── docs/
│   ├── architecture.md                  # Chinese architecture
│   ├── architecture.en.md               # this document
│   ├── dev-plan.md                      # development plan
│   └── dev-plan.en.md                   # English development plan
└── LICENSE
```

## 3. Contracts and Configuration

- [Traversal](../internal/model/traversal.go) declares `max_pages` and `max_details`, both in the range `0`–`100`. Traversal is enabled when `max_pages > 1` or `max_details > 0`. The current implementation accepts only the public Roujiaosuo mall search endpoint `/mall/search.php` and requires `item_list` in the requested fields. At most `max(max_pages, 1)` list pages and `max_details` details are fetched. A product link is collected once, and advancement stops when a page adds no items, the next page repeats the current page, or the site's page count is reached.
- [Extractors](../internal/crawler/extractor/interface.go) handle URL matching, Fetcher choice, base pacing, optional authentication, field extraction, and optional capabilities. `SiteNamer`, `ProvinceURLBuilder`, and `CategoryURLBuilder` support semantic expansion and site queries. A dynamic extractor supplies a readiness selector that follows each fetch request into the browser.
- The [Orchestrator](../internal/crawler/orchestrator/orchestrator.go) runs the single-page flow for ordinary URLs and enters [traversal orchestration](../internal/crawler/orchestrator/traversal.go) for enabled tasks. Traversal uses `NextPage` and `DetailURL`. List pages and detail links pass through the same URL/site restrictions, pacing, fetch, archive, extraction, and pipeline stages.
- [HTTPFetcher](../internal/crawler/fetcher/http.go) supports headers, cookies, and per-request timeouts. Its default total timeout is 30 seconds including retries and backoff, with a 10 MiB response limit. Transient network failures and HTTP 408/429/500/502/503/504 retry up to `max_retries` times with exponential backoff starting at `retry_base_delay`. Each wait uses the greater of computed backoff and `Retry-After`, and retries stop when one computed wait exceeds 30 seconds.
- [BrowserFetcher](../internal/crawler/fetcher/browser.go) launches Edge or Chrome and resolves the DevTools WebSocket URL from `/json/version`. Each fetch creates a separate tab from the browser context and waits for visibility using the precedence of request selector, configured selector, then `body`. Cancellation closes the current tab without invalidating the shared browser context. A single-slot semaphore serializes fetches within each `BrowserFetcher` instance. Windows reclaims the browser process tree through a Job Object.
- The [Pipeline](../internal/crawler/pipeline/pipeline.go) runs cleaning, content validation, field validation, type conversion, and normalization. Content validation flags non-empty HTML below 100 bytes. Keyword filtering requires explicit rules.
- [Store](../internal/store/interface.go) provides result, history, task, schedule, and traversal-checkpoint operations. The [Scheduler](../internal/service/scheduler.go) calls the Orchestrator through an executor interface. For service tasks with traversal enabled, it supplies the task ID, checkpoint store, and cross-page site limiter.
- [Task options and checkpoints](../internal/store/checkpoint.go) exist only for traversal-enabled tasks. Traversal saves a JSON checkpoint after each completed list page or detail. On success, checkpoint clearing, current-result update, history append, and `done` status commit in one transaction. Failed or interrupted work retains its last completed boundary for retry or restart.
- The [archive store](../internal/store/archive.go) is invoked by the Orchestrator after a page fetch succeeds and before extraction. Each page becomes a separate `.json.gz` file containing the version, capture time, URL, status code, content type, and raw HTML. Headers, cookies, and retry metadata are excluded. Writes use a same-directory temporary file, sync, and rename.
- [Health tracking](../internal/service/health.go) accumulates per-site success/failure counts, consecutive failures, checked and missing fields, average latency, recent item counts, and warnings inside the Scheduler. TTL cache hits are not counted as new samples. The data lives only in the current process.
- [Cluster](../internal/service/cluster.go) tracks worker heartbeats, Busy and Browser capabilities, and active in-memory page leases. The [worker client](../internal/service/worker.go) claims and executes one task at a time. Internal requests use `Authorization: Bearer <FG_WORKER_TOKEN>`.
- [Configuration](../config/config.go) layers built-in defaults, YAML values, and explicit CLI flags. HTTP retries use `server.max_retries` (default 2) and `server.retry_base_delay` (default 2 seconds). An empty `store.archive_dir` disables archiving, and a zero `store.archive_retention` keeps files indefinitely. Distributed mode is enabled exclusively through the `--distributed` flag. Both the coordinator and workers read `FG_WORKER_TOKEN` from the environment because no token flag is exposed.

The current distributed lease is fixed at 15 seconds, and a worker renews roughly every 5 seconds while fetching and returning a page. These values are not public configuration options. `fetcherd worker` accepts `--coordinator`, `--name`, and optional `--browser`. A node name contains 1–64 characters from letters, digits, dot, underscore, and hyphen, starting with a letter or digit.

## 4. Data Model

[CrawlRequest](../internal/model/task.go) is a semantic request for a site, province, and category or keyword, optionally with `max_pages` and `max_details`. The task expander creates one [Task](../internal/model/task.go) per target URL. Both market sites accept `category`, and Roujiaosuo supports keyword fallback. Nationwide category queries can omit a province, while default-product queries require a province or `all_provinces: true`. Empty expansion returns HTTP 400 from the public API. For Roujiaosuo traversal, enqueue writes `task_options(max_pages, max_details)`. Its `checkpoint` starts empty and is maintained during scheduled execution.

[ScrapeResult](../internal/model/result.go) contains field values, metadata, and field errors. `ResultMeta` also carries `PagesFetched`, `DetailsFetched`, fetch type, timing, and retry count. Each URL has one stable current row in `scrape_results`, referenced by `tasks.result_id`. Every successful sample appends a `result_history` row.

A schedule stores one flat crawl request and exactly one trigger, either Go-duration `every` of at least one second or server-local `daily_at` in `HH:MM`. Due schedules expand into ordinary tasks, and `scheduled_tasks` preserves the association with the schedule and slot.

Archives are files outside SQLite. Version 1 has the logical shape `{version, captured_at, page: {url, status_code, content_type, raw_html}}`. Archiving does not write task or history rows, and no database column links to an archive. The file and extractor routing provide enough information for offline replay.

Health counters, worker state, and page leases have no persistent entity. A process restart clears health and leases, requiring workers to claim again. SQLite still restores tasks and traversal boundaries.

## 5. Execution Flows

### 5.1 Orchestrator.Execute

The ordinary page path follows.

```text
validateURL → Match Extractor → per-site pacing with jitter → auth (if needed)
→ select Fetcher → fetch → optional archive → Extract → Pipeline → assemble ScrapeResult
```

With Traversal enabled, a Roujiaosuo search URL enters the list-to-detail flow.

1. Read completed page count, collected items, and the next list URL from `task_options.checkpoint`. Without a checkpoint, start from the original URL.
2. Fetch list pages, extract `item_list`, `pages`, and current-page data, normalize product links, and deduplicate detail URLs.
3. Save a checkpoint after each list page. The next URL is derived from the site's page count and current page. Repeated pages, pages with no new items, and the `max_pages` limit stop further list advancement.
4. Fetch items that do not yet contain `detail` until successful detail fetches reach `max_details`, saving a checkpoint after each completed detail.
5. Merge details into their matching list entries and return a `ScrapeResult` whose `item_list` contains the merged data. A successful service-task commit clears the checkpoint. The CLI provides no checkpoint store and completes traversal within one invocation.

The dynamic practice page `https://quotes.toscrape.com/scroll`, optionally with a trailing slash, uses an extractor that selects the browser and sets `.quotes .quote .text` as its readiness selector. `FetchOptions.WaitSelector` carries that selector to a local or remote `BrowserFetcher`. Independent tabs and the per-instance single-slot semaphore make cancellation and reuse work while limiting each instance to one active fetch.

Callers inspect both the returned `error` and `result.Errors`. Validation, routing, pacing, authentication, fetch, or archive failures return an error. Extraction and pipeline issues are recorded on the result.

### 5.2 Scheduler.Run

1. At startup, interrupted `running` tasks become `pending`. Existing traversal checkpoints remain, so resumed work continues from its last completed list page or detail boundary.
2. Each poll dispatches due schedules and claims pending tasks by priority. The scheduler reserves a concurrency slot and URL before marking a task `running`. Other tasks for the same URL wait in the queue within this scheduler.
3. Multiple missed schedule slots coalesce into one execution. A schedule with a pending or running task skips the overlapping run. Task rows, `scheduled_tasks`, `task_options`, and schedule advancement commit in one transaction.
4. An ad hoc single-page task reuses a successful, unexpired result only when it covers every requested field and links the real `result_id`. Periodic tasks and traversal-enabled tasks bypass URL TTL and perform a real fetch.
5. For Traversal, the scheduler injects task bounds, the SQLite checkpoint adapter, and the cross-page site limiter. Every list page and detail respects the site interval.
6. After validation, the current result, history snapshot, task completion, and checkpoint clearing commit in one transaction. Periodic samples and fresh fetches must obtain a real `result_id`. Execution, validation, persistence, or lookup failure marks the task `failed` while retaining the latest completed checkpoint for retry.

CLI batch jobs use a fixed two-second interval. The service uses `scheduler.site_interval`, and the orchestrator adds a separate randomized delay. The scheduler maintains process-local `fetched`, `cached`, and `failed` counters that reset on restart.

```mermaid
sequenceDiagram
    participant API as HTTP API
    participant SCH as Scheduler
    participant DB as SQLite
    participant ORC as Orchestrator
    participant SITE as Target site

    API->>DB: POST /api/schedules stores plan and next_run
    loop scheduling poll
        SCH->>DB: Find due, unpaused schedules
        DB-->>SCH: Due schedules
        SCH->>DB: Coalesce slots, advance next_run, write tasks/options
        alt Previous batch still active
            DB-->>SCH: Skip enqueue for this round
        else Ready to collect
            DB-->>SCH: Pending task with schedule or periodic marker
            SCH->>ORC: Execute(url, fields, traversal)
            ORC->>SITE: Fetch one page, or traverse lists and details
            SITE-->>ORC: Page
            ORC-->>SCH: ScrapeResult
            opt Traversal enabled
                ORC->>DB: Save task_options.checkpoint after each page/detail
            end
            SCH->>DB: Transaction writes current, history, done, clears checkpoint
            DB-->>SCH: Commit
        end
    end
    Note over SCH,DB: Periodic samples and traversal bypass TTL. Cache hits add no history
```

The scheduler writes a structured log entry for each completed or failed task, including task and schedule IDs, cache status, failure flag, and elapsed time.

### 5.3 HTTP API

This table lists only public `/api/` endpoints. Internal distributed `/internal/worker/*` routes and authentication are described separately in 5.7.

| Method | Path | Description |
|--------|------|-------------|
| POST | `/api/crawl` | Expand a semantic request and batch-enqueue tasks, optionally with `max_pages` and `max_details` |
| POST | `/api/tasks` | Enqueue one URL task, optionally with traversal bounds |
| GET | `/api/tasks` | List tasks by `?status=&limit=` with `pending` as the default status |
| GET | `/api/tasks/{id}` | Read one task, including traversal bounds |
| POST | `/api/tasks/{id}/retry` | Re-enqueue only a `failed` task under its original ID. Returns `202 {"task_id": id}`, 404 when missing, and 409 for other statuses |
| GET | `/api/results` | Query one result with `?url=` or paginate with `offset` and `limit`, defaulting to 0 and 20 |
| GET | `/api/history` | Query successful history with optional `url`, `from`, and `until` using RFC3339 and `[from, until)`, plus `offset` and `limit` |
| POST | `/api/schedules` | Create a plan from a flat crawl request and exactly one trigger, `every` or `daily_at` |
| GET | `/api/schedules` | List schedules |
| PATCH | `/api/schedules/{id}` | Pause or resume with `{"paused": bool}` |
| DELETE | `/api/schedules/{id}` | Delete future dispatch for a schedule. Already pending tasks remain |
| GET | `/api/sites` | Return semantic sites with names, categories, and provinces |
| GET | `/api/status` | Return active tasks, poll state, process totals, and site health. Coordinator mode adds `cluster` |
| GET | `/` | Serve the embedded dashboard |

`totals {fetched,cached,failed}` contains process-lifetime counters, and `site_health` is a per-site array. In coordinator mode, `cluster` contains `waiting`, `leased`, `reassigned`, and worker entries with online, busy, capability, completion, and last-heartbeat data. Standalone mode omits `cluster`.

### 5.4 Data Export

`fetcher export` streams SQLite through read-only queries and supports older databases without the history table. It exports each URL's current result by default. With `--history`, it exports successful history and can filter by exact `--url` and `--site cnhnb|roujiaosuo|all`. `--from` and `--until` accept RFC3339, define `[from, until)`, and require `--history`.

`--format csv|json|jsonl` selects the output format, with JSON as the default. Output goes to stdout unless `--output` names a file. File output uses a same-directory temporary file before rename and rejects replacing the input database. CSV expands `price_list` and `item_list` into rows, while JSON and JSONL contain complete `ScrapeResult` objects.

`fetcher replay --file <archive> [--fields a,b]` reads and validates one gzip JSON archive, matches the current extractor by URL, runs extraction and the cleaning pipeline, and writes the resulting `ScrapeResult` as JSON to stdout. Without fields, it uses the URL's default fields. Field errors, missing fields, and unsupported archives exit non-zero. Replay preserves the archive's `captured_at` as the result time, performs no network access, opens no SQLite database, and does not replay traversal.

For CNHNB, `date` uses the first valid `collectDate` in the market list, converted from Unix milliseconds to UTC+8. If that date is missing or invalid, the extractor uses the local calendar date of capture. Replay reads the original capture time from the archive. `Timestamp` records when collection completed.

### 5.5 Page Archiving and Retention

Archiving is disabled by default. Standalone services and coordinators enable it with `store.archive_dir` or `fetcherd --archive-dir`. The one-shot CLI uses `fetcher --archive-dir`. When enabled, the Orchestrator saves each successfully fetched page before extraction. Ordinary market pages, Roujiaosuo list and detail pages, dynamic practice pages, and pages returned by workers to a coordinator all use this path.

Version 1 files use `.json.gz` and contain URL, HTTP status, content type, and raw HTML.

- Raw HTML is limited to 10 MiB, decoded records to 24 MiB, and compressed files to 25 MiB.
- Writes use a same-directory temporary file, gzip closure, file sync, and rename. Failures remove the temporary file.
- Reads verify a regular file whose identity remains stable while opening, complete gzip/JSON data, a supported version, and a non-zero capture time.
- With `archive_retention > 0`, the resident service periodically removes only self-owned files older than retention whose filename time and decoded capture time agree. Zero keeps files indefinitely.
- Cleanup ignores unknown names, symbolic links, and files whose payload fails validation.

The one-shot CLI writes with permanent retention when `--archive-dir` is supplied and runs no background cleanup.

### 5.6 Site Health and Anomaly Visibility

The scheduler updates health only for tasks that actually execute. Cache hits do not count again. Each `site_health` item contains `site`, `successes`, `failures`, `consecutive_failures`, `checked_fields`, `missing_fields`, `avg_ms`, optional `last_success` and `last_count`, and `warnings`.

- Whenever a task returns a non-nil result object, the scheduler checks every requested field. A `nil` or empty-string value increments `missing_fields` and emits `missing_fields`.
- Three consecutive failures emit `failures`. A success resets the consecutive counter.
- `price_list`, `item_list`, and `quotes` provide list counts. Zero emits `empty`.
- A `row_drop` warning appears when the latest count is less than half the previous successful count for the same URL, field, and page limit. The baseline map holds at most 1024 entries.

These warnings surface through `GET /api/status` and the dashboard. They do not send external notifications or write history. A process restart clears every counter and baseline.

### 5.7 Distributed Scheduling, Leases, and Internal Routes

The distributed topology has one coordinator. `fetcherd --distributed` requires `FG_WORKER_TOKEN` and exclusively owns SQLite, the Scheduler, Orchestrator, Extractor, Pipeline, and archive directory. It initializes no local HTTP/Browser Fetcher and instead uses Remote Fetchers that wait for worker pages. `fetcherd worker --coordinator URL --name NAME [--browser]` checks URL/Fetcher type compatibility and page limits, fetches a page, and returns it. Workers own no database, scheduling, extraction, or history.

A worker holds and executes one page task at a time. A worker without `--browser` claims HTTP pages. A worker with `--browser` claims HTTP and browser pages. The coordinator holds pending fetches up to the Scheduler concurrency and lets multiple workers fetch in parallel. Work within one worker remains serial.

The internal protocol exposes the following three POST routes. Every route first validates Bearer authentication and then validates the node name and request fields.

| Method and path | Request | Response |
|-----------------|---------|----------|
| `POST /internal/worker/claim` | Worker name and browser capability | `204` for no work. `200` with the page job, fetch settings, and a random lease. Busy or full capacity returns `409` / `503` |
| `POST /internal/worker/heartbeat` | Worker name and current lease | `204` renews. `409` means the lease expired, was reassigned, or the page was removed |
| `POST /internal/worker/complete` | Worker name, lease, and page bytes or an error | `204` accepts the current lease. `409` rejects a late, duplicate, or invalidated reply |

Lease and failure handling work as follows.

1. The coordinator creates candidates only for unassigned pages. A claim checks site dispatch spacing, task kind, and worker capability, writes a roughly 15-second lease, and marks the worker busy.
2. The worker renews about every 5 seconds while fetching and returning a page. Every claim, heartbeat, complete, and status request first expires stale leases.
3. After expiry, the worker becomes idle, the page returns to the claimable state, and `reassigned` increments. A later claim receives a new lease.
4. A stale heartbeat or complete carrying the old lease receives `409`. A heartbeat conflict cancels in-flight fetching or reply retries, and the coordinator does not deliver that page to the Orchestrator.
5. Only the current lease delivers a reply, and it delivers once. The coordinator then archives, extracts, runs the pipeline, and commits SQLite. A displaced worker therefore cannot overwrite reassigned results.
6. Remote Fetcher waits are bounded when no capable worker exists or workers remain offline. With the default 30-second fetch timeout, total waiting adds about 60 seconds before the task fails as a fetch error.

A worker accepts only jobs whose Fetcher kind matches the site Extractor. Before replying, it rejects non-2xx responses, bodies above 10 MiB, Content-Type values above 1024 bytes, and negative retry counts. Error text is limited to 4096 bytes.

```mermaid
sequenceDiagram
    participant W1 as Worker A
    participant W2 as Worker B
    participant C as Cluster (in-memory leases)
    participant S as Scheduler / Orchestrator
    participant DB as SQLite
    participant FS as Archive FS
    participant SITE as Target site

    S->>DB: Claim pending task and mark running
    S->>C: Register pending page fetch
    W1->>C: POST /internal/worker/claim + Bearer
    C-->>W1: 200 job + lease L1
    W1->>SITE: HTTP or browser fetch
    loop While fetching
        W1->>C: POST /internal/worker/heartbeat + L1
        C-->>W1: 204 renew
    end
    Note over C,W1: Heartbeats stop. L1 expires, page becomes claimable, reassigned increments
    W2->>C: POST /internal/worker/claim + Bearer
    C-->>W2: 200 same page + lease L2
    W1->>C: POST /internal/worker/complete + Bearer + L1
    C-->>W1: 409 reject stale reply
    W2->>SITE: HTTP or browser fetch
    W2->>C: POST /internal/worker/complete + Bearer + L2 + page
    C-->>W2: 204 accept current lease
    C-->>S: Deliver page exactly once
    opt Archiving enabled
        S->>FS: Save gzip JSON page
    end
    S->>S: Extraction and cleaning pipeline
    S->>DB: Transaction writes current, history, done, clears checkpoint
    Note over C,DB: This coordinator is the single-primary owner of SQLite and archives
```

Authentication and transport boundaries follow.

- The coordinator and every worker read the same non-empty `FG_WORKER_TOKEN` from the environment. Internal requests send `Authorization: Bearer <token>`, and the coordinator compares it in constant time. A missing or wrong token returns `401`.
- Cross-host `--coordinator` URLs must use HTTPS. Non-loopback HTTP is rejected, as are user info, query strings, fragments, and HTTP redirects.
- The in-process HTTP server does not terminate TLS. Cross-host deployments require an external HTTPS reverse proxy in front of the coordinator. The proxy and firewall must prevent public clients from bypassing it to reach the internal port directly.
- The coordinator uses worker names as node identity keys, so names should be unique within a cluster. Workers hold no database path or database credentials.

The deployment uses a single-primary model with one coordinator writing SQLite and archives. Leader election and a shared write path remain future capabilities. Leases exist only inside one coordinator process. After a coordinator restart, all leases are gone and old worker replies receive `409`. The Scheduler restores interrupted SQLite `running` tasks to `pending`, and traversal resumes from committed checkpoints. Pointing multiple coordinators at the same SQLite database or archive directory is outside the supported model.

## 6. SQLite Persistence

The [schema and indexes](../internal/store/migration.go) define `tasks` and `scrape_results`, then add `task_options`, `schedules`, `scheduled_tasks`, and `result_history` through additive migrations. Existing databases only gain the structures they need. No history, schedule, or checkpoint is fabricated. `SQLiteStore` uses WAL mode with a five-second busy timeout and JSON-encoded fields, metadata, and errors.

`scrape_results` keeps one stable current row per URL. Re-saving preserves its ID and creation time, clears the soft-delete flag, and updates `updated_at`, which determines TTL. Listings sort by `updated_at DESC, id DESC`. A result with no field errors and at least one extracted field succeeds, updates the current row, and appends a snapshot with `captured_ns` to `result_history`. History rows allow a null `task_id`.

A traversal-enabled task creates `task_options` with `max_pages`, `max_details`, and a nullable `checkpoint`. The checkpoint is traversal-owned JSON and stays out of generic task fields. A successful scheduled commit updates the current result, appends history, marks the task `done`, and clears the checkpoint in one transaction. Failures and interruptions keep the latest completed boundary. Recovery and failed-task retry retain the original task bounds.

```mermaid
erDiagram
    schedules |o--o{ scheduled_tasks : "plan and slots"
    tasks ||--o| scheduled_tasks : "task link"
    tasks ||--o| task_options : "bounds and checkpoint"
    scrape_results |o--o{ tasks : "result_id"
    tasks |o--o| result_history : "optional task_id"
    scrape_results ||--o{ result_history : "same URL"
```

The relationships express logical ownership, and SQLite tables declare no foreign-key constraints. `tasks.result_id`, `task_options.checkpoint`, and `result_history.task_id` are nullable. Current results and history associate by URL, and history never overwrites the stable current row. Archive files, health data, and cluster leases are outside these relationships.

## 7. Key Design Decisions

| Decision | Rationale |
|----------|-----------|
| Requests carry field names only | Page changes stay inside Extractor implementations while the API contract remains stable |
| Registry and `init()` self-registration | New sites reuse the common routing and orchestration path |
| Explicit traversal bounds per starting URL | Maximum request volume stays bounded and predictable |
| Checkpoints at page/detail boundaries | Restarts and retries can continue without skipping unfinished work |
| Request-specific readiness selectors, separate tabs, serialized browser instance | Dynamic sites declare readiness, cancellation affects one tab, and single-node concurrency stays bounded |
| Independent gzip files with atomic rename | Large pages stay out of SQLite, partial files remain hidden, and readers can validate complete payloads |
| Replay runs only extraction and pipeline | Offline diagnosis stays deterministic with no network or database side effects |
| Health data stays in memory | Current quality signals remain low-coupling and do not alter task-history semantics |
| Scheduler depends on an executor interface | Scheduling remains isolated from retrieval and testable with fake implementations |
| One coordinator owns SQLite and archives | SQLite retains a single writer and archive files avoid concurrent ownership |
| Workers fetch while the coordinator extracts and commits | Workers hold no database or write authority, keeping rules and history transactions in one place |
| Random page leases | Timed-out pages can be reassigned while stale worker replies are rejected by protocol |
| Environment token and reverse-proxy TLS | Credentials stay out of command lines, and cross-host transport does not rely on plaintext HTTP |
| Schedules and tasks link through a join table | Definitions persist long term while execution reuses common queue and concurrency controls |
| Current result, history, completion, and checkpoint clearing share a transaction | Value, snapshot, task state, and recovery boundary stay consistent |
| Periodic samples bypass TTL | Fixed-frequency observation remains distinct from cache reuse for ad hoc queries |
| Export writes a temporary file before rename | Output cannot be partially written or replace the input database |
| Manually launched browser with Job Object management | Handles Windows Edge driver behavior and reclaims the browser process tree on close |

## 8. Adding a Site

1. Create a site package under `internal/crawler/extractor/sites/`. A general practice page that needs only root `extractor` capabilities may instead live directly in the root `extractor` package, as `quotes.go` does.
2. Implement `Extractor` for URL matching, Fetcher type, pacing, authentication, and field extraction. Implement `SiteNamer`, `ProvinceURLBuilder`, or `CategoryURLBuilder` when semantic expansion applies.
3. For a dynamic site, provide the readiness selector. The browser receives it as the per-request `WaitSelector`.
4. Call `extractor.Register(&YourExtractor{})` in `init()`. Site subpackages require blank imports in both `cmd/fetcher` and `cmd/fetcherd`. Extractors in the root `extractor` package register whenever that package is imported.
5. List-to-detail support uses `NextPage` and `DetailURL`. Current traversal validation accepts only Roujiaosuo, so additional sites also require generalizing URL and field validation beyond those two methods.
6. Add real page fixtures and extraction/URL-restriction tests. Dynamic pages also need browser acceptance, and HTTP/browser behavior plus archive replay each require coverage.

## 9. Dependencies

```text
github.com/PuerkitoBio/goquery   # HTML selector parsing
github.com/chromedp/chromedp     # Headless browser driver
golang.org/x/sys                 # Windows Job Object process-tree cleanup
gopkg.in/yaml.v3                 # YAML configuration parsing
modernc.org/sqlite               # Pure-Go SQLite driver
```

Traversal, gzip archiving, Bearer authentication, and the lease protocol use only the Go standard library. They add no third-party dependencies.

## 10. Planned

### Current Boundaries

- **Traversal is deliberately narrow**, supporting only Roujiaosuo `/mall/search.php` lists and links with 100 as the maximum for each counter. Validation contains site-specific rules and is not a generic configuration system. The CLI and `replay` do not restore process-spanning checkpoints or replay multi-page traversal.
- **Dynamic interaction is limited**, with `quotes.toscrape.com/scroll` as the first live dynamic site. The browser waits for selector visibility and performs no site-specific click, scroll, or form script. One `BrowserFetcher` instance fetches serially and has no parallel browser-session pool.
- **Archives are optional local files** storing URL, status, content type, and HTML without cookies, request headers, retry information, or complete network traces. There is no object storage, central backup, or cross-node sharing. Replay depends on installed extractors and may fail after an extractor changes.
- **Health is not durable**, so site counters and count baselines reset on restart. `row_drop` compares only the previous successful count for the same URL, field, and page limit. There is no persistent time series, alert routing, or automatic degradation.
- **Distribution uses a single-primary topology**. Leader election, high availability, SQLite replication, shared archive storage, and a split-brain lock remain outside the current model. A coordinator restart loses in-memory leases and reassigns active page work. Each worker fetches one page at a time and must use `--browser` for browser work.
- **Credentials are shared and TLS is external**. All nodes share one static `FG_WORKER_TOKEN`, with no per-node identity, rotation procedure, or mutual certificates. Cross-host operation relies on a reverse proxy and rejects plaintext HTTP outside loopback.
- **Remote fetches are limited to public pages**, because distributed Remote Fetcher rejects requests with cookies or custom headers. Sites requiring login state cannot run through workers yet. HTTP workers also reject cross-site redirects.

### Follow-up Work

- Generic list-to-detail site contracts and multi-page offline replay over archive sequences
- Parallel browser tabs/sessions, per-site quotas, and richer dynamic interactions
- Persistent metric series, alert delivery, and automatic degradation
- Coordinator high availability, a shared persistence backend, or explicit single-active protection
- Per-node credentials, certificate rotation, and in-process TLS
- Pluggable archive storage, indexing, and retention policies
- HTTP response caching and proxy pools
