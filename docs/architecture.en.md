# FGDigitalFetcher — Architecture

> [简体中文](architecture.md) | English
>
> This document covers the architecture, directory layout, contracts, data model, and operating limits from bounded traversal in v1.2 through the single-coordinator, multi-worker design in v2.0. See [Planned](#10-planned) for future work.

## 0. Positioning and Goals

FGDigitalFetcher is a Go service that collects structured data from public pages on Huinong, Roujiaosuo, and a dynamic practice site. It runs as a single process by default and can also use one coordinator to dispatch page fetches to multiple workers.

- **Single-node mode** runs scheduling, HTTP and browser fetching, SQLite persistence, the HTTP API, and the local dashboard in one `fetcherd` process.
- **Distributed mode** centralizes scheduling, extraction, archiving, and SQLite writes in `fetcherd --distributed`. Multiple `fetcherd worker` processes fetch pages over HTTP or render them in a browser.
- **Bounded list traversal** limits list pages and product details per starting URL on Roujiaosuo. Service tasks persist their progress in `task_options` and resume from the latest checkpoint after a restart.
- **Semantic fields** let callers request data by field name. Each Extractor encapsulates its site's selectors and capabilities.
- **Two fetch modes** cover server-rendered pages via `net/http` and dynamic pages via local Edge or Chrome with a per-request readiness selector.
- **Collection operations** include persistent schedules, a history of successful samples, requeuing failed tasks, current and historical exports, compressed archives, offline replay, and site health monitoring.
- **Resource controls** include per-site pacing, bounded retries, serialized access to each browser instance, and in-memory page leases managed by the coordinator.

**Capabilities and limits by version**

| Version | Implemented capability | Main boundary |
|---------|------------------------|---------------|
| v1.2 | Roujiaosuo paginated lists and merged details, with service-task checkpoints in `task_options.checkpoint` | Only Roujiaosuo `/mall/search.php`, with a limit of 100 for each counter |
| v1.3 | [Dynamic practice page](https://quotes.toscrape.com/scroll), per-request wait selectors, and one dedicated tab per fetch | One active fetch per browser instance, first rendered batch only |
| v1.4 | Optional gzip JSON page archives, retention cleanup, and `fetcher replay` | Archive files live outside SQLite, and replay uses no network or database |
| v1.5 | Site collection quality, counts, and warnings exposed through `GET /api/status` for the dashboard | Health data is process-local memory |
| v2.0 | HTTP and browser workers, Bearer authentication, leases, heartbeats, reassignment, and stale-reply rejection | One coordinator owns SQLite writes and the archive directory. No leader election. |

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

In standalone mode, `fetcherd` wires local HTTP and browser fetchers to SQLite and the Scheduler. In distributed mode, the Remote Fetcher delegates page retrieval to workers. The coordinator runs the API, Scheduler, Orchestrator, Extractor, and Pipeline, and handles archiving and history writes.

The coordinator sends the URL, fetch type, readiness selector, timeout, and retry settings with each lease. The worker returns a page or an error. The coordinator accepts the first valid reply for the active lease and rejects late or duplicate replies.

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

- [Traversal](../internal/model/traversal.go) sets `max_pages` and `max_details` to values from 0 to 100. Traversal starts when `max_pages > 1` or `max_details > 0`. It requires Roujiaosuo's `/mall/search.php` and the `item_list` field. Each starting URL allows up to `max(max_pages, 1)` list pages and `max_details` detail pages. Pagination stops when deduplication yields no new products, the next page repeats the current one, or the last page is reached.
- [Extractors](../internal/crawler/extractor/interface.go) handle URL matching, Fetcher choice, base pacing, optional authentication, field extraction, and optional capabilities. `SiteNamer`, `ProvinceURLBuilder`, and `CategoryURLBuilder` support semantic expansion and site queries. A dynamic extractor supplies a readiness selector that follows each fetch request into the browser.
- The [Orchestrator](../internal/crawler/orchestrator/orchestrator.go) handles ordinary URLs one page at a time. With traversal enabled, [traversal orchestration](../internal/crawler/orchestrator/traversal.go) uses `NextPage` and `DetailURL`. Both list and detail pages go through the same URL checks, pacing, fetching, archiving, extraction, and cleaning stages.
- [HTTPFetcher](../internal/crawler/fetcher/http.go) supports headers, cookies, and per-request timeouts. Its default total timeout is 30 seconds including retries and backoff, with a 10 MiB response limit. Transient network failures and HTTP 408/429/500/502/503/504 retry up to `max_retries` times with exponential backoff starting at `retry_base_delay`. Each wait uses the greater of computed backoff and `Retry-After`, and retries stop when one computed wait exceeds 30 seconds.
- [BrowserFetcher](../internal/crawler/fetcher/browser.go) launches Edge or Chrome and obtains the DevTools WebSocket URL from `/json/version`. Each fetch opens a tab and waits for the request selector or, by default, the configured selector to become visible. If neither is set, it waits for `body` to be ready. Cancellation closes only that tab. A single-slot semaphore serializes fetches per instance. Windows uses a Job Object to reclaim the process tree.
- The [Pipeline](../internal/crawler/pipeline/pipeline.go) runs cleaning, content validation, field validation, type conversion, and normalization. Content validation flags non-empty HTML below 100 bytes. Keyword filtering requires explicit rules.
- [Store](../internal/store/interface.go) provides result, history, task, schedule, and traversal-checkpoint operations. The [Scheduler](../internal/service/scheduler.go) calls the Orchestrator through an executor interface. For service tasks with traversal enabled, it supplies the task ID, checkpoint store, and cross-page site limiter.
- [Task options and checkpoints](../internal/store/checkpoint.go) apply only to traversal tasks. The service saves a JSON checkpoint in `task_options` after each list or detail page. One transaction clears the checkpoint, updates the current result, appends history, and marks the task `done`. Failed or interrupted tasks retain the latest checkpoint.
- The [archive store](../internal/store/archive.go) is invoked by the Orchestrator after a page fetch succeeds and before extraction. Each page becomes a separate `.json.gz` file containing the version, capture time, URL, status code, content type, and raw HTML. Headers, cookies, and retry metadata are excluded. Writes use a same-directory temporary file, sync, and rename.
- [Health tracking](../internal/service/health.go) accumulates per-site success/failure counts, consecutive failures, checked and missing fields, average latency, recent item counts, and warnings inside the Scheduler. TTL cache hits are not counted as new samples. The data lives only in the current process.
- [Cluster](../internal/service/cluster.go) tracks worker heartbeats, busy status, browser capability, and page leases in memory. The [worker client](../internal/service/worker.go) claims one page at a time and authenticates internal requests with `Authorization: Bearer <FG_WORKER_TOKEN>`.
- [Configuration](../config/config.go) layers built-in defaults, YAML values, and explicit CLI flags. HTTP retries use `server.max_retries` (default 2) and `server.retry_base_delay` (default 2 seconds). An empty `store.archive_dir` disables archiving, and a zero `store.archive_retention` keeps files indefinitely. Distributed mode is enabled exclusively through the `--distributed` flag. Both the coordinator and workers read `FG_WORKER_TOKEN` from the environment because no token flag is exposed.

Page leases last 15 seconds. Workers renew them about every 5 seconds during both fetching and upload. `fetcherd worker` accepts `--coordinator`, `--name`, and optional `--browser`. Names must be 1–64 characters long and start with an ASCII letter or digit. Subsequent characters may also include dots, underscores, and hyphens.

## 4. Data Model

[CrawlRequest](../internal/model/task.go) is a semantic request for a site, province, and category or keyword, optionally with `max_pages` and `max_details`. The task expander creates one [Task](../internal/model/task.go) per target URL. Both market sites accept `category`, and Roujiaosuo supports keyword fallback. Nationwide category queries can omit a province, while default-product queries require a province or `all_provinces: true`. Empty expansion returns HTTP 400 from the public API. For Roujiaosuo traversal, enqueue writes `task_options(max_pages, max_details)`. Its `checkpoint` starts empty and is maintained during scheduled execution.

[ScrapeResult](../internal/model/result.go) contains field values, metadata, and field errors. `ResultMeta` also carries `PagesFetched`, `DetailsFetched`, fetch type, timing, and retry count. Each URL has one stable current row in `scrape_results`, referenced by `tasks.result_id`. Every successful sample appends a `result_history` row.

A schedule stores a flat crawl request and one trigger. Use `every` for a Go duration of at least one second or `daily_at` for a server-local time in `HH:MM` format. Due schedules expand into ordinary tasks. `scheduled_tasks` links each task to its schedule and time slot.

Archives are files outside SQLite. Version 1 has the logical shape `{version, captured_at, page: {url, status_code, content_type, raw_html}}`. Archiving does not write task or history rows, and no database column links to an archive. The file and extractor routing provide enough information for offline replay.

Health counters, worker state, and page leases live in memory. After a restart, SQLite restores tasks and traversal checkpoints, and workers claim pages again.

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
3. Save a checkpoint after each list page. Use the current page and the site's page count to determine the next URL. Stop at a repeated page, a page with no new items, or the `max_pages` limit.
4. Fetch items that do not yet contain `detail` until successful detail fetches reach `max_details`, saving a checkpoint after each completed detail.
5. Merge details into their matching list entries and return a `ScrapeResult` whose `item_list` contains the merged data. A successful service-task commit clears the checkpoint. The CLI provides no checkpoint store and completes traversal within one invocation.

The [dynamic practice page](https://quotes.toscrape.com/scroll) accepts an optional trailing slash. Its extractor passes `.quotes .quote .text` to the local or remote `BrowserFetcher` through `FetchOptions.WaitSelector`. Once that selector is visible, the first batch of quotes is ready for extraction.

Callers inspect both the returned `error` and `result.Errors`. Validation, routing, pacing, authentication, fetch, or archive failures return an error. Extraction and pipeline issues are recorded on the result.

### 5.2 Scheduler.Run

1. On startup, return interrupted `running` tasks to `pending`. Resume traversal from the last saved list or detail page.
2. On each poll, dispatch due schedules and claim tasks by priority. Reserve a concurrency slot and exclusive access to the URL before marking a task `running`. Other tasks for the same URL wait.
3. Coalesce missed slots into one run. Skip dispatch if the schedule already has pending or running tasks. Commit new tasks, `scheduled_tasks`, `task_options`, and the updated `next_run` atomically.
4. Ad hoc single-page tasks reuse an unexpired successful result if it covers every requested field, linking to its `result_id`. Periodic and traversal tasks bypass the TTL and fetch fresh pages.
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
        SCH->>DB: Advance next run and check for unfinished tasks in one transaction
        alt Previous batch still active
            DB-->>SCH: Commit next run and skip enqueueing
        else Ready to collect
            SCH->>DB: Insert tasks, schedule links and optional limits, then commit
        end
        opt Pending periodic task claimed successfully
            SCH->>DB: Mark pending task as running
            SCH->>ORC: Execute(ctx, url, fields)
            loop Once per page
                ORC->>SITE: Fetch current page
                SITE-->>ORC: Page
                opt Traversal enabled
                    ORC->>DB: Save task_options.checkpoint after processing each list or detail page
                end
            end
            ORC-->>SCH: ScrapeResult
            SCH->>DB: Transaction writes current, history, done, clears checkpoint
            DB-->>SCH: Commit
        end
    end
    Note over SCH,DB: Periodic samples and traversal bypass TTL. Cache hits add no history
```

The scheduler writes a structured log entry for each completed or failed task, including task and schedule IDs, cache status, failure flag, and elapsed time.

### 5.3 HTTP API

The table covers the dashboard and public API. Section 5.7 describes the internal `/internal/worker/*` routes and authentication.

| Method | Path | Description |
|--------|------|-------------|
| POST | `/api/crawl` | Expand a semantic request and batch-enqueue tasks, optionally with `max_pages` and `max_details` |
| POST | `/api/tasks` | Enqueue one URL task, optionally with traversal bounds |
| GET | `/api/tasks` | List tasks by `?status=&limit=` with `pending` as the default status |
| GET | `/api/tasks/{id}` | Read one task, including traversal bounds |
| POST | `/api/tasks/{id}/retry` | Requeue a `failed` task as `pending` under its original ID. HTTP 202 returns an integer `task_id`, e.g. `{"task_id":42}`. Invalid IDs return 400, missing tasks 404, and state conflicts 409. |
| GET | `/api/results` | Query one result with `?url=` or paginate with `offset` and `limit`, defaulting to 0 and 20 |
| GET | `/api/history` | Query successful history with optional `url`, `from`, and `until` using RFC3339 and `[from, until)`, plus `offset` and `limit` |
| POST | `/api/schedules` | Create a plan from a flat crawl request and exactly one trigger, `every` or `daily_at` |
| GET | `/api/schedules` | List schedules |
| PATCH | `/api/schedules/{id}` | Pause a schedule with `{"paused":true}` or resume it with `{"paused":false}` |
| DELETE | `/api/schedules/{id}` | Delete future dispatch for a schedule. Already pending tasks remain |
| GET | `/api/sites` | Return semantic sites with names, categories, and provinces |
| GET | `/api/status` | Return active tasks, poll state, process totals, and site health. Coordinator mode adds `cluster` |
| GET | `/` | Serve the embedded dashboard |

In `/api/status`, `totals` tracks `fetched`, `cached`, and `failed` for this process. `site_health` lists metrics by site. The coordinator also returns `cluster` with `waiting`, `leased`, `reassigned`, and each worker's online status, busy state, capabilities, completion count, and last heartbeat.

### 5.4 Data Export

`fetcher export` streams read-only SQLite queries. It defaults to the current result for each URL in `fetcher.db` and supports older databases without a history table. Use `--db` to select another database, `--history` for successful samples, `--url` for an exact URL match, and `--site cnhnb|roujiaosuo|all` to filter by site. The RFC3339 bounds `--from` and `--until` define the interval `[from, until)` and require `--history`.

`--format csv|json|jsonl` selects the output format, with JSON as the default. Output goes to stdout unless `--output` names a file. File output uses a same-directory temporary file before rename and rejects replacing the input database. CSV expands `price_list` and `item_list` into rows, while JSON and JSONL contain complete `ScrapeResult` objects.

`fetcher replay --file <archive> [--fields a,b]` validates one gzip JSON archive, selects the current extractor by URL, runs the pipeline, and prints the `ScrapeResult` as JSON to stdout. Omitting `--fields` selects the URL's default fields. Field errors, missing fields, and unsupported archives produce a nonzero exit status. Replay processes one page offline without opening SQLite.

Huinong derives `date` from the first valid `collectDate` in the market list, converting Unix milliseconds to UTC+8. If no valid date exists, it uses the local date of capture. `Timestamp` records completion time for a live fetch and the original `captured_at` for replay.

### 5.5 Page Archiving and Retention

Archiving is off by default. Enable it with `store.archive_dir` or `fetcherd --archive-dir` on the service or coordinator, or with `fetcher --archive-dir` for a one-shot run. The Orchestrator archives each page after retrieval and before extraction, including market listings, product details, rendered pages, and pages returned by workers.

Version 1 files use `.json.gz` and contain URL, HTTP status, content type, and raw HTML.

- Raw HTML is limited to 10 MiB, decoded records to 24 MiB, and compressed files to 25 MiB.
- Writes use a same-directory temporary file, gzip closure, file sync, and rename. Failures remove the temporary file.
- Reads verify a regular file whose identity remains stable while opening, complete gzip/JSON data, a supported version, and a non-zero capture time.
- With `archive_retention > 0`, the resident service periodically removes only self-owned files older than retention whose filename time and decoded capture time agree. Zero keeps files indefinitely.
- Cleanup skips unrecognized filenames, symlinks, and archives that fail validation.

The one-shot CLI writes with permanent retention when `--archive-dir` is supplied and runs no background cleanup.

### 5.6 Site Health and Anomaly Visibility

The scheduler updates health only for tasks that actually execute. Cache hits do not count again. Each `site_health` item contains `site`, `successes`, `failures`, `consecutive_failures`, `checked_fields`, `missing_fields`, `avg_ms`, optional `last_success` and `last_count`, and `warnings`.

- For each returned result, a `nil` value or empty string in a requested field increments `missing_fields` and triggers the warning of the same name.
- Three consecutive failures trigger `failures`. A success resets the streak.
- An empty `price_list`, `item_list`, or `quotes` list triggers `empty`.
- For the same URL, list field, and page limit, a count below half the previous successful count triggers `row_drop`. The baseline table holds up to 1,024 entries.

These warnings surface through `GET /api/status` and the dashboard. They do not send external notifications or write history. A process restart clears every counter and baseline.

### 5.7 Distributed Scheduling, Leases, and Internal Routes

Distributed mode uses one coordinator. `fetcherd --distributed` reads `FG_WORKER_TOKEN` and delegates page retrieval through the Remote Fetcher. The coordinator handles scheduling, extraction, cleaning, archiving, and SQLite writes. Start a worker with `fetcherd worker --coordinator URL --name NAME [--browser]` to validate jobs, fetch pages, and return results.

Each worker claims one page at a time. Workers handle HTTP by default and can also render pages with `--browser`. Workers run in parallel up to the Scheduler's concurrency limit.

The internal protocol exposes the following three POST routes. Every route first validates Bearer authentication and then validates the node name and request fields.

| Method and path | Request | Response |
|-----------------|---------|----------|
| `POST /internal/worker/claim` | Worker name and browser capability | `204` for no work. `200` with the page job, fetch settings, and a random lease. Busy or full capacity returns `409` / `503` |
| `POST /internal/worker/heartbeat` | Worker name and current lease | `204` renews. `409` means the lease expired, was reassigned, or the page was removed |
| `POST /internal/worker/complete` | Worker name, lease, and page bytes or an error | `204` accepts the current lease. `409` rejects a late, duplicate, or invalidated reply |

Lease and failure handling work as follows.

1. The coordinator checks site pacing and worker capabilities before assigning a waiting page. It issues a 15-second lease and marks the worker busy.
2. The worker renews about every 5 seconds while fetching and returning a page. Every claim, heartbeat, complete, and status request first expires stale leases.
3. On expiry, the coordinator clears the busy flag, returns the page to the queue, and increments `reassigned`. The next claim gets a new lease.
4. A heartbeat or completion request with a stale lease returns `409`. A heartbeat conflict cancels the worker's in-flight fetch or upload retries.
5. Only the first valid reply for the active lease proceeds to archiving, extraction, cleaning, and the SQLite transaction.
6. The Remote Fetcher allows the fetch timeout plus 60 seconds. With the default 30-second timeout, a page that receives no valid reply within 90 seconds fails.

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
    loop While fetching and uploading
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

Each database and archive directory supports one coordinator. Restarting it invalidates in-memory leases, so stale replies receive `409`. The Scheduler returns interrupted `running` tasks to `pending` and resumes from the latest checkpoint in SQLite.

## 6. SQLite Persistence

The [schema and indexes](../internal/store/migration.go) define `tasks` and `scrape_results`, then add `task_options`, `schedules`, `scheduled_tasks`, and `result_history` through additive migrations. Existing databases only gain the structures they need. No history, schedule, or checkpoint is fabricated. `SQLiteStore` uses WAL mode with a five-second busy timeout and JSON-encoded fields, metadata, and errors.

`scrape_results` keeps one stable current row per URL. Re-saving preserves its ID and creation time, clears the soft-delete flag, and updates `updated_at`, which determines TTL. Listings sort by `updated_at DESC, id DESC`. A result with no field errors and at least one extracted field succeeds, updates the current row, and appends a snapshot with `captured_ns` to `result_history`. History rows allow a null `task_id`.

Traversal tasks store `max_pages`, `max_details`, and a nullable JSON `checkpoint` in `task_options`. On success, one transaction updates the current result, appends history, marks the task `done`, and clears the checkpoint. Retries and restarts retain the original limits and the latest checkpoint.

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
3. Provide a readiness selector for dynamic pages. The Orchestrator passes it to the browser fetcher through `FetchOptions.WaitSelector`.
4. Call `extractor.Register(&YourExtractor{})` in `init()`. Site subpackages require blank imports in both `cmd/fetcher` and `cmd/fetcherd`. Extractors in the root `extractor` package register whenever that package is imported.
5. Implement `NextPage` and `DetailURL` for list-to-detail traversal. Extend the Roujiaosuo-specific URL and field validation to cover the new site.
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
- **Dynamic pages** currently cover the first batch on [Quotes to Scrape](https://quotes.toscrape.com/scroll). Each browser instance waits for a visible selector and fetches serially. Clicks, scrolling, forms, and session pools are future work.
- **Archives are optional local files** storing URL, status, content type, and HTML without cookies, request headers, retry information, or complete network traces. There is no object storage, central backup, or cross-node sharing. Replay depends on installed extractors and may fail after an extractor changes.
- **Health is not durable**, so site counters and count baselines reset on restart. `row_drop` compares only the previous successful count for the same URL, field, and page limit. There is no persistent time series, alert routing, or automatic degradation.
- **Distribution uses a single-primary topology**. Leader election, high availability, SQLite replication, shared archive storage, and a split-brain lock remain outside the current model. A coordinator restart loses in-memory leases and reassigns active page work. Each worker fetches one page at a time and must use `--browser` for browser work.
- **Credentials are shared and TLS is external**. All nodes share one static `FG_WORKER_TOKEN`, with no per-node identity, rotation procedure, or mutual certificates. Cross-host operation relies on a reverse proxy and rejects plaintext HTTP outside loopback.
- **Remote fetching** supports public pages. The Remote Fetcher rejects tasks with cookies or custom request headers. HTTP workers follow only HTTP(S) redirects that preserve the host and port and still match a registered extractor. They reject targets with user information and HTTPS downgrades. Browser navigation follows the browser's own redirect rules.

### Follow-up Work

- Generic list-to-detail site contracts and multi-page offline replay over archive sequences
- Parallel browser tabs/sessions, per-site quotas, and richer dynamic interactions
- Persistent metric series, alert delivery, and automatic degradation
- Coordinator high availability, a shared persistence backend, or explicit single-active protection
- Per-node credentials, certificate rotation, and in-process TLS
- Pluggable archive storage, indexing, and retention policies
- HTTP response caching and proxy pools
