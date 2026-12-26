<h1 align="center">FGDigitalFetcher</h1>

<p align="center"><strong>Collect agricultural prices on a schedule and track changes over time.</strong></p>

<p align="center">
  <a href="https://github.com/Xavier-Trump/FGDigitalFetcher/releases/latest"><img src="https://img.shields.io/github/v/release/Xavier-Trump/FGDigitalFetcher?style=flat-square&amp;logo=github&amp;logoColor=white&amp;label=Release&amp;color=2563eb" alt="Latest release"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.26.5-008FBA?style=flat-square&amp;logo=go&amp;logoColor=white" alt="Go 1.26.5"></a>
  <a href="https://pkg.go.dev/github.com/chromedp/chromedp@v0.15.1"><img src="https://img.shields.io/badge/chromedp-0.15.1-7952b3?style=flat-square&amp;logo=googlechrome&amp;logoColor=white" alt="chromedp 0.15.1"></a>
  <a href="https://pkg.go.dev/github.com/PuerkitoBio/goquery@v1.12.0"><img src="https://img.shields.io/badge/goquery-1.12.0-168255?style=flat-square" alt="goquery 1.12.0"></a>
  <a href="https://pkg.go.dev/modernc.org/sqlite@v1.56.0"><img src="https://img.shields.io/badge/SQLite-Pure%20Go-146792?style=flat-square" alt="SQLite · Pure Go"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache%202.0-d46724?style=flat-square" alt="Apache 2.0 license"></a>
</p>

<p align="center">
  <a href="README.md"><ins>简体中文</ins></a> ·
  <a href="#quick-start"><ins>Quick Start</ins></a> ·
  <a href="docs/architecture.en.md"><ins>Architecture</ins></a> ·
  <a href="docs/dev-plan.en.md"><ins>Roadmap</ins></a>
</p>

> **Background**: FGDigitalFetcher began as an agricultural price crawler during my internship, where I mainly worked on the service and crawler layers. I later independently built out the self-hosted HTTP API, resident scheduler, SQLite persistence, local dashboard, and SPA scraping framework (`BrowserFetcher`) into a complete end-to-end system.

FGDigitalFetcher is a Go service for collecting public data from Huinong (`cnhnb.com`), Roujiaosuo (`roujiaosuo.com`), and the dynamic practice page [quotes.toscrape.com/scroll](https://quotes.toscrape.com/scroll). It runs in single-machine mode by default and can also coordinate multiple fetch-only workers from a central scheduler. Capabilities include nationwide province traversal, Chinese category and keyword lookup, HTTP and browser fetching, a pure-Go Nuxt2 unpacker, jittered rate limiting, scheduled collection, history snapshots, page archiving and replay, and SQLite persistence.

## Features

- **Multi-site extractors**: Huinong, Roujiaosuo, and the dynamic practice page register through a shared extractor registry
- **Nationwide province traversal**: per-site province-to-ID tables normalized via `internal/geo` for short and official names
- **Chinese product lookup**: Huinong (63 top-level categories + 29 chili subcategories) and Roujiaosuo (8 meat categories + ~100 subcategories, with `kw` keyword fallback)
- **Semantic field extraction**: callers request field names (such as `price_list` and `avg_price`) while selectors stay inside each site's extractor
- **Nuxt2 unpacker**: restores Huinong's embedded JS market payload to JSON in pure Go without a browser or Node.js
- **HTTP and browser fetching**: market pages use `net/http`, while dynamic pages render through local Edge or Chrome
- **Roujiaosuo traversal and checkpoints**: explicit list-page and detail-page limits, with persistent service-task cursors and no checkpoint for one-shot CLI runs
- **Request pacing**: per-site rate limiting with random jitter (`[-21%, +100%)`) to reduce blocking risk
- **Cleaning pipeline**: composable whitespace trimming, content checks, field validation, type conversion, and normalization
- **SQLite storage**: WAL mode, soft deletes, one current record per URL plus append-only history snapshots, with zero CGO dependencies
- **Single-machine or distributed scheduling**: single-machine mode includes local fetching and scheduling. In distributed mode, the coordinator persists tasks and results while workers only fetch and render pages
- **Timed schedules**: fixed-interval or daily local-time collection with pause, resume, and delete controls
- **History snapshots**: one current result per URL plus an append-only record for every successful sample
- **Multi-format export**: site, URL, and time-window filters for `json`, `jsonl`, and `csv`
- **Archives and replay**: optional gzip JSON page archives with retention cleanup, plus `fetcher replay` for offline single-page extraction
- **Retries and observability**: exponential backoff for HTTP fetch errors, same-ID requeue for failed tasks, and status output for process-local counters, per-site collection health, and cluster state

## Tech Stack

| Component | Choice | Notes |
|-----------|--------|-------|
| Language | Go 1.26.5 | Standard library, `goquery`, pure-Go SQLite |
| Fetching | `net/http`, `chromedp` | Direct retrieval for server-rendered pages and Edge/Chrome rendering for dynamic pages |
| HTML parsing | `goquery` | CSS selector extraction (e.g., Roujiaosuo) |
| Data handling | `encoding/json` | `__NUXT__` unpack output and result serialization |
| Storage | `modernc.org/sqlite` | CGO-free driver for straightforward cross-compilation |

## Quick Start

```bash
go build ./...
go test ./...
go vet ./...
```

### CLI

```bash
# Fetch Huinong chili prices for Guangxi
go run ./cmd/fetcher --site cnhnb --province 广西

# Fetch Huinong default product (chili) across all provinces
go run ./cmd/fetcher --site cnhnb --all-provinces

# Fetch facing-heaven chili (朝天椒) prices across all provinces
go run ./cmd/fetcher --site cnhnb --category 朝天椒 --all-provinces

# Fuzzy-search Chinese product names
go run ./cmd/fetcher --search 椒

# Fetch a specific URL and persist to SQLite
go run ./cmd/fetcher --url https://www.cnhnb.com/hangqing/lajiao/ --save
```

Roujiaosuo traversal is opt-in and accepts only Roujiaosuo-hosted `/mall/search.php` URLs whose requested fields include `item_list`. `--max-pages` and `--max-details` each accept `0`–`100` and apply separately to every starting URL. Zero values keep standard single-page behavior. Traversal activates when `--max-pages` exceeds `1` or `--max-details` exceeds `0`. After deduplicating detail links, the crawler fetches up to the requested number of detail pages and merges each result into the corresponding item's `detail` field.

```bash
# Fetch up to 3 Roujiaosuo list pages and details for up to 10 products
go run ./cmd/fetcher --url 'https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=3&minprice=0&maxprice=0' \
  --max-pages 3 --max-details 10 --save

# The dynamic practice page requires local Edge or Chrome. Each quote has text, author, and tags; count is the total.
go run ./cmd/fetcher --url https://quotes.toscrape.com/scroll
```

Only the first rendered batch is extracted. The dynamic practice page accepts only `https://quotes.toscrape.com/scroll` (with an optional trailing slash) and rejects query parameters, ports, and user info. Submit it via the CLI above or `POST /api/tasks`. It does not participate in semantic province or product expansion, and its default fields are `quotes` and `count`.

`fetcher --archive-dir DIR` saves every fetched page before extraction. You can later replay one page offline with `fetcher replay --file <archive> [--fields a,b]`, which writes JSON to stdout, preserves the original capture timestamp, and touches neither the network nor any database. Replay does not re-run multi-page traversal and fails if a requested field is missing.

```bash
go run ./cmd/fetcher --url https://quotes.toscrape.com/scroll --archive-dir archives
go run ./cmd/fetcher replay --file "archives/<name>.json.gz" --fields quotes,count
```

### Local Dashboard

Start the resident service and open [http://localhost:8080/](http://localhost:8080/).

```bash
go run ./cmd/fetcherd
# Or with a config file:
go run ./cmd/fetcherd --config config.yaml
```

<p align="center">
  <img src="docs/dashboard-cnhnb.png" alt="Huinong market" width="640">
</p>
<p align="center"><em>Huinong market module (CNY/jin)</em></p>

<p align="center">
  <img src="docs/dashboard-roujiaosuo.png" alt="Roujiaosuo listings" width="640">
</p>
<p align="center"><em>Roujiaosuo listing module (CNY/ton)</em></p>

Select a site and specify a product for nationwide queries. For the default product, choose one province or all provinces. The dashboard refreshes when jobs finish. Use **Refresh** to jump back to the latest records or **Load more results** to inspect older entries.

### Configuration and API

Explicit CLI flags take precedence over [YAML settings](config.yaml), followed by built-in defaults. Huinong and Roujiaosuo market pages use HTTP fetching, while the dynamic practice page uses browser rendering (requiring local Edge or Chrome).

HTTP retry behavior is configured under `server` in YAML:

| Setting | Default | Description |
|---------|---------|-------------|
| `server.max_retries` | `2` | Maximum retries after the initial failed request; `0` disables retries |
| `server.retry_base_delay` | `2s` | Initial exponential-backoff delay; retrying stops when the computed wait exceeds `30s` |

Transient network errors and HTTP `408`, `429`, `500`, `502`, `503`, and `504` responses trigger retries, using the longer of exponential backoff and `Retry-After`.

Page archiving is disabled by default. Setting `store.archive_dir` (or `fetcherd --archive-dir`) archives list and detail pages before extraction. `store.archive_retention` (or `fetcherd --archive-retention`) controls periodic server-side cleanup, with `0` meaning permanent retention. The one-shot `fetcher --archive-dir` mode does not start automatic cleanup.

```bash
go run ./cmd/fetcherd --config config.yaml --port 8081 --db local.db

# Enable page archives and remove archives older than 168 hours
go run ./cmd/fetcherd --archive-dir archives --archive-retention 168h
```

In another terminal, submit a job and query the results.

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

`POST /api/tasks` and `POST /api/crawl` accept `max_pages` and `max_details` (0–100 each) under the same rules as the CLI.

`POST /api/tasks/{id}/retry` requeues a `failed` task under its original ID. A successful request returns HTTP 202 with an integer `task_id`. For example, retrying task 42 returns `{"task_id":42}`. Invalid IDs return 400, missing tasks return 404, and tasks in any other state return 409.

`GET /api/status` reports process totals under `totals`. The counters track successful fetches (`fetched`), TTL cache hits (`cached`), and failures (`failed`). They reset on restart.

When the service executes a Roujiaosuo traversal task, it saves the cursor to SQLite `task_options.checkpoint` after each completed list page or detail page. Restart recovery for a `running` task and retries of a `failed` task resume from saved progress and skip collected entries. A successful task clears its checkpoint. One-shot CLI runs do not write checkpoints, and traversal tasks do not reuse TTL cache entries.

By default, `fetcherd` schedules and fetches pages in one process. Use one coordinator per SQLite database. On startup, the service resets interrupted `running` tasks to `pending`. Read-only exports can run alongside collection.

Timed schedules pair a flat crawl request with exactly one trigger: `every` (Go duration, at least `1s`) or `daily_at` (`HH:MM` in server local time). Due schedules expand into ordinary tasks. Missed slots coalesce, overlapping runs are skipped while a task remains unfinished, and resuming skips slots missed during a pause. Pausing or deleting affects only future dispatches.

```bash
curl -H 'Content-Type: application/json' \
  -d '{"site":"cnhnb","category":"辣椒","province":"广西","daily_at":"08:00"}' \
  http://localhost:8081/api/schedules

curl http://localhost:8081/api/schedules

curl -X PATCH -H 'Content-Type: application/json' \
  -d '{"paused":true}' \
  http://localhost:8081/api/schedules/1
```

### Distributed Mode

Set the same non-empty, whitespace-free `FG_WORKER_TOKEN` environment variable in every terminal. Start the coordinator first, then launch each worker in its own terminal.

The token authenticates requests under `/internal/worker/`. For cross-host deployments, expose just this path to workers through the HTTPS proxy. Restrict the dashboard and `/api/` to trusted clients.

```bash
# Coordinator: exclusively owns SQLite, extraction, archives, and result persistence. It starts no local browser.
go run ./cmd/fetcherd --distributed --port 8080 --db fetcher.db

# HTTP worker: fetches pages only
go run ./cmd/fetcherd worker --coordinator http://127.0.0.1:8080 --name node-a

# Optional browser worker: also handles tasks that require rendering
go run ./cmd/fetcherd worker --coordinator http://127.0.0.1:8080 --name node-b --browser
```

The coordinator dispatches page fetches over HTTP and handles extraction, cleaning, archiving, and SQLite writes. Each task type needs at least one capable worker. A worker claims one page at a time and handles HTTP by default. Add `--browser` to enable browser tasks as well.

Give each worker a unique name of 1–64 characters. Start with an ASCII letter or digit. Subsequent characters may also include `_`, `.`, and `-`.

Workers allow plain `http://` only for loopback addresses. For cross-host deployments, place a TLS reverse proxy in front of the coordinator and point `--coordinator` at its `https://` endpoint.

Distributed mode supports public pages only. The coordinator rejects fetch requests with cookies or custom headers. For HTTP tasks, workers reject redirects that change the host or port, downgrade HTTPS to HTTP, or point to a URL that no registered extractor matches. Browser tasks use the browser’s own redirect handling.

In distributed mode, `GET /api/status` also returns `cluster` with `waiting`, `leased`, `reassigned`, and `workers`. Each worker entry includes `name`, `browser`, `online`, `busy`, `last_seen`, and `completed`. The coordinator keeps leases in memory and persists tasks and traversal progress in SQLite.

### Data Export

By default, export reads the current result for each URL from `fetcher.db` and writes a JSON array to stdout. `--format` accepts `json`, `jsonl`, or `csv`; `--site` accepts `cnhnb`, `roujiaosuo`, or `all`; `--url` applies an exact URL filter; and `--output` writes to a file. `--history` exports successful scrape history instead. `--from` and `--until` use RFC3339 and form the half-open interval `[from, until)`; both require `--history`.

```bash
# Export current results as CSV
go run ./cmd/fetcher export --db local.db --format csv --output current.csv

# Export history snapshots for one site and time window
go run ./cmd/fetcher export --db local.db --format jsonl --history \
  --site cnhnb --from 2026-01-01T00:00:00Z --until 2026-02-01T00:00:00Z \
  --output cnhnb-history.jsonl
```

### Collection Health

The `site_health` array in `GET /api/status` reports actual in-process collection per site through `successes`, `failures`, `consecutive_failures`, `checked_fields`, `missing_fields`, `avg_ms`, `last_success`, `last_count`, and `warnings`. TTL cache hits are excluded. Warnings cover missing requested fields (`missing_fields`), at least three consecutive failures (`failures`), empty lists (`empty`), and a row count that drops by more than half for the same URL, field, and page limit (`row_drop`). Health data lives in memory and resets on restart.

### Capabilities and API Endpoints

| Capability | Method | Path | Description |
|------------|--------|------|-------------|
| Semantic crawl | POST | `/api/crawl` | Expand a request and enqueue tasks, optionally with Roujiaosuo traversal limits |
| Single-URL crawl | POST | `/api/tasks` | Submit one URL task with optional traversal limits, and submit the dynamic practice page here |
| Task lookup | GET | `/api/tasks`, `/api/tasks/{id}` | List tasks with `status` and `limit`, or fetch one task |
| Failed-task retry | POST | `/api/tasks/{id}/retry` | Requeue a `failed` task with its original ID; returns `202` |
| Current results | GET | `/api/results` | Exact `?url=` lookup or pagination with `offset` and `limit` |
| History snapshots | GET | `/api/history` | Optional `url`, `from`, `until`, and pagination; successful samples only |
| Schedule management | GET, POST | `/api/schedules` | List or create timed schedules |
| Schedule updates | PATCH, DELETE | `/api/schedules/{id}` | Pause/resume or delete a schedule |
| Site catalog | GET | `/api/sites` | Return sites, categories, and provinces |
| Service status | GET | `/api/status` | Return active task count, poll state, process-lifetime `totals`, and `site_health`, plus `cluster` in distributed mode |
| Dashboard | GET | `/` | Serve the embedded page |

The store keeps one current result per URL. Within the TTL, an ad hoc single-page task reuses a successful result only if it covers all requested fields, and cache hits append no history. Periodic samples and traversal tasks bypass the TTL and fetch fresh pages. Every successful sample updates the current result and appends a history snapshot. See the [architecture](docs/architecture.en.md) and [development plan](docs/dev-plan.en.md) for details.

## Integrated Sites

| Site | Package | Data | Price unit | Status |
|------|---------|------|------------|--------|
| Huinong (`cnhnb.com`) | [sites/cnhnb/](internal/crawler/extractor/sites/cnhnb/) | Daily market prices by origin | CNY/jin | Active |
| Roujiaosuo (`roujiaosuo.com`) | [sites/roujiaosuo/](internal/crawler/extractor/sites/roujiaosuo/) | Meat listings | CNY/ton | Active |
| Quotes practice page (`quotes.toscrape.com`) | [extractor/quotes.go](internal/crawler/extractor/quotes.go) | Dynamically rendered `quotes` and `count` | — | Browser practice page |

### Filtering and Mapping Notes

Province IDs differ by site. [internal/geo](internal/geo/) normalizes short and official names (for example, both 广西 and 广西壮族自治区 map to 广西).

| Site | Province filter | Mapping file | Notes |
|------|-----------------|--------------|-------|
| Huinong | Third ID in the `cdlist` route | [cnhnb/provinces.go](internal/crawler/extractor/sites/cnhnb/provinces.go) | Gaps at 1, 2, 9 and 22. Municipalities use 45081–45084. Guangxi = 20. |
| Roujiaosuo | `cangku` query parameter | [roujiaosuo/provinces.go](internal/crawler/extractor/sites/roujiaosuo/provinces.go) | Contiguous 0–34 (0 = all, Tianjin = 3, Guangxi = 21). |

- **Huinong** covers 63 top-level categories and 29 chili subcategories. Entries with a `cateId` use `cdlist`. Those without one support only nationwide queries through slug pages. [cnhnb/categories.go](internal/crawler/extractor/sites/cnhnb/categories.go)
- **Roujiaosuo** covers 8 meat categories and about 100 subcategories. Unmatched terms fall back to `kw` keyword search. You can search for terms such as 猪肉 or 五花肉. [roujiaosuo/categories.go](internal/crawler/extractor/sites/roujiaosuo/categories.go)

## Adding a Site

Implement and register an `Extractor` in a new site subpackage, then add a blank import in both `cmd/fetcher` and `cmd/fetcherd`. See [Section 8 of the architecture document](docs/architecture.en.md#8-adding-a-site).

## Compliance

- Respect target sites’ `robots.txt` directives and terms of service.
- Use rate limiting and jitter. Respect anti-bot controls.
- Collect only public data and exclude personal information.

## License

[Apache-2.0](LICENSE)
