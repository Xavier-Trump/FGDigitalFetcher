# FGDigitalFetcher Development Plan

> [简体中文](dev-plan.md) | English
>
> Tracks stage completion, acceptance gates, and follow-up items. See [architecture](architecture.en.md) for contracts and storage design, and [README](../README.en.md) for CLI commands and dashboard usage.
> Stage status reflects implementation and acceptance progress in this repository.

## Stage Status

| Stage | Scope | Status |
|-------|-------|--------|
| Stage 1 · Fetcher | HTTP retrieval, body cap, timeouts, and request options | Complete |
| Stage 2 · Extractor | Huinong and Roujiaosuo extraction, registry, and optional interfaces | Complete |
| Stage 3 · Orchestrator | URL validation, routing, rate limiting, fetching, extraction, and pipeline | Complete |
| Stage 4 · Pipeline | Cleaning, content checks, field validation, type conversion, and normalization | Complete |
| Stage 5 · Store | SQLite current-result and task storage, deduplication, soft delete, and paging | Complete |
| Stage 6 · Service & API | Request expansion, resident Scheduler, queries, HTTP API, and dashboard | Complete |
| Stage 7 · BrowserFetcher | Edge/Chrome launch and attach, DOM readiness waits, rendered HTML, timeouts, cancellation, and cleanup; Windows reclaims process trees through a Job Object | Framework complete; live SPA end-to-end acceptance pending |
| Stage 8 · Collection Operations | Recurring schedules, history snapshots, HTTP retries, same-ID failed-task requeue, multi-format export, and process-local status counters | Complete |

## BrowserFetcher Acceptance

`BrowserFetcher` waits for a configured selector to become visible, or `body` readiness when omitted. The [driver test](../internal/crawler/fetcher/browser_test.go) verifies delayed JavaScript output on a local test page, skipping when no browser is found and failing if launch errors occur.

End-to-end live SPA acceptance requires all of the following:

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

## Follow-up Work

Tracked architectural items outside current delivery acceptance:

- Multi-page scraping from list pages to detail pages.
- Live SPA site integration and end-to-end acceptance.
- Optional HTML retention and replay.
- HTTP response caching and proxy pools.
- Parallel browser sessions in `BrowserFetcher`.

See [Planned in the architecture doc](architecture.en.md#10-planned).
