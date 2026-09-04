# FGDigitalFetcher — Architecture

> This document describes the architecture, directory structure, core interfaces, and data models of the **actual implementation**.
> Differences from the original design and not-yet-implemented items are collected in the "Planned" section at the end.

## 0. Positioning & Design Goals

FGDigitalFetcher is a price-scraping service written in Go. It fetches daily market prices from Huimin Net and Roujiaosuo, persists them to SQLite, and exposes an HTTP API and a data dashboard.

- **Self-hosted API layer**: no dependency on an external team — the service ships its own HTTP API (submit task / query task / query result / query status), driven by an internal resident Scheduler
- **Semantic fields**: callers pass only field names (e.g. `price_list`, `avg_price`); CSS selectors live inside each site's Extractor, so a page redesign only touches one file
- **Modular**: one responsibility per component, decoupled via interfaces; adding a site requires zero changes to core code
- **Dual-mode scraping**: direct HTTP fetch (server-rendered pages) + headless browser (SPA/JS-rendered pages, chromedp driving Edge/Chrome)
- **Single-dev / mid-scale**: single-file SQLite, zero ops; global + per-site rate limiting against anti-crawler measures

## 1. Overall Architecture

```mermaid
flowchart TB
    subgraph CMD["Entrypoints"]
        cli["cmd/fetcher<br/>one-shot CLI"]
        daemon["cmd/fetcherd<br/>resident service"]
    end

    subgraph Service["Service layer"]
        api["HTTP API<br/>submit / query tasks / query results / query status<br/>+ dashboard (dashboard.html)"]
        sc["Scheduler (resident)<br/>poll tasks table → claim → execute concurrently → write back status"]
        api --> sc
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
        orch --> mid
    end

    subgraph Store["Store layer"]
        sqlite[("SQLite<br/>scrape_results + tasks")]
    end

    Service --> Crawler
    Crawler --> Store
    Service --> Store
```

**Data flow in one sentence:**

> HTTP API (or CLI) submits a task → Scheduler polls the `tasks` table and claims pending tasks → Orchestrator validates the URL and routes to the matching Extractor → Fetcher gets the page → Extractor extracts by field name → Pipeline cleans and validates → result is written to `scrape_results` and the task status is written back.

## 2. Directory Structure

```
FGDigitalFetcher/                        # project root
├── cmd/
│   ├── fetcher/
│   │   └── main.go                      # one-shot CLI (--site/--province/--category/--search/--url)
│   └── fetcherd/
│       └── main.go                      # resident service entry (HTTP API + Scheduler)
├── config/
│   └── config.go                        # Config struct + Default + Load(YAML)
├── config.yaml                          # sample config file
├── internal/
│   ├── service/                         # service layer
│   │   ├── service.go                   # Service: Start / Stop (wires store+scheduler+orchestrator)
│   │   ├── scheduler.go                 # resident Scheduler + executor interface
│   │   ├── httpapi.go                   # HTTP routes + dashboard (embeds dashboard.html)
│   │   └── dashboard.html               # dashboard page (embedded into the binary)
│   ├── store/                           # persistence layer
│   │   ├── interface.go                 # Store interface (results + tasks + dedup)
│   │   ├── sqlite.go                    # SQLiteStore (results)
│   │   ├── task_store.go                # SQLiteStore (tasks)
│   │   └── migration.go                 # schema & indexes
│   ├── crawler/
│   │   ├── orchestrator/
│   │   │   ├── orchestrator.go          # orchestrator: validate→route→limit→fetch→extract→pipeline
│   │   │   └── validate.go              # validateURL
│   │   ├── fetcher/
│   │   │   ├── interface.go             # Fetcher interface + FetchOptions
│   │   │   ├── http.go                  # HTTPFetcher
│   │   │   ├── browser.go               # BrowserFetcher (chromedp, Edge/Chrome)
│   │   │   ├── job_windows.go           # Windows Job Object (kill browser process tree)
│   │   │   └── job_other.go             # no-op on non-Windows
│   │   ├── extractor/
│   │   │   ├── interface.go             # Extractor + optional interfaces (SiteNamer/ProvinceURLBuilder/CategoryURLBuilder)
│   │   │   ├── registry.go              # registry: Register / Match / All
│   │   │   ├── base.go                  # shared helpers
│   │   │   └── sites/
│   │   │       ├── cnhnb/               # Huimin Net (CNY/jin)
│   │   │       └── roujiaosuo/          # Roujiaosuo (CNY/ton)
│   │   ├── pipeline/                    # cleaning pipeline: 5 steps
│   │   └── middleware/
│   │       └── ratelimit.go             # per-site rate limiter (staggered concurrent requests)
│   ├── task/
│   │   └── expand.go                    # semantic request → URL-list expansion (shared by CLI & API)
│   ├── geo/
│   │   └── provinces.go                 # province alias normalization
│   └── model/
│       ├── page.go                      # Page
│       ├── result.go                    # ScrapeResult / FieldResult / FieldError / ResultMeta
│       └── task.go                      # Task / TaskStatus / CrawlRequest
├── docs/
│   ├── architecture.md                  # this document
│   └── dev-plan.md                      # development plan
└── LICENSE
```

## 3. Core Interfaces

### 3.1 Extractor (core extension point)

```go
// internal/crawler/extractor/interface.go

type Extractor interface {
    Match(rawURL string) bool                                          // does this extractor own the URL
    FetcherType() FetcherType                                          // recommended fetch method
    Extract(page *model.Page, fields []string) (map[string]any, error) // extract by field name
    RateLimit() time.Duration                                          // per-site request interval
    AuthProvider() AuthProvider                                        // login auth, nil if not needed
}

type FetcherType int
const (
    FetcherHTTP    FetcherType = iota // net/http direct fetch
    FetcherBrowser                    // headless browser
)

type AuthProvider interface {
    GetCookies(ctx context.Context) ([]*http.Cookie, error)
    Invalidate()
}
```

**Optional capability interfaces** (detected by the driver layer via type assertion; implement as needed):

```go
// Site identity (for --site filtering, logging, dashboard grouping)
type SiteNamer interface { Name() string }

// Build crawl URLs by province
type ProvinceURLBuilder interface {
    ProvinceURL(province string) (url string, ok bool)
    Provinces() []string
}

// Build crawl URLs by Chinese product name
type CategoryURLBuilder interface {
    BuildURL(category, province string) (url string, err error)
    SearchCategories(query string) []string   // substring fuzzy search (empty query returns empty)
    AllCategories() []string                  // all products (for the dashboard picker)
}
```

### 3.2 Fetcher

```go
// internal/crawler/fetcher/interface.go

type Fetcher interface {
    Fetch(ctx context.Context, url string, opts FetchOptions) (*model.Page, error)
    Name() string
}

type FetchOptions struct {
    Timeout time.Duration
    Headers http.Header
    Cookies []*http.Cookie
}
```

Two implementations:
- **HTTPFetcher**: `net/http` direct fetch, 10MB response cap, 30s default timeout
- **BrowserFetcher**: chromedp driving a headless browser. Note: chromedp's built-in ExecAllocator relies on the browser printing its DevTools address to stdout, but Edge on Windows does not — so it instead **launches the browser manually + polls `/json/version` for the WebSocket URL + connects via `chromedp.NewRemoteAllocator`**; process cleanup uses a **Windows Job Object (KILL_ON_JOB_CLOSE)** so only this browser's process tree is killed, never the user's other browser windows.

### 3.3 Store

```go
// internal/store/interface.go

type Store interface {
    // --- results ---
    SaveResult(ctx context.Context, r *model.ScrapeResult) error
    GetResult(ctx context.Context, id int64) (*model.ScrapeResult, error)
    GetResultByURL(ctx context.Context, url string) (*model.ScrapeResult, error)
    ListResults(ctx context.Context, offset, limit int) ([]*model.ScrapeResult, error)
    DeleteResult(ctx context.Context, id int64) error

    // --- tasks ---
    EnqueueTask(ctx context.Context, t *model.Task) (int64, error)
    ListTasks(ctx context.Context, status model.TaskStatus, limit int) ([]*model.Task, error)
    GetTask(ctx context.Context, id int64) (*model.Task, error)
    UpdateTaskStatus(ctx context.Context, id int64, status model.TaskStatus, resultID int64, errMsg string) error
    GetResultIDByURL(ctx context.Context, url string) (int64, error)

    // --- dedup ---
    IsDuplicate(ctx context.Context, url string, ttl time.Duration) (bool, error)
}
```

### 3.4 executor (minimal execution interface the Scheduler depends on)

```go
// internal/service/scheduler.go

// The Scheduler depends on this minimal interface rather than the concrete Orchestrator,
// decoupling "scheduling" from "scraping execution" and allowing tests to inject a fake.
type executor interface {
    Execute(ctx context.Context, url string, fields []string) (*model.ScrapeResult, error)
}
```

### 3.5 Config

```go
// config/config.go

type Config struct {
    Server    ServerConfig    `yaml:"server"`
    Scheduler SchedulerConfig `yaml:"scheduler"`
    Store     StoreConfig     `yaml:"store"`
    Browser   BrowserConfig   `yaml:"browser"`
}

type ServerConfig struct { Port int }
type SchedulerConfig struct {
    PollInterval   time.Duration // interval between polls for pending tasks
    MaxConcurrency int           // max concurrent executions
    ResultTTL      time.Duration // URL dedup TTL
    SiteInterval   time.Duration // min interval between two requests to the same site
}
type StoreConfig struct { Path string }
type BrowserConfig struct {
    Headless     bool          // headless mode
    ExecPath     string        // browser path; empty = auto-detect Edge/Chrome
    WaitSelector string        // render-completion condition: wait for this selector
    Timeout      time.Duration // per-fetch timeout
}
```

`Default()` provides sensible defaults; `Load(path)` loads YAML (starting from defaults, overridden by the file — supports duration strings like `5s`/`24h`); command-line flags override after loading (see `applyFlagOverrides` in `cmd/fetcherd`).

## 4. Data Models

```go
// internal/model/task.go

type TaskStatus string
const (
    TaskPending   TaskStatus = "pending"
    TaskRunning   TaskStatus = "running"
    TaskDone      TaskStatus = "done"
    TaskFailed    TaskStatus = "failed"
    TaskCancelled TaskStatus = "cancelled"
)

type Task struct {
    ID        int64
    URL       string
    Fields    []string
    Status    TaskStatus
    Priority  int
    ResultID  int64      // links to scrape_results.id on success
    ErrorMsg  string
    CreatedAt time.Time
    UpdatedAt time.Time
}

// CrawlRequest is the semantic scrape request submitted via the HTTP API; it expands into multiple Tasks
type CrawlRequest struct {
    Site     string   `json:"site"`
    Province string   `json:"province"`
    AllProv  bool     `json:"all_provinces"`
    Category string   `json:"category"`
    Fields   []string `json:"fields"`
}
```

```go
// internal/model/result.go

type ScrapeResult struct {
    URL       string
    Fields    map[string]FieldResult
    Metadata  ResultMeta
    Errors    []FieldError
    Timestamp time.Time
}

type FieldResult struct { Name string; Value any; Type string; Raw string }
type FieldError  struct { Field string; Code string; Message string }
type ResultMeta   struct {
    FetcherType     string        // "http" | "browser"
    FetchDuration   time.Duration
    ExtractDuration time.Duration
    RetryCount      int
    Cached          bool
}
```

```go
// internal/model/page.go

type Page struct {
    URL         string
    StatusCode  int
    RawHTML     string        // raw HTML from HTTP fetch, or rendered HTML from the browser
    Headers     http.Header
    Cookies     []*http.Cookie
    ContentType string
}
```

## 5. Key Flows

### 5.1 Orchestrator.Execute (single scrape)

```
validateURL → Match Extractor → per-site rate limit (jitter) → auth (if needed)
→ select Fetcher → fetch → Extract → Pipeline cleaning → assemble ScrapeResult
```

Key points:
- `Execute` always returns a non-nil `ScrapeResult`; even a total failure carries `Errors`, so callers handle uniformly
- `ErrNoExtractor` sentinel error, detectable via `errors.Is`
- Rate-limit jitter `[-21%, +100%)` produces human-like timing
- `selectFetcher` routes by `FetcherType`; `FetcherBrowser` with a nil `browserFetcher` returns an explicit error

### 5.2 Scheduler.Run (resident scheduling)

```
recoverStaleRunning (reset leftover running → pending)
  → poll once immediately, then every PollInterval
  → poll: list pending tasks → claim a concurrency slot first → mark running → goroutine executes
  → execute: IsDuplicate dedup → limiter.Wait per-site stagger → executor.Execute
            → SaveResult + GetResultIDByURL → UpdateTaskStatus(done/failed)
```

Key points:
- The `tasks` table is the single source of truth; pending tasks survive restarts
- worker pool + semaphore; claim the slot before marking running, avoiding "marked running but not running"
- Extraction failures (`result.Errors` non-empty) are not stored and the task is marked `failed`; a single task failure does not stop the scheduler

### 5.3 HTTP API

| Method | Path | Description |
|--------|------|-------------|
| POST | `/api/crawl` | semantic scrape request, expands into N tasks |
| POST | `/api/tasks` | submit a single URL task |
| GET  | `/api/tasks` | list tasks (`?status=&limit=`, default pending) |
| GET  | `/api/tasks/{id}` | query a single task's status |
| GET  | `/api/results` | query results (`?url=` single / paginated) |
| GET  | `/api/sites` | sites + all products + provinces (for the dashboard pickers) |
| GET  | `/api/status` | service status (active tasks, last poll) |
| GET  | `/` | data dashboard page (embedded dashboard.html) |

## 6. Persistence (SQLite)

### 6.1 Schema

```sql
CREATE TABLE IF NOT EXISTS scrape_results (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    url         TEXT NOT NULL UNIQUE,
    domain      TEXT NOT NULL,
    fields_json TEXT NOT NULL,
    meta_json   TEXT,
    errors_json TEXT,
    is_deleted  INTEGER NOT NULL DEFAULT 0,
    created_at  DATETIME NOT NULL,
    updated_at  DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS tasks (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    url         TEXT NOT NULL,
    fields_json TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'pending',
    priority    INTEGER NOT NULL DEFAULT 0,
    result_id   INTEGER,
    error_msg   TEXT,
    created_at  DATETIME NOT NULL,
    updated_at  DATETIME NOT NULL
);
```

Key points:
- Fields stored as JSON columns (field names differ per site); the redundant `domain` column enables per-site queries
- Soft delete via `is_deleted` instead of real deletion
- Connection params `_journal_mode=WAL` (reads don't block writes) + `_busy_timeout=5000` (wait on write lock)
- Driver: `modernc.org/sqlite` (pure Go, no CGO)

### 6.2 Why SQLite

Single developer, no DBA, tens of thousands of rows per day — SQLite is zero-ops (one `.db` file), and the `database/sql` standard interface makes switching trivial.

## 7. Key Design Decisions

| Decision | Why |
|----------|-----|
| **API passes field names only, not selectors** | a page redesign only touches the Extractor |
| **Extractor interface + registry** | adding a site is zero-intrusion into core code; init() self-registers |
| **Optional interfaces (SiteNamer/ProvinceURLBuilder/CategoryURLBuilder)** | capabilities declared on demand; driver layer detects via type assertion; core interface stays lean |
| **Scheduler depends on the executor interface, not the concrete Orchestrator** | decouples scheduling from execution; tests inject a fake to bypass real rate limiting |
| **BrowserFetcher manual launch + Job Object** | works around Edge-on-Windows chromedp issues and kills the process tree precisely without touching the user's browser |
| **tasks table is the single source of truth** | pending tasks survive restarts; the state machine is replayable |
| **Content validation in the Pipeline, not upfront** | upfront checks URL format; the pipeline checks content quality — catches "request succeeded but content is junk" |

## 8. Adding a New Site

1. Create a new site subpackage under `internal/crawler/extractor/sites/` (e.g. `sites/your_site/`)
2. Implement the `Extractor` interface; implement `ProvinceURLBuilder` / `CategoryURLBuilder` if province/product traversal is needed
3. Call `extractor.Register(&YourExtractor{})` in `init()` to self-register
4. Add a blank import in both `cmd/fetcher` and `cmd/fetcherd` to trigger registration
5. Put real page fixtures under the subpackage's `testdata/` and write tests

## 9. Dependencies

```
github.com/PuerkitoBio/goquery   # HTML parsing (Roujiaosuo and other HTML sites)
github.com/chromedp/chromedp     # headless browser (SPA sites)
golang.org/x/sys                 # Windows Job Object (browser process-tree cleanup)
gopkg.in/yaml.v3                 # config file parsing
modernc.org/sqlite               # pure-Go SQLite driver
```

## 10. Planned (not yet implemented)

Reserved in the original design, not yet implemented; to be added when the corresponding scenario arises:

- **Two-level scraping (list page → detail page)**: designed to be handled by Orchestrator + ListExtractor; the current two sites emit data directly from list pages, so it is not yet implemented
- **CachedFetcher / proxy pool / retry policy / structured logging**: cross-cutting middleware reserved but not landed; only the per-site RateLimiter is implemented today
- **BrowserFetcher concurrency (tab pool)**: currently a single browser context + mutex (serialized); upgrade when scraping multiple SPA sites concurrently
- **Result Timestamp persistence**: `ScrapeResult.Timestamp` is not persisted yet and reads back as the zero value
- **A real SPA site**: the BrowserFetcher framework and Edge driver are ready, but a real SPA site end-to-end loop is still missing
