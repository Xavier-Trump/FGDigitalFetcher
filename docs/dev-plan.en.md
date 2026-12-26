# FGDigitalFetcher Development Plan

> [简体中文](dev-plan.md) | English
>
> Tracks stage completion, recorded live evidence, acceptance gates, and follow-up items. See [architecture](architecture.en.md) for contracts and storage design, and [README](../README.en.md) for CLI commands and dashboard usage.
> The v2.0.0 acceptance results below were recorded on 2026-12-27.

## Stage Status

| Stage | Scope | Status |
|-------|-------|--------|
| Stage 1 · Fetcher | HTTP retrieval, body cap, timeouts, and request options | Complete |
| Stage 2 · Extractor | Huinong and Roujiaosuo extraction, registry, and optional interfaces | Complete |
| Stage 3 · Orchestrator | URL validation, routing, rate limiting, fetching, extraction, and pipeline | Complete |
| Stage 4 · Pipeline | Cleaning, content checks, field validation, type conversion, and normalization | Complete |
| Stage 5 · Store | SQLite current-result and task storage, deduplication, soft delete, and paging | Complete |
| Stage 6 · Service & API | Request expansion, resident Scheduler, queries, HTTP API, and dashboard | Complete |
| Stage 7 · BrowserFetcher | Edge/Chrome launch and attach, DOM readiness waits, rendered HTML, timeouts, cancellation, and cleanup; Windows reclaims process trees through a Job Object | Verified on Windows with Edge through the CLI, the service and a browser worker |
| Stage 8 · Collection Operations | Recurring schedules, history snapshots, HTTP retries, same-ID failed-task requeue, multi-format export, and process-local status counters | Complete |

## Version Delivery (v1.2–v2.0)

| Version | Delivered capability | Actual progress and boundary |
|---------|----------------------|------------------------------|
| v1.2 | Roujiaosuo `/mall/search.php` multi-page list traversal with merged details, plus `task_options.checkpoint` persistence for service-task cursors | Live two-page merge, detail enrichment and recovery after a coordinator crash verified |
| v1.3 | `https://quotes.toscrape.com/scroll` integration, per-request wait selector, one dedicated tab per fetch, and one serial slot per browser instance | Verified the first dynamic batch, service persistence, API reads and dashboard rendering |
| v1.4 | Optional gzip JSON page archives, safe cleanup, and offline single-page `fetcher replay` | Single-page replay, scheduled cleanup and retention of unrelated files verified |
| v1.5 | `GET /api/status` reports per-site collection quality, counters, and anomaly warnings, which the dashboard displays | Verified real site metrics and reset on restart. Automated tests cover anomaly warnings |
| v2.0 | One coordinator plus HTTP/browser workers, Bearer authentication, page leases, heartbeats, timeout reassignment, and stale-reply rejection | Verified scheduling, failover and checkpoint recovery across processes on one host. Cross-host deployment awaits validation |

### Recorded Live Evidence

- The environment was Windows on 2026-12-27 with Edge `159.0.4402.78`.
- The local CLI successfully ran `fetcher --url https://quotes.toscrape.com/scroll --save`. The first batch contained 10 quotes and 30 tags, and the result was stored in SQLite. `fetcher export --db fetcher.db --history` then exported the corresponding successful history.
- Offline `fetcher replay` of the gzip JSON archive for the same dynamic page matched the same live history record.
- On one host, the coordinator assigned the dynamic page to a browser worker. After that process was terminated, another browser worker took over the expired lease. The coordinator stored 10 quotes and linked the task to a result ID. Edge displayed the results and worker status. A repeated request hit the cache without appending history.
- The Tianjin listing returned 13 products with one detail. In a separate nationwide run, the coordinator was stopped after the first checkpoint. The same task resumed after restart and produced 40 products, one detail, three distinct page archives and one history entry.
- The standalone service removed expired archives and preserved an unrelated file. Graceful shutdown reclaimed the browser process tree and temporary profile. After restart, site health counters reset and history remained readable.

## BrowserFetcher Acceptance

`BrowserFetcher` waits for a configured selector to become visible, or `body` readiness when omitted. The [driver test](../internal/crawler/fetcher/browser_test.go) verifies delayed JavaScript output on a local test page, skipping when no browser is found and failing if launch errors occur.

The browser regression checks cover the following behavior.

- A live SPA extractor declares `FetcherBrowser`.
- A job submitted through `fetcherd` renders in local Edge or Chrome, extracts and stores the result, links the actual `result_id`, and surfaces in both API and dashboard queries.
- On Windows, shutdown reclaims the browser process tree launched by the service through a Job Object and cleans the temporary profile; other platforms have no equivalent process-tree cleanup guarantee.
- Records include target site, date, browser version, and reproducible evidence.

## Behavior and Test Gates

- **Config precedence**: explicit CLI flags (including explicitly passed defaults) override YAML; remaining keys fall back to YAML then built-in defaults; `fetcherd` verifies port and database path.
- **Result lifecycle**: TTL runs from the latest valid write; re-fetching after expiry restores deduplication; re-saving a soft-deleted URL preserves its `id`; lists order by `updated_at DESC, id DESC`.
- **Scheduling and reuse**: reuse only non-expired, successful results covering all requested fields with a real `result_id`; re-run on missing fields; mark failures, empty results, and write errors as failed; cover concurrent submissions for the same URL.
- **Schedules and history**: `every` and `daily_at` are mutually exclusive; missed slots coalesce and overlapping runs are skipped while a task remains unfinished; pause, resume, and delete work. A successful sample atomically updates the current result, appends history, and completes the task; an ad hoc TTL cache hit writes no history, while a periodic sample bypasses URL TTL for that run.
- **HTTP retries**: transient network errors and 408/429/500/502/503/504 retry up to the configured limit (default 2) using the longer of exponential backoff and `Retry-After`; retries exceeding 30 seconds or the context deadline are skipped and cancellation stops waiting immediately; permanent errors are not retried.
- **Failed-task requeue**: `POST /api/tasks/{id}/retry` accepts only `failed` tasks and requeues the original task `id`; missing tasks return 404, other statuses return 409, and success returns 202.
- **Export**: current results or successful `--history` snapshots support `json`, `jsonl`, and `csv`, filter by site, exact URL, and `[from, until)`, require `--history` with time bounds, replace output files atomically through a temporary file, and reject a missing database or input-database overwrite.
- **Runtime status**: `GET /api/status` returns active tasks, last poll time and error, and process-lifetime `fetched`, `cached`, and `failed` counters; these process-local counters reset on restart.
- **Rate limiting**: CLI batch runs and the service share per-site limiters (fixed 2s for CLI, configurable for the service); first idle request proceeds immediately, later requests wait, different sites run concurrently, and cancellation exits promptly.
- **Dashboard and queries**: pagination reaches the last page beyond default limits and surfaces updated older entries; invalid inputs show clear feedback with in-place retry; verify load-more, retry, and post-completion refresh in local Edge.
- **Parser fixtures**: the Huinong Guangxi fixture ships in-repo with provenance and fails explicitly if missing; fixture tests check archived fields, while live reachability is tested separately.
- **Toolchain checks**: run `go build ./...`, `go test -count=1 ./...`, and `go vet ./...`; repeat critical regressions and run race tests where supported.
- **Multi-page lists and details**: `max_pages` and `max_details` are bounded to `0`–`100`, and only Roujiaosuo `/mall/search.php` enables traversal. Lists and details pass through the same URL, site, rate-limit, archive, extraction, and pipeline constraints. Product links are deduplicated, and traversal stops on no new entries, a repeated next page, or the reported total page count.
- **Traversal checkpoints**: a service task saves its cursor after each completed list page or detail page. Failed retries, interrupted recovery, and process restarts continue from the completed boundary. Success commits the current result, history, task completion, and checkpoint clearing in one transaction. One-shot CLI runs provide no cross-process checkpoint.
- **Archive and replay**: limits bound raw HTML, decoded records, and compressed files. Publication is atomic through a same-directory temporary file, and reads validate regular-file identity, integrity, version, and capture time. Cleanup handles only confirmed expired archives owned by the service. Offline replay preserves capture time, neither accesses the network nor a database, does not rerun multi-page traversal, and fails on missing requested fields.
- **Site health**: only actual execution updates success and failure counts, while TTL cache hits add no count. Missing fields, three consecutive failures, empty lists, and a count drop greater than half for the same URL, field, and page limit produce warnings. A success resets consecutive failures. Counters and baselines remain process-local, and no external notification is sent.
- **Distributed scheduling**: one coordinator exclusively owns SQLite, scheduling, extraction, archiving, and result writes. Internal routes require Bearer authentication. Workers claim according to HTTP/browser capability, renew leases, and fetch serially. Expired leases can be reassigned, and stale or duplicate replies are rejected. Cross-host coordinator URLs use HTTPS, while the program does not terminate TLS itself.

## Follow-up Work

Tracked architectural items outside current delivery acceptance:

- Generic list-to-detail site contracts and offline replay that restores multi-page traversal from a sequence of per-page archives.
- Broader SPA coverage and site actions such as clicks, scrolling and forms.
- Parallel browser tabs or session pools, with per-site browser quotas.
- Persistent site-health time series, historical metric export, configurable alert delivery, and automatic degradation.
- Coordinator high availability, a shared persistence backend, or explicit single-active protection.
- Per-node credentials and certificates, token rotation, and in-process TLS.
- Pluggable archive storage, archive indexing, and more granular retention policies.
- A distributed-safe scope for authenticated pages on workers.
- HTTP response caching and proxy pools.

See [Planned in the architecture doc](architecture.en.md#10-planned).
