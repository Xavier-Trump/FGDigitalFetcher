[![简体中文](https://img.shields.io/badge/%E7%AE%80%E4%BD%93%E4%B8%AD%E6%96%87-blue)](README.md)

# FGDigitalFetcher — Agricultural Product Price Crawler

> **Background**: FGDigitalFetcher began as an agricultural price crawler during my internship, where I mainly worked on the service and crawler layers. I later independently built out the self-hosted HTTP API, resident scheduler, SQLite persistence, local dashboard, and SPA scraping framework (`BrowserFetcher`) into a complete end-to-end system.

FGDigitalFetcher is a Go price-scraping service for agricultural markets such as Huinong (`cnhnb.com`) and Roujiaosuo (`roujiaosuo.com`). It supports nationwide province traversal, Chinese category and keyword queries, a pure-Go Nuxt2 unpacker, jittered rate limiting, scheduled collection, history snapshots, and SQLite persistence.

## Features

- **Multi-site extractors**: Huinong and Roujiaosuo are integrated through a shared extractor registry
- **Nationwide province traversal**: per-site province-to-ID tables normalized via `internal/geo` for short and official names
- **Chinese product lookup**: Huinong (63 top-level categories + 29 chili subcategories) and Roujiaosuo (8 meat categories + ~100 subcategories, with `kw` keyword fallback)
- **Semantic field extraction**: callers request field names (such as `price_list` and `avg_price`) while selectors stay inside each site's extractor
- **Nuxt2 unpacker**: restores Huinong's embedded JS market payload to JSON in pure Go without a browser or Node.js
- **Request pacing**: per-site rate limiting with random jitter (`[-21%, +100%)`) to reduce blocking risk
- **Cleaning pipeline**: composable whitespace trimming, content checks, field validation, type conversion, and normalization
- **SQLite storage**: WAL mode, soft deletes, one current record per URL plus append-only history snapshots, with zero CGO dependencies
- **Resident scheduling**: self-hosted HTTP API paired with a `Scheduler` for queueing, claiming, scraping, and persistence
- **Timed schedules**: fixed-interval or daily local-time collection with pause, resume, and delete controls
- **History snapshots**: one current result per URL plus an append-only record for every successful sample
- **Multi-format export**: site, URL, and time-window filters for `json`, `jsonl`, and `csv`
- **Retries and runtime metrics**: exponential backoff for HTTP fetch errors, same-ID requeue for failed tasks, and process-local status counters

## Tech Stack

| Component | Choice | Notes |
|-----------|--------|-------|
| Language | Go 1.26.5 | Standard library, `goquery`, pure-Go SQLite |
| Fetching | `net/http` | Direct retrieval for server-rendered pages |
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

Explicit CLI flags take precedence over [YAML settings](config.yaml), followed by built-in defaults. Both current sites use HTTP fetching. Browser-based fetching requires Edge or Chrome on the host.

HTTP retry behavior is configured under `server` in YAML:

| Setting | Default | Description |
|---------|---------|-------------|
| `server.max_retries` | `2` | Maximum retries after the initial failed request; `0` disables retries |
| `server.retry_base_delay` | `2s` | Initial exponential-backoff delay; retrying stops when the computed wait exceeds `30s` |

Transient network errors and HTTP `408`, `429`, `500`, `502`, `503`, and `504` responses trigger retries. The wait uses the longer of exponential backoff and `Retry-After`.

```bash
go run ./cmd/fetcherd --config config.yaml --port 8081 --db local.db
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
```

`POST /api/tasks/{id}/retry` accepts only `failed` tasks, requeues the original task ID, and returns `202` with `{"task_id":42}`. A missing task returns `404`; any other status returns `409`. `GET /api/status` includes process-lifetime `totals`: `fetched` (completed by a real fetch), `cached` (TTL cache hits), and `failed` (failed tasks). These counters are not persisted and reset when the process restarts.

Run one `fetcherd` instance per SQLite database. On startup it returns interrupted `running` tasks to `pending`. The export command can read the same database while collection is active.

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

### Capabilities and API Endpoints

| Capability | Method | Path | Description |
|------------|--------|------|-------------|
| Semantic crawl | POST | `/api/crawl` | Expand a request and enqueue tasks |
| Single-URL crawl | POST | `/api/tasks` | Submit one URL task |
| Task lookup | GET | `/api/tasks`, `/api/tasks/{id}` | List tasks with `status` and `limit`, or fetch one task |
| Failed-task retry | POST | `/api/tasks/{id}/retry` | Requeue a `failed` task with its original ID; returns `202` |
| Current results | GET | `/api/results` | Exact `?url=` lookup or pagination with `offset` and `limit` |
| History snapshots | GET | `/api/history` | Optional `url`, `from`, `until`, and pagination; successful samples only |
| Schedule management | GET, POST | `/api/schedules` | List or create timed schedules |
| Schedule updates | PATCH, DELETE | `/api/schedules/{id}` | Pause/resume or delete a schedule |
| Site catalog | GET | `/api/sites` | Return sites, categories, and provinces |
| Service status | GET | `/api/status` | Return active task count, last poll time and error, plus process-lifetime `totals` |
| Dashboard | GET | `/` | Serve the embedded page |

The store keeps one current result per URL. Within the TTL, an ad hoc task reuses a successful result only when it covers every requested field, and a cache hit appends no history. Periodic samples bypass the TTL, so every actual execution performs a real scrape. Every successful sample updates the current result and appends a history snapshot. See the [architecture](docs/architecture.en.md) and [development plan](docs/dev-plan.en.md) for details.

## Integrated Sites

| Site | Package | Data | Price unit | Status |
|------|---------|------|------------|--------|
| Huinong (`cnhnb.com`) | [sites/cnhnb/](internal/crawler/extractor/sites/cnhnb/) | Daily market prices by origin | CNY/jin | Active |
| Roujiaosuo (`roujiaosuo.com`) | [sites/roujiaosuo/](internal/crawler/extractor/sites/roujiaosuo/) | Meat listings | CNY/ton | Active |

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
- Collect only public market data and exclude personal information.

## License

[Apache-2.0](LICENSE)
