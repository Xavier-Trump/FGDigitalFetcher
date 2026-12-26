# FGDigitalFetcher Development Plan

> [简体中文](dev-plan.md) | English
>
> Tracks stage completion, acceptance gates, and follow-up items. See [architecture](architecture.en.md) for contracts and storage design, and [README](../README.en.md) for CLI commands and dashboard usage.

## Stage Status

| Stage | Scope | Status |
|-------|-------|--------|
| Stage 1 · Fetcher | HTTP retrieval, body cap, timeouts, and request options | Complete |
| Stage 2 · Extractor | Huinong and Roujiaosuo extraction, registry, and optional interfaces | Complete |
| Stage 3 · Orchestrator | URL validation, routing, rate limiting, fetching, extraction, and pipeline | Complete |
| Stage 4 · Pipeline | Cleaning, content checks, field validation, type conversion, and normalization | Complete |
| Stage 5 · Store | SQLite current-result and task storage, deduplication, soft delete, and paging | Complete |
| Stage 6 · Service & API | Request expansion, resident Scheduler, queries, HTTP API, and dashboard | Complete |
| Stage 7 · BrowserFetcher | Edge/Chrome launch and attach, DOM readiness waits, rendered HTML, timeouts, cancellation, and process cleanup (including process trees on Windows) | Framework complete; live SPA end-to-end acceptance pending |

## BrowserFetcher Acceptance

`BrowserFetcher` waits for a configured selector to become visible, or `body` readiness when omitted. The [driver test](../internal/crawler/fetcher/browser_test.go) verifies delayed JavaScript output on a local test page, skipping when no browser is found and failing if launch errors occur.

End-to-end live SPA acceptance requires all of the following:

- A live SPA extractor declares `FetcherBrowser`.
- A job submitted through `fetcherd` renders in local Edge or Chrome, extracts and stores the result, links the actual `result_id`, and surfaces in both API and dashboard queries.
- After shutdown, the browser process tree and temporary profile launched by the service are cleaned up.
- Records include target site, date, browser version, and reproducible evidence.

## Behavior and Test Gates

- **Config precedence**: explicit CLI flags (including explicitly passed defaults) override YAML; remaining keys fall back to YAML then built-in defaults; `fetcherd` verifies port and database path.
- **Result lifecycle**: TTL runs from the latest valid write; re-fetching after expiry restores deduplication; re-saving a soft-deleted URL preserves its `id`; lists order by `updated_at DESC, id DESC`.
- **Scheduling and reuse**: reuse only non-expired, successful results covering all requested fields with a real `result_id`; re-run on missing fields; mark failures, empty results, and write errors as failed; cover concurrent submissions for the same URL.
- **Rate limiting**: CLI batch runs and the service share per-site limiters (fixed 2s for CLI, configurable for the service); first idle request proceeds immediately, later requests wait, different sites run concurrently, and cancellation exits promptly.
- **Dashboard and queries**: pagination reaches the last page beyond default limits and surfaces updated older entries; invalid inputs show clear feedback with in-place retry; verify load-more, retry, and post-completion refresh in local Edge.
- **Parser fixtures**: the Huinong Guangxi fixture ships in-repo with provenance and fails explicitly if missing; fixture tests check archived fields, while live reachability is tested separately.
- **Toolchain checks**: run `go build ./...`, `go test -count=1 ./...`, and `go vet ./...`; repeat critical regressions and run race tests where supported.

## Follow-up Work

Tracked architectural items outside current delivery acceptance:

- Two-level scraping from list pages to detail pages.
- Cached fetching, proxy pools, retry policies, and structured logging.
- Parallel browser sessions in `BrowserFetcher`.
- Persisting and restoring `ScrapeResult.Timestamp`.

See [Planned in the architecture doc](architecture.en.md#10-planned).
