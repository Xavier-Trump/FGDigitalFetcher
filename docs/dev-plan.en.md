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
- The local CLI ran `fetcher --url https://quotes.toscrape.com/scroll --save` successfully and persisted 10 quotes and 30 tags to the default SQLite database, `fetcher.db`. `fetcher export --db fetcher.db --history` then exported the matching successful history.
- Offline `fetcher replay` of the gzip JSON archive for the same dynamic page matched the same live history record.
- In a multi-process test on one host, the coordinator assigned the dynamic page to a browser worker. After that worker was terminated, another worker claimed the page when the lease expired. The coordinator extracted and stored 10 quotes and linked the task to its `result_id`. Edge displayed the results and worker status. A repeated request hit the cache without adding a history entry.
- The Tianjin listing returned 13 products and 1 detail. A separate nationwide run was stopped after the first checkpoint, then the same task resumed on restart and produced 40 products, 1 detail, 3 distinct page archives, and 1 history entry.
- The standalone service pruned expired archives while keeping unrelated files and reclaimed the browser process tree and temporary profile on normal shutdown. After restart, site-health counters reset while history remained readable.

## BrowserFetcher Acceptance

`BrowserFetcher` waits for a configured selector to become visible, or `body` readiness when omitted. The [driver test](../internal/crawler/fetcher/browser_test.go) verifies delayed JavaScript output on a local test page, skipping when no browser is found and failing on launch errors.

The browser regression checks cover the following behavior.

- A live SPA extractor declares `FetcherBrowser`.
- Jobs submitted via `fetcherd` render in local Edge or Chrome, store extracted results, link the actual `result_id`, and appear in both API and dashboard queries.
- On Windows, service shutdown reclaims the browser process tree it launched through a Job Object and cleans the temporary profile (no equivalent guarantee on other platforms).
- Records retain the target site, date, browser version, and reproducible evidence.

## Behavior and Test Gates

- **Config precedence** gives explicit CLI flags (including explicitly passed defaults) priority over YAML, followed by built-in defaults. `fetcherd` requires a positive polling interval and concurrency limit. The retry count, initial backoff, and archive retention period must be nonnegative.
- **Result lifecycle** starts TTL from the latest valid write. Fetching again after expiry restores deduplication, and re-saving a soft-deleted URL keeps its `id`. Lists order by `updated_at DESC, id DESC`.
- **Scheduling and reuse** allow the scheduler to reuse only unexpired, successful results that cover all requested fields and link a real `result_id`. Missing fields trigger a refetch, while failures, empty results, and write errors mark the task failed. Concurrent submissions for the same URL are covered.
- **Schedules and history** treat `every` and `daily_at` as mutually exclusive. Missed slots coalesce, overlapping runs are skipped while a task remains unfinished, and pause, resume, and delete work. A successful sample atomically updates the current result, appends history, and completes the task. An ad hoc TTL cache hit writes no history, while a periodic run bypasses URL TTL.
- **HTTP retries** apply to transient network errors and 408/429/500/502/503/504 up to `max_retries` (default 2), using the longer of exponential backoff and `Retry-After`. Retries beyond 30 seconds or past the context deadline are skipped, cancellation stops waiting immediately, and permanent errors are not retried.
- **Failed-task requeue** uses `POST /api/tasks/{id}/retry`. Retrying a `failed` task returns HTTP 202 with the original integer ID, e.g. `{"task_id":42}`. Invalid IDs return 400, missing tasks 404, and state conflicts 409.
- **Export** reads `fetcher.db` by default. Current results or successful `--history` snapshots support `json`, `jsonl`, and `csv`, with filters for site, exact URL, and `[from, until)`, while time bounds require `--history`. File output atomically replaces the target through a same-directory temporary file and rejects a missing database or an attempt to overwrite the input database.
- **Runtime status** is provided by `GET /api/status`, which returns the active task count, last poll time and error, and process-lifetime `fetched`, `cached`, and `failed` counters. These process-local counters reset on restart.
- **Rate limiting** uses the same per-site logic for CLI batches and the service. The CLI interval is two seconds, and the service interval is configurable. The first request to an idle site proceeds immediately. Later requests queue by site, different sites can run concurrently, and cancellation interrupts the wait.
- **Dashboard and queries** allow pagination to reach the last page even beyond the default page size and surface updated older records. Invalid inputs show clear feedback with in-place retry, and local Edge verifies load-more, retry, and post-completion refresh.
- **Parser fixtures** include the Huinong Guangxi sample, which ships in-repo with provenance and causes an explicit test failure if missing. Tests validate archived fields, while live reachability is tested separately.
- **Toolchain checks** run `go build ./...`, `go test -count=1 ./...`, and `go vet ./...`. Repeat critical regressions and run race detection where supported.
- **Multi-page lists and details** bound `max_pages` and `max_details` to `0`–`100` and enable traversal only for Roujiaosuo `/mall/search.php`. Lists and details obey the same URL, site, rate-limit, archive, extraction, and pipeline constraints. Product links are deduplicated, and traversal stops on no new entries, a repeated next page, or reaching the reported total page count.
- **Traversal checkpoints** are saved by a service task after each completed list page or detail page, and failed retries, interrupted recovery, and process restarts resume from the completed boundary. On success, the current result, history, task completion, and checkpoint clearing commit in one transaction. One-shot CLI runs provide no cross-process checkpoint.
- **Archive and replay** bound raw HTML, decoded records, and compressed files. Publication is atomic through a same-directory temporary file, and reads validate regular-file identity, integrity, version, and capture time. Cleanup handles only confirmed expired archives owned by the service. Offline replay preserves capture time, does not access the network or database, does not rerun multi-page traversal, and fails on missing requested fields.
- **Site health** counts only actual execution and ignores TTL cache hits. Missing fields, three consecutive failures, empty lists, and a count drop greater than half for the same URL, field, and page limit (`row_drop`) produce warnings, while success resets the consecutive failure count. Counters and baselines stay in process memory only, and no external notifications are sent.
- **Distributed scheduling** assigns exclusive ownership of SQLite, scheduling, extraction, archiving, and result writes to one coordinator. Internal routes require Bearer authentication. Workers claim by HTTP/browser capability, renew leases, and fetch serially. Expired leases can be reassigned, and stale or duplicate replies are rejected. Cross-host coordinator addresses use HTTPS, while the program does not terminate TLS itself.

## Follow-up Work

Tracked architectural items outside current delivery acceptance:

- Generic list-to-detail site contracts and offline replay that restores multi-page traversal from archive sequences.
- Broader SPA coverage and interactions such as clicks, scrolling, and forms.
- Parallel browser tabs or session pools, with per-site browser quotas.
- Persistent site-health time series, historical metric export, configurable alert delivery, and automatic degradation.
- Coordinator high availability, a shared persistence backend, or explicit single-active protection.
- Per-node credentials and certificates, token rotation, and in-process TLS.
- Pluggable archive storage, archive indexing, and more granular retention policies.
- A distributed-safe scope for authenticated worker fetches.
- HTTP response caching and proxy pools.

See [Planned in the architecture doc](architecture.en.md#10-planned).
