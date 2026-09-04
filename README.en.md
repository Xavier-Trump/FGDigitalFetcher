[![简体中文](https://img.shields.io/badge/%E7%AE%80%E4%BD%93%E4%B8%AD%E6%96%87-blue)](README.md)

# FGDigitalFetcher — Agricultural Product Price Crawler

> **Background**: FGDigitalFetcher is a price crawler for agricultural products that I originally started during my internship. At the time, I was primarily responsible for developing the service and crawler layers. Since then, I have independently built out the rest of the application — the self-hosted HTTP API, the resident scheduler, SQLite persistence, the data dashboard, and SPA scraping (BrowserFetcher) — completing the full software architecture.

FGDigitalFetcher is a price-scraping service written in Go. It fetches daily market prices from sites such as Huimin Net (惠农网) and Roujiaosuo (肉交所), supports province-wide traversal across the country, lookup by Chinese product name or keyword, features a built-in Nuxt2 unpacker and anti-crawler rate limiting, and persists cleaned, validated data to SQLite.

## Features

- **Multi-site support**: Huimin Net (agricultural prices) and Roujiaosuo (meat listings) are integrated; adding a site takes just one Extractor file
- **Nationwide province traversal**: each site maintains its own "province → site ID" mapping (the two sites use different numbering schemes); province short names and full names are normalized, so you can crawl all provinces in one go
- **Product search by Chinese name**: Huimin Net (63 top-level categories + 29 chili subcategories) and Roujiaosuo (8 meat categories + ~100 subcategories) both support Chinese-name lookup; Roujiaosuo also supports arbitrary Chinese keyword search
- **Semantic field extraction**: callers pass only field names (e.g. `price_list`, `avg_price`); the CSS selectors are maintained inside each site's Extractor, so a page redesign only touches that one file
- **Nuxt2 IIFE unpacker**: Huimin Net embeds its market data in minified JS; a pure-Go unpacker restores it to JSON — no browser or Node needed
- **Anti-crawler defense**: request intervals carry random jitter ([-21%, +100%)), producing human-like timing and lowering ban risk
- **Data-cleaning pipeline**: trim whitespace → content validation → field validation → type conversion → normalization, composable
- **SQLite persistence**: WAL mode, soft delete, URL dedup (TTL), zero external dependencies
- **Pull-based operation**: self-hosted HTTP API + resident Scheduler — enqueue → poll → scrape → store, fully automatic

## Tech Stack

| Component | Choice | Notes |
|-----------|--------|-------|
| Language | Go 1.26 | stdlib + goquery + modernc SQLite |
| Fetching | `net/http` | direct fetch of server-rendered pages |
| HTML parsing | `goquery` | jQuery-style selectors, used for HTML sites like Roujiaosuo |
| Data extraction | `encoding/json` | Huimin Net `__NUXT__` data, Extractor output |
| Storage | `modernc.org/sqlite` | pure-Go driver, no CGO, compiles directly on Windows/Linux |

## Quick Start

```bash
# Build
go build ./...

# Run all tests
go test ./...

# Static analysis
go vet ./...
```

### Run the CLI

```bash
# Fetch Huimin Net chili (Guangxi)
go run ./cmd/fetcher --site cnhnb --province 广西

# Fetch Huimin Net chili (all provinces)
go run ./cmd/fetcher --site cnhnb --all-provinces

# Fetch Tianjiao chili across all provinces
go run ./cmd/fetcher --site cnhnb --category 朝天椒 --all-provinces

# Fuzzy-search product names in Chinese
go run ./cmd/fetcher --search 椒

# Fetch a specific URL and write to SQLite
go run ./cmd/fetcher --url https://www.cnhnb.com/hangqing/lajiao/ --save
```

### Local Data Dashboard

The resident service ships a built-in dashboard. After starting it, open http://localhost:8080/ in a browser:

```bash
go run ./cmd/fetcherd            # or: go run ./cmd/fetcherd --config config.yaml
```

<p align="center">
  <img src="docs/dashboard-cnhnb.png" alt="Huimin Net market" width="640">
</p>
<p align="center"><em>Huimin Net market module (CNY/jin)</em></p>

<p align="center">
  <img src="docs/dashboard-roujiaosuo.png" alt="Roujiaosuo listings" width="640">
</p>
<p align="center"><em>Roujiaosuo listing module (CNY/ton)</em></p>

The dashboard supports: per-site modules that aggregate results (Huimin Net / Roujiaosuo), product search & selection (Huimin Net's 63 categories + Roujiaosuo's 8 major ones), province filtering, and one-click scraping (auto-refresh on completion). It does not poll constantly — data is pulled via a manual "Refresh" button.

## Architecture Overview

```mermaid
flowchart TB
    API["HTTP API (self-hosted)"]
    SVC["Service layer (resident Scheduler)"]
    ORCH["Orchestrator<br/>URL validation → routing → rate limiting (jitter)<br/>→ fetch → extract → Pipeline cleaning"]
    CRL["Crawler layer: fetcher → extractor → pipeline<br/>Store layer: SQLite persistence + dedup"]

    API <-->|"poll tasks / report results"| SVC
    SVC --> ORCH
    ORCH --> CRL
```

### Core Data Flow

```mermaid
flowchart TB
    subgraph s1["Request intake & validation"]
        direction LR
        A["API passes {URL, field list}"] --> B["validateURL"] --> C["Match routes to site Extractor"] --> D["RateLimit wait (with jitter)"]
    end
    subgraph s2["Scrape & persist"]
        direction RL
        E["Fetcher fetches page"] --> F["Extractor extracts by field name"] --> G["Pipeline cleans & validates"] --> H["SQLite stores + returns ScrapeResult"]
    end
    D --> E
```

## Directory Structure

```
fetcher/
├── cmd/
│   ├── fetcher/
│   │   └── main.go               # one-shot CLI (--site / --province / --category / --search, etc.)
│   └── fetcherd/
│       └── main.go               # resident service entry (HTTP API + Scheduler)
├── internal/
│   ├── crawler/
│   │   ├── fetcher/              # fetch layer: HTTPFetcher, BrowserFetcher (chromedp, Edge/Chrome)
│   │   ├── extractor/            # extraction layer
│   │   │   ├── interface.go      # Extractor interface + ProvinceURLBuilder / CategoryURLBuilder
│   │   │   ├── registry.go       # registry: Register / Match / All
│   │   │   ├── base.go           # shared helpers
│   │   │   └── sites/            # ★ site implementations (one subpackage per site, self-registering)
│   │   │       ├── cnhnb/              # Huimin Net: agricultural prices (CNY/jin)
│   │   │       └── roujiaosuo/         # Roujiaosuo: meat listings (CNY/ton)
│   │   ├── orchestrator/         # orchestrator: full pipeline + rate-limit jitter
│   │   ├── pipeline/             # cleaning pipeline: 5 pluggable steps
│   │   └── middleware/           # per-site rate limiter (staggered concurrent requests)
│   ├── geo/                      # province alias normalization (short name / full name → short name)
│   ├── model/                    # data models: Page, ScrapeResult, Task, FieldError, etc.
│   ├── store/                    # persistence: SQLite impl + interface abstraction (results + tasks)
│   ├── task/                     # semantic request → URL-list expansion (shared by CLI & API)
│   └── service/                  # service layer: Scheduler + HTTP API + dashboard (dashboard.html)
├── config/
│   └── config.go                 # config struct + Default + Load (YAML)
├── config.yaml                   # sample config file
├── docs/
│   ├── architecture.md           # architecture document
│   └── dev-plan.md               # development plan
└── LICENSE                       # Apache-2.0
```

## Integrated Sites

| Site | Files | Data | Price unit | Status |
|------|-------|------|-----------|--------|
| Huimin Net `cnhnb.com` | `sites/cnhnb/` | daily per-origin market prices | CNY/jin | ✅ working |
| Roujiaosuo `roujiaosuo.com` | `sites/roujiaosuo/` | meat product listings | CNY/ton | ✅ working |

### Site filtering notes

The two sites use incompatible province ID schemes, so each maintains its own "province → ID" mapping (in each site subpackage's `provinces.go`); province input is normalized via `internal/geo` (short or full names both work — "广西" and "广西壮族自治区" both resolve to "广西"):

| Site | Province dimension | Mapping file | Notes |
|------|-------------------|-------------|-------|
| Huimin Net | 3rd URL segment "province ID" | `cnhnb/provinces.go` | IDs have gaps (1/2/9/22 missing); municipalities in 45081–45084; Guangxi=20 |
| Roujiaosuo | `cangku` parameter | `roujiaosuo/provinces.go` | contiguous 0–34 (0=all, Guangxi=21, Tianjin=3) |

**Product dimension**: Huimin Net supports Chinese product names (`cnhnb/categories.go`, 63 top-level categories + 29 chili subcategories; nationwide search uses the slug route, province filtering requires cateId, some categories are incomplete); Roujiaosuo supports Chinese category names (`roujiaosuo/categories.go`, 8 meat categories + ~100 subcategories), and any input that misses the category table automatically falls back to a `kw` keyword search — so Roujiaosuo also handles arbitrary words like "猪肉" (pork) or "五花肉" (pork belly).

## Adding a New Site

1. Create a new site subpackage under `internal/crawler/extractor/sites/` (e.g. `sites/your_site/`)
2. Implement the `Extractor` interface (`Match` / `FetcherType` / `Extract` / `RateLimit` / `AuthProvider`)
3. Call `extractor.Register(&YourExtractor{})` in `init()` to self-register
4. Add a blank import in `cmd/fetcher` to trigger registration
5. Put real page fixtures under the subpackage's `testdata/` and write tests

See `docs/architecture.md` §7 for details.

## Current Progress

| Stage | Status |
|-------|--------|
| Fetcher layer | ✅ done |
| Extractor layer (Huimin Net + Roujiaosuo) | ✅ done |
| Orchestrator | ✅ done (with integration tests) |
| Pipeline layer | ✅ done |
| Store layer (SQLite) | ✅ done |
| Nationwide province traversal + Chinese product search | ✅ done |
| Service layer + HTTP API | ✅ done |
| BrowserFetcher (SPA pages, Edge/Chrome) | ✅ done |

## Compliance

Scraping follows these principles:
- Respect the target site's `robots.txt` and terms of service
- Rate-limited crawling (RateLimit + random jitter), no adversarial anti-crawler bypass
- Collect only public data, never personal information

## License

[Apache-2.0](LICENSE)
