# Crawler Core — Development Plan

> A step-by-step path focused on implementing the Crawler layer, based on `docs/architecture.md`.
> Current status: all stages (Fetcher / Extractor / Orchestrator / Pipeline / Store / Service / BrowserFetcher) complete ✅

---

## Overall Roadmap

```
Fetcher ✅ → Extractor ✅ → Orchestrator ✅ → Pipeline ✅ → Store ✅
                                                              │
                                          Service layer (HTTP API + Scheduler, self-hosted) ✅
```

| Stage | Name | Goal | Status |
|-------|------|------|--------|
| ✅ 1 | Fetcher layer | HTTP GET → Page | done |
| ✅ 2 | Extractor layer | extract structured data by field name | done |
| ✅ 3 | Orchestrator | wire Fetcher + Extractor into a full pipeline | done |
| ✅ 4 | Pipeline layer | clean → validate → transform → normalize | done |
| ✅ 5 | Store layer | SQLite storage + dedup + query | done |
| ✅ 6 | Service + self-hosted API | HTTP service + resident scheduling → a complete deployable system | done |
| ✅ 7 | BrowserFetcher | chromedp for SPA pages (Edge/Chrome) | done |

---

## Completed Implementation

### Stage 1: Fetcher layer

**Files**: `internal/crawler/fetcher/`

| File | Content |
|------|---------|
| `interface.go` | `Fetcher` interface + `FetchOptions` |
| `http.go` | `HTTPFetcher`: GET fetch, 10MB cap, timeout control, UA |

**Key design**:
- 10MB response cap (`io.LimitReader` + double-check, avoiding OOM)
- 30s default timeout fallback, overridable per request
- `FetchOptions` value type; zero value = default behavior

### Stage 2: Extractor layer ★core

**Files**: `internal/crawler/extractor/`

| File | Content |
|------|---------|
| `interface.go` | `Extractor` interface + `FetcherType` + `AuthProvider` |
| `registry.go` | global registry: `Register` / `Match` (RWMutex-protected) |
| `base.go` | shared helpers: `ParseNumber` / `ParseDate` / `StripTags` / `TrimSpace` |
| `sites/` | site implementations (Huimin Net, Roujiaosuo) |

**Integrated sites**:

| Site | Files | Data | Price unit |
|------|-------|------|-----------|
| Huimin Net `cnhnb.com` | `sites/cnhnb/` | daily per-origin prices | CNY/jin |
| Roujiaosuo `roujiaosuo.com` | `sites/roujiaosuo/` | meat product listings | CNY/ton |

**Key win**: Huimin Net's market data lives in a minified IIFE under `window.__NUXT__` (not plain JSON); a pure-Go unpacker restores it to JSON (parameter-name extraction → call-argument extraction → identifier substitution → number normalization → key quoting).

### Stage 3: Orchestrator

**Files**: `internal/crawler/orchestrator/`

| File | Content |
|------|---------|
| `orchestrator.go` | `Execute` full pipeline + `waitRateLimit` jitter |
| `validate.go` | `validateURL` basic validation |

**Core flow**:

```
validateURL → Match Extractor → rate limit (jitter) → auth → fetch → extract → Pipeline → ScrapeResult
```

**Key design**:
- `Execute` always returns a non-nil `ScrapeResult`; even total failures carry `Errors`
- `ErrNoExtractor` sentinel error, detectable via `errors.Is`
- Rate-limit jitter `[-21%, +100%)` — human-like timing to evade anti-crawler
- Durations split into `FetchDuration` / `ExtractDuration`

### Stage 4: Pipeline layer

**Files**: `internal/crawler/pipeline/`

| File | Step |
|------|------|
| `cleaner.go` | CleanerStep: trim & collapse whitespace |
| `content_validator.go` | ContentValidator: response size, blocked keywords |
| `field_validator.go` | FieldValidator: empty-value checks |
| `transformer.go` | TransformerStep: string numbers → float64 |
| `normalizer.go` | NormalizerStep: currency normalization |
| `pipeline.go` | Pipeline executor + Step interface + DefaultPipeline |

**Default pipeline**: `Cleaner → ContentValidator → FieldValidator → Transformer → Normalizer`

### Stage 5: Store layer

**Files**: `internal/store/`

| File | Content |
|------|---------|
| `interface.go` | `Store` interface (CRUD + dedup) |
| `migration.go` | schema SQL + indexes |
| `sqlite.go` | `SQLiteStore` (modernc pure-Go driver) |

**Key design**:
- WAL mode + busy_timeout (reads don't block writes)
- Fields stored as JSON columns (field names differ per site)
- Soft delete (`is_deleted`), recoverable
- URL dedup (skip duplicates within TTL)

---

## Stages 6 & 7

### Stage 6: Service layer + self-hosted API (HTTP service + resident scheduling)

**Background change**: the original design assumed an "API layer" provided by another team (dispatching tasks, receiving results). Now developed independently, the API layer is brought in-house: the service exposes HTTP endpoints, an internal Scheduler schedules continuously, and tasks & results all land in local SQLite — a complete, dependency-free scraping system.

**Architecture (self-hosted)**:

```mermaid
flowchart LR
    U["caller / curl / scripts"] -->|"POST /api/crawl"| API["HTTP API (self-hosted)"]
    API --> TASKS[("tasks table<br/>task queue")]
    SC["Scheduler (resident)"] -->|"poll pending tasks"| TASKS
    SC --> ORCH["Orchestrator"]
    ORCH --> RES[("scrape_results table<br/>results")]
    SC -->|"write back status"| TASKS
    API -->|"GET /api/results"| RES
```

**Sub-tasks (in implementation order)**:

| # | File | Content |
|---|------|---------|
| 6.1 | `internal/model/task.go` | `Task` model + status constants + `CrawlRequest` (semantic request) |
| 6.2 | `internal/store/task_store.go` | `tasks` table migration + task CRUD (enqueue / take pending / update status) |
| 6.3 | `internal/task/expand.go` | expand site/province/category into URL lists (extracted from `cmd/fetcher`'s `buildURLs`, shared by CLI & API) |
| 6.4 | `internal/crawler/middleware/ratelimit.go` | per-site rate limiter: stagger concurrent requests (generalizes `cmd/fetcher`'s `nextFetch`) |
| 6.5 | `internal/service/scheduler.go` | resident scheduler: take pending → worker pool → write back status |
| 6.6 | `internal/service/service.go` | Service entry: `Start` / `Stop` / `Status`, wires store+scheduler+orchestrator |
| 6.7 | `internal/service/httpapi.go` | HTTP routes: submit task / query task / query result / query status |
| 6.8 | `config/config.go` + `config.yaml` | config struct & loading (port, poll interval, concurrency, dedup TTL, etc.) |
| 6.9 | `cmd/fetcherd/main.go` | resident service entry (separate from the one-shot CLI `fetcher`) |

**Task model**:

```go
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
    URL       string    // target URL
    Fields    []string  // semantic field names
    Status    TaskStatus
    Priority  int       // higher first
    ResultID  int64     // links to scrape_results.id on success
    ErrorMsg  string    // failure reason
    CreatedAt time.Time
    UpdatedAt time.Time
}

type CrawlRequest struct {
    Site     string   `json:"site"`           // cnhnb | roujiaosuo | all
    Province string   `json:"province"`       // province short name, empty = any
    AllProv  bool     `json:"all_provinces"`  // crawl all provinces
    Category string   `json:"category"`       // Chinese product name (Huimin Net only)
    Fields   []string `json:"fields"`         // empty = site default fields
}
```

**tasks table**:

```sql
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

**HTTP API** (`net/http` stdlib):

| Method | Path | Description |
|--------|------|-------------|
| POST | `/api/crawl` | semantic scrape request → N tasks |
| POST | `/api/tasks` | single URL task |
| GET  | `/api/tasks` | list tasks (`?status=&limit=`) |
| GET  | `/api/tasks/{id}` | single task status |
| GET  | `/api/results` | query results (`?url=` / paginated) |
| GET  | `/api/status` | service status |

**Scheduler key behaviors**:
- Persistent task queue: the `tasks` table is the single source of truth; pending tasks survive restarts
- worker pool + semaphore: at most `MaxConcurrency` concurrent executions
- Per-site rate limiting: stagger requests to the same site
- Dedup: `Store.IsDuplicate` before execution; skip if already scraped within `ResultTTL`
- Always writes back: success → `done` + `result_id`; failure → `failed` + `error_msg`; one task failing doesn't stop the scheduler

### Stage 7: BrowserFetcher (SPA pages)

**Goal**: headless-browser scraping via chromedp, for JS-rendered SPA pages.

**Background**: the two current sites are server-rendered, so direct HTTP fetch suffices. For a SPA site, its Extractor declares `FetcherBrowser`, and Orchestrator's `selectFetcher` routes to BrowserFetcher.

**Key design**:
- **Reuse the browser process**: avoid the per-fetch cold start
- **Render-completion options**: wait for a target selector (most precise) → network idle → fixed timeout (fallback)
- **Same interface as HTTPFetcher**: just implement `Fetcher`; Orchestrator/Extractor don't care

**Implementation note**: chromedp's built-in ExecAllocator relies on the browser printing its DevTools address to stdout, but Edge on Windows does not (parent process exits instantly, prints nothing, writes no DevToolsActivePort file), causing `chrome failed to start`. So BrowserFetcher instead launches the browser manually + polls `/json/version` for the WebSocket URL + connects via `chromedp.NewRemoteAllocator` — works for both Edge and Chrome (verified on Edge 152). Process cleanup uses a Windows Job Object.

---

## Test Coverage

| Package | Tests | Notes |
|---------|-------|-------|
| `extractor/sites` | Huimin Net, Roujiaosuo | real page fixtures |
| `orchestrator` | 4 cases | success / no match / invalid URL / extract failure |
| `store` | result CRUD + task CRUD | save/dedup/update/soft-delete/pagination + task lifecycle/result-id lookup |
| `service` | 18 cases | full Scheduler lifecycle + HTTP API endpoints |
| `middleware` | 7 cases | per-site limiting / concurrent stagger / reservation accumulation / ctx cancel |
| `config` | 3 cases | defaults / YAML load / partial override |
| `task` | 2 cases | semantic request expansion (province / nationwide) |
| `fetcher` | 1 case | BrowserFetcher rendered-HTML extraction (skips without a browser) |

---

## Completion Criteria

✅ Met: with the self-hosted Service layer + HTTP API + BrowserFetcher, this is now a complete, deployable, dependency-free scraping system.
