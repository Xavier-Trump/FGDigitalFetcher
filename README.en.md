[![简体中文](https://img.shields.io/badge/%E7%AE%80%E4%BD%93%E4%B8%AD%E6%96%87-blue)](README.md)

# FGDigitalFetcher — Agricultural Product Price Crawler

> **Background**: FGDigitalFetcher began as an agricultural price crawler during my internship, where I mainly worked on the service and crawler layers. I later independently built out the self-hosted HTTP API, resident scheduler, SQLite persistence, local dashboard, and SPA scraping framework (`BrowserFetcher`) into a complete end-to-end system.

FGDigitalFetcher is a Go service for collecting public data from Huinong (`cnhnb.com`), Roujiaosuo (`roujiaosuo.com`), and the dynamic practice page `quotes.toscrape.com/scroll`. It runs in a single-machine mode by default and can also coordinate multiple fetch-only workers from a central scheduler. It supports nationwide province traversal, Chinese category and keyword queries, HTTP and browser fetching, a pure-Go Nuxt2 unpacker, jittered rate limiting, scheduled collection, history snapshots, page archives and replay, and SQLite persistence.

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

Roujiaosuo traversal is opt-in and accepts only Roujiaosuo-hosted `/mall/search.php` URLs whose requested fields include `item_list`. `--max-pages` and `--max-details` each accept `0`–`100` and apply separately to every starting URL. Zero values retain ordinary single-page behavior. Traversal is active when `--max-pages` is greater than `1` or `--max-details` is greater than `0`. After detail links are deduplicated, up to the requested limits are fetched and merged into each item's `detail` field.

```bash
# Fetch up to 3 Roujiaosuo list pages and details for up to 10 products
go run ./cmd/fetcher --url 'https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=3&minprice=0&maxprice=0' \
  --max-pages 3 --max-details 10 --save

# The dynamic practice page requires local Edge or Chrome. Each quote has text, author, and tags; count is the total.
go run ./cmd/fetcher --url https://quotes.toscrape.com/scroll
```

Only the first rendered batch is extracted. The dynamic practice page accepts only `https://quotes.toscrape.com/scroll` (with an optional trailing slash) and rejects query parameters, ports, and user information. Submit it through the CLI above or the service's `POST /api/tasks`. It does not participate in semantic province or product expansion. Its default fields are `quotes` and `count`. `fetcher --archive-dir DIR` saves every fetched page before extraction. The archive can later be replayed offline with `fetcher replay --file <archive> [--fields a,b]`, which writes JSON to stdout, keeps the original capture time, and touches neither the network nor any database. Replay processes one page, does not re-run multi-page traversal, and fails when a requested field is missing.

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

Select a site and enter a product for nationwide queries. For the default product, choose one province or all provinces. The dashboard refreshes after jobs complete. Use **Refresh** to see the latest records or **Load more results** to view older entries.

### Configuration and API

Explicit CLI flags take precedence over [YAML settings](config.yaml), followed by built-in defaults. Huinong and Roujiaosuo market pages use HTTP fetching, while the dynamic practice page uses browser rendering. Browser-based fetching requires Edge or Chrome on the host.

HTTP retry behavior is configured under `server` in YAML:

| Setting | Default | Description |
|---------|---------|-------------|
| `server.max_retries` | `2` | Maximum retries after the initial failed request; `0` disables retries |
| `server.retry_base_delay` | `2s` | Initial exponential-backoff delay; retrying stops when the computed wait exceeds `30s` |

Transient network errors and HTTP `408`, `429`, `500`, `502`, `503`, and `504` responses trigger retries. The wait uses the longer of exponential backoff and `Retry-After`.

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

`POST /api/tasks` and `/api/crawl` accept `max_pages` and `max_details` (`0`–`100`) with the same rules as the CLI. `POST /api/tasks/{id}/retry` accepts only `failed` tasks, requeues the original task ID, and returns `202` with `{"task_id":42}`. A missing task returns `404`, while any other status returns `409`. `GET /api/status` includes process-lifetime `totals`: `fetched` (completed by a real fetch), `cached` (TTL cache hits), and `failed` (failed tasks). These counters are not persisted and reset when the process restarts.

When the service executes a Roujiaosuo traversal task, it saves the cursor to SQLite `task_options.checkpoint` after each completed list page or detail page. Restart recovery for a `running` task and retries of a `failed` task resume from saved progress and skip collected entries. A successful task clears its checkpoint. One-shot CLI runs do not write checkpoints, and traversal tasks do not reuse TTL cache entries.

By default, `fetcherd` runs as a single-machine instance with local scheduling and fetching. Only one coordinator may own each SQLite database. On startup it returns interrupted `running` tasks to `pending`. The export command can read the same database while collection is active.

Timed schedules take a flat crawl request plus exactly one trigger: `every` in Go duration format (at least `1s`) or `daily_at` as `HH:MM` on the server's local clock. Due schedules expand into ordinary tasks; multiple missed slots coalesce, overlapping runs are skipped while a task is unfinished, and resuming skips slots missed during the pause. Pausing or deleting a schedule only affects future dispatches.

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

Set the same non-empty `FG_WORKER_TOKEN` environment variable in each terminal. Use a token without whitespace. Run the coordinator and each worker in separate terminals, starting with the coordinator.

The token authenticates requests under `/internal/worker/`. For cross-host deployments, expose just this path to workers through the HTTPS proxy. Restrict the dashboard and `/api/` to trusted clients.

```bash
# Coordinator: exclusively owns SQLite, extraction, archives, and result persistence. It starts no local browser.
go run ./cmd/fetcherd --distributed --port 8080 --db fetcher.db

# HTTP worker: fetches pages only
go run ./cmd/fetcherd worker --coordinator http://127.0.0.1:8080 --name node-a

# Optional browser worker: also handles tasks that require rendering
go run ./cmd/fetcherd worker --coordinator http://127.0.0.1:8080 --name node-b --browser
```

In distributed mode, the coordinator and workers communicate through an HTTP API. The coordinator needs at least one worker capable of handling the submitted fetch type. HTTP-only workers cannot claim browser jobs, while a `--browser` worker can handle either kind of job, one page at a time. Workers only fetch and return raw pages. Extraction, cleaning, archiving, and all SQLite writes remain on the coordinator. Give each worker a unique name. Names start with an ASCII letter or digit, may continue with ASCII letters, digits, `_`, `.`, or `-`, and are at most 64 characters long.

Workers allow plain `http://` only for loopback addresses and require `https://` for every other coordinator address. For cross-machine deployment, put a TLS reverse proxy in front of the coordinator and point `--coordinator` at the HTTPS endpoint. In distributed mode, `GET /api/status` includes `cluster` with `waiting`, `leased`, `reassigned`, and `workers` state. Each worker entry has `name`, `browser`, `online`, `busy`, `last_seen`, and `completed`. This lease view lives in coordinator memory, while tasks and traversal progress remain persisted in SQLite.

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

The `site_health` array in `GET /api/status` reports actual in-process collection per site through `successes`, `failures`, `consecutive_failures`, `checked_fields`, `missing_fields`, `avg_ms`, `last_success`, `last_count`, and `warnings`. TTL cache hits are excluded. Warnings cover missing requested fields (`missing_fields`), at least three consecutive failures (`failures`), empty lists (`empty`), and a row count that drops by more than half for the same URL, field, and page limit (`row_drop`). Health data stays in memory, resets on restart, and supports runtime observation rather than persistent auditing.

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

The store keeps one current result per URL. Within the TTL, an ad hoc task reuses a successful result only when it covers every requested field, and a cache hit appends no history. Periodic samples bypass the TTL, so every actual execution performs a real scrape. Every successful sample updates the current result and appends a history snapshot. See the [architecture](docs/architecture.en.md) and [development plan](docs/dev-plan.en.md) for details.

## Integrated Sites

| Site | Package | Data | Price unit | Status |
|------|---------|------|------------|--------|
| Huinong (`cnhnb.com`) | [sites/cnhnb/](internal/crawler/extractor/sites/cnhnb/) | Daily market prices by origin | CNY/jin | Active |
| Roujiaosuo (`roujiaosuo.com`) | [sites/roujiaosuo/](internal/crawler/extractor/sites/roujiaosuo/) | Meat listings | CNY/ton | Active |
| Quotes practice page (`quotes.toscrape.com`) | [extractor/quotes.go](internal/crawler/extractor/quotes.go) | Dynamically rendered `quotes` and `count` | — | Browser practice page |

### Filtering and Mapping Notes

Province IDs differ by site. [internal/geo](internal/geo/) normalizes short and official names. For example, 广西 and 广西壮族自治区 both map to 广西.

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
