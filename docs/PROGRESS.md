# Kairos — progress log

## Status
Current phase: **1 — Foundations: request path working locally (gate evidence below, awaiting review).** Gate 0 is still formally open (CI has never run, because the push needs the `workflow` scope). Last gate passed: none.

Session 3 (2026-12-20): a local PostgreSQL 18.7 replaces Docker for everything except pgvector. Phase 1 now has migrations, RLS, sqlc queries, the Connect `AuthService` and `QueueService`, `kairos-server` and `kairos-migrate`, plus RLS and API integration tests that pass against a real Postgres.

Session 1 (2026-12-20): the developer asked for "all of it in one go", overriding the one-phase-per-review protocol for this session. This machine has **no Docker**, so nothing that needs Postgres could be built *and verified*. The session therefore delivered:

1. the Phase 0 scaffold, and
2. every **pure, database-free package** from Phases 3, 5, 6, 7, 8 and 9 (the parts PROMPT.md says to test first), each with property and table tests that were run.

No database, RPC, SDK, scheduler loop, AI provider or UI feature exists yet. Those phases are untouched and their gates are open.

## Environment
Hardware: AMD Ryzen 5 5500U, 5.8 GB RAM, Windows 11 Home (10.0.26300).
Versions (verified this session): go 1.27.5 windows/amd64 · node 24.14.0 · pnpm 12.29.0 · git 2.50.1 · next 16.5.3 · react 19.3.1 · tailwindcss 4.3.3 · pgregory.net/rapid v1.3.0 · github.com/robfig/cron/v3 v3.0.1 (tests only) · Postgres image `pgvector/pgvector:1.0.0-pg18` (tag confirmed on Docker Hub, **not yet run**).
Toolchain added in session 2: WinLibs gcc 16.2.0 (64-bit, copied to `C:\kdev\mingw64` because gcc breaks on the space in the user folder name), buf 1.76.0, protoc-gen-go 1.36.12, protoc-gen-connect-go 2.2.0 (connect-go **v2**), golangci-lint 2.16.0, connectrpc.com/connect/v2 v2.2.0, golang-jwt/jwt/v5 v5.4.0, golang.org/x/crypto v0.62.0.
Session 3 additions: sqlc 1.31.1, goose v3.30.2 (library, via `cmd/kairos-migrate`), pgx v5.13.0. **PostgreSQL 18.7** (EDB Windows binaries, checksum verified) runs from `%LOCALAPPDATA%\kairos-dev` on `localhost:5432` as superuser `kairos_migrator`, with `kairos_api` and `kairos_scheduler` given LOGIN and the dev password by hand (Compose does this via `db/init/002-dev-roles.sql`). It has **no pgvector** (that needs MSVC to build), so Phase 8 verification needs CI or Docker.
Still missing: Docker, GNU make, MSVC.
**OneDrive breaks the Go build.** OneDrive turns synced files into cloud reparse points (`Archive, ReparsePoint`). With those, `go build`/`go test` on a single package fails with a bare `cannot find package` for module imports, while freshly written files work until they sync. No `GODEBUG` setting fixes it. Workaround used for every gate this session: mirror the tree to `C:\kdev\kairos-mirror` (`robocopy . C:\kdev\kairos-mirror /MIR /XD node_modules .next bin .git`) and run the tools there. Real fix: move the repo out of OneDrive (open question 11).
Models: `claude-sonnet-5-5`, `claude-haiku-5-5` (default IDs; not yet called). Voyage model and its dimension: **not yet verified** (Phase 8, rule 13).

## Plan (from SPEC §15)
| Wk | Phase | Status | Gate date |
|---|---|---|---|
| 0 | Learn + Phase 0 | scaffold done; gate blocked on Docker + first CI run | |
| 1 | 1 Foundations | request path works locally: migration + RLS, sqlc, Connect Auth/Queue services, interceptors, server, migrate CLI; RLS + API integration tests green. Missing: refresh/logout, UI login + queue pages, testcontainers (see Gate 1) | |
| 2 | 2 Single-node jobs | `leases.Backoff`/`Decide` only (pure) | |
| 3 | 3 Fairness, limits, HTTP | pure parts done: `timingwheel`, `fairsched`, `httpexec` | |
| 4 | 4 MVP deploy | not started | |
| 5 | 5 Multi-node | pure parts done: `partition` (rendezvous, safety deadline) | |
| 6 | 6 Chaos | not started | |
| 7 | 7 Cron + DAGs | pure parts done: `cron`, `dag` (incl. branch-expr language, run model) | |
| 8 | 8 AI foundations | pure parts done: `ai/chunk`, `ai/redact` | |
| 9 | 9 AI features | pure parts done: `ai/fingerprint`, `ai/citations` | |
| 10 | 10 Proof | not started | |

## Gates

### Gate 0 — Learn + Phase 0 — 2026-12-20 (OPEN)
- [x] `make lint` (GNU make missing; ran the underlying commands): `go vet ./...` clean; `golangci-lint run ./...` (v2.16.0) → `0 issues.` after fixing 5 findings (an unchecked `resp.Body.Close`, 2× `Fprintf`, a De Morgan rewrite, and one false positive restructured).
- [x] `go test -race ./...`: **passes** (session 2, after installing a 64-bit gcc). Output below.
- [ ] `go test -tags=integration ./...`: no integration tests exist yet (no Docker).
- [ ] `make eval`: n/a before Phase 8.
- [x] `pnpm -C apps/web lint && pnpm -C apps/web build`: output below.
- [x] Coverage for core packages (real figures, below).
- [ ] Gate evidence from SPEC §15 ("CI green on an empty skeleton; `make up` starts Postgres with `vector` installed"): **not met.** No git remote, so CI has never run; Docker is missing, so `make up` has never run.
- [x] Invariants or security controls touched: SSRF guard (`internal/httpexec`, covered by `TestIsBlockedTable`, `TestValidateURLTable`, `TestDialTimeBlocksNameResolvingToLoopback`, `TestRedirectToPrivateBlocked`); citation validator (`TestExactlyValidSurvive`); redaction (`TestSeededSecretsRemoved`). No fencing or RLS code exists yet.
- [ ] SPEC deviations: none implemented, but the decisions in "Open questions" need your ruling, and several may become ADRs.
- [x] Draft ADRs: [007](adr/007-hand-written-cron-parser.draft.md), [013](adr/013-dag-join-semantics.draft.md), [014](adr/014-ssrf-strategy.draft.md).
- [x] Explain-it-back questions: below.
- [x] Known issues / debt: below.

#### `go test -race -count=1 ./...` (session 2; PATH=C:\kdev\mingw64\bin first, CC=gcc)
```
ok  internal/ai/chunk        7.724s
ok  internal/ai/citations    6.952s
ok  internal/ai/fingerprint  6.685s
ok  internal/ai/redact       6.168s
ok  internal/cron            8.680s
ok  internal/dag             5.771s
ok  internal/fairsched       4.715s
ok  internal/httpexec        6.520s
ok  internal/leases          3.634s
ok  internal/partition       5.158s
ok  internal/timingwheel     5.637s
```

#### `go vet ./...` and `go test -count=1 -cover ./internal/...` (no `-race`)
```
ok    kairos/internal/ai/chunk        coverage: 97.1% of statements
ok    kairos/internal/ai/citations    coverage: 100.0% of statements
ok    kairos/internal/ai/fingerprint  coverage: 100.0% of statements
ok    kairos/internal/ai/redact       coverage: 98.5% of statements
ok    kairos/internal/cron            coverage: 95.6% of statements
ok    kairos/internal/dag             coverage: 92.3% of statements
ok    kairos/internal/fairsched       coverage: 87.7% of statements
ok    kairos/internal/httpexec        coverage: 89.4% of statements
ok    kairos/internal/leases          coverage: 93.8% of statements
ok    kairos/internal/partition       coverage: 100.0% of statements
ok    kairos/internal/timingwheel     coverage: 97.6% of statements
```
Extra property runs: `go test ./internal/cron/ -rapid.checks=5000` → ok (8.2 s); `go test ./internal/dag/ -rapid.checks=2000` → ok.

#### `golangci-lint run ./...` (v2.16.0)
```
0 issues.
```

#### `pnpm -C apps/web lint && pnpm -C apps/web build`
```
$ eslint            (no findings)
$ next build
▲ Next.js 16.5.3 (Turbopack)
✓ Compiled successfully in 9.9s
  Finished TypeScript in 9.8s ...
✓ Generating static pages using 5 workers (4/4) in 1317ms
Route (app)
┌ ○ /
└ ○ /_not-found
```

### Gate 1 — Foundations — 2026-12-20 (OPEN, evidence for review)
SPEC gate: "create a queue through curl and the UI". **curl: done (below). UI: not started.**
- [x] Migration `00001_foundations.sql`: tenants, users, memberships, api_keys, refresh_tokens, signing_secrets, audit_log, queues. RLS is on for every tenant table, with policies `TO kairos_api` through `app_tenant()`. API keys and refresh tokens are looked up by two `SECURITY DEFINER` functions, so authentication works before a tenant is known.
- [x] RLS isolation tests (`internal/store/rls_integration_test.go`): an unfiltered SELECT returns 0 foreign rows; no tenant set means 0 rows; a cross-tenant UPDATE touches 0 rows and an INSERT fails with 42501; settings don't leak between pooled transactions; the scheduler role bypasses RLS.
- [x] API tests (`internal/rpc/api_integration_test.go`, real handler over HTTP, pool connected as `kairos_api`): queue lifecycle, defaults and partial update; invalid updates roll back; tenant B gets `not_found` on A's queue and may reuse the name; 3 audit rows per lifecycle; signup, login and wrong-password paths; API keys (a full key works, a key can't mint keys, a worker key gets `permission_denied` on CreateQueue, a tampered secret and a revoked key get `unauthenticated`, hashes never returned); keyset pagination over 3 pages, and a garbage token returns `invalid_argument`.
- [x] Every procedure needs an explicit minimum role (an unknown procedure is denied); `Kairos-Request-Id` is on every response and in every error message.
- [ ] SPEC says testcontainers-go; I used an env-URL harness (`storetest`, a fresh `kairos_test_*` database per test) because this machine has no Docker. Needs an ADR or a switch back once Docker exists (open question 12).
- [ ] Not built: Refresh/Logout/RotateSigningSecret (return `unimplemented`), GetQueueStats (`unimplemented` until the jobs table exists), the UI.

#### `go vet ./... && golangci-lint run ./... && go test -race -count=1 ./...` (in `C:\kdev\kairos-mirror`)
```
VET-OK
0 issues.
ok  	internal/ai/chunk	11.700s
ok  	internal/ai/citations	6.944s
ok  	internal/ai/fingerprint	8.796s
ok  	internal/ai/redact	8.416s
ok  	internal/auth	5.549s
ok  	internal/cron	12.079s
ok  	internal/dag	6.669s
ok  	internal/fairsched	7.078s
ok  	internal/httpexec	7.593s
ok  	internal/leases	4.224s
ok  	internal/partition	4.957s
ok  	internal/timingwheel	5.135s
```

#### `go test -race -tags=integration -count=1 ./internal/rpc/ ./internal/store/` (local Postgres 18.7)
```
ok  	internal/rpc	27.557s
ok  	internal/store	25.204s
```
Verbose store run: `tenant A unfiltered SELECT: 3 rows, 0 foreign`; all 5 RLS tests PASS. Verbose rpc run: `TestAPIQueueLifecycleAndTenantIsolation`, `TestAPIAuthFailures`, `TestAPIKeys`, `TestAPIListQueuesPagination` PASS.

#### Gate demo: `kairos-migrate up`, `kairos-server`, then curl with Connect JSON (token elided)
```
goose: successfully migrated database to version: 1
$ curl -s localhost:8080/healthz      → ok
$ curl -s localhost:8080/readyz       → ready
$ curl -s -X POST localhost:8080/kairos.v1.AuthService/Signup -H 'Content-Type: application/json' \
    -d '{"email":"demo@example.com","password":"correct horse battery","tenantName":"Demo"}'
  → {tenantId: '01a29146-3dd7-7a90-85fc-3fc578372eef', userId: '01a29146-3de5-7a18-8edc-84c4df84027c', accessToken: 'eyJhbGciOiJIUzI1NiIsInR5…'}
$ curl -s -i -X POST localhost:8080/kairos.v1.QueueService/CreateQueue -H "Authorization: Bearer <token>" \
    -H 'Content-Type: application/json' -d '{"name":"emails","weight":3,"maxConcurrency":20}'
HTTP/1.1 200 OK
Content-Type: application/json
Kairos-Request-Id: f191413a80554504
{"queue":{"id":"01a29146-4023-78fa-bc6c-01024abed13f", "name":"emails", "weight":3, "maxConcurrency":20, "defaultMaxAttempts":5, "defaultTimeoutSeconds":300, "backoffBaseMs":1000, "backoffMaxMs":600000}}
$ curl ... ListQueues (with token)    → {"queues":[{"id":"01a29146-4023-78fa-bc6c-01024abed13f", "name":"emails", ...}]}
$ curl ... ListQueues (no token)      → {"code":"unauthenticated","message":"missing bearer credentials (request_id=e52e3faa4cbe151c)"}
$ curl ... CreateQueue emails again   → {"code":"already_exists","message":"queue emails already exists (request_id=9de69aa09b587c97)"}
```

#### Explain-it-back (Phase 1)
1. **Why does RLS still hold if a handler forgets `WHERE tenant_id = …`?** The policy `USING (tenant_id = app_tenant())` is added to every query `kairos_api` runs, and `app_tenant()` reads `app.tenant_id`, which `tenancy.Tx` sets per transaction from the credential, never from the request. `TestRLSUnfilteredQueryReturnsZeroForeignRows`.
2. **Why `set_config(..., true)` and not `SET app.tenant_id`?** `true` means transaction-local, so the value is discarded at COMMIT/ROLLBACK and a pooled connection can't carry tenant A into tenant B's request. It also takes a bind parameter, which `SET` can't. `TestRLSTenantDoesNotLeakAcrossTransactions`.
3. **How does API-key auth work before the tenant is known, if `api_keys` has RLS?** `auth_lookup_api_key(prefix)` is `SECURITY DEFINER` (it runs as the owner, bypassing RLS) and returns only the row for that prefix; `kairos_api` can execute it but can't read the table unscoped. The secret is then checked with argon2id; misses verify a dummy hash so timing doesn't reveal valid prefixes. `internal/rpc/interceptors.go` `authenticateAPIKey`.

### Bugs found by the tests this session (record for interviews)
1. **Cron day-of-week wrap.** The robfig differential test found `* 0 * * 1/1` firing on Sunday. I accept `7` as an alias for Sunday, and open-ended items (`*`, `N/step`) expanded up to 7, so `1/1` became 1–7, which wrapped onto Sunday. Fix: open-ended items stop at 6 (`fieldSpec.top`). Regression: `TestDowOpenRangeDoesNotWrap`.
2. **A vacuous SSRF test.** `TestRedirectToPrivateBlocked` passed, but for the wrong reason: `Do` rejected the literal `127.0.0.1` URL before any request was sent, so the redirect hop was never exercised. Fix: URL *shape* checks are now separate from the IP decision, which belongs only to the dialer policy, and the test asserts the block happened on the internal server's address after the public server was hit.
3. **Fingerprint instability.** A 7-digit number normalised to `<n>`, but an 8-digit one matched the hex rule (`<hex>`), so the same failure could split into two groups. Fix: run the number rule first, and widen the property test's range to 10¹².
4. **Redaction gap.** JSON-style `"api_key": "…"` escaped the key=value rule, because a closing quote sits between the key and the colon. Fixed and covered by `TestTextTable`.

## Explain-it-back (pure packages)
1. **Why must the SSRF check run in the dialer's `Control` hook rather than on the URL?** DNS can answer differently at check time and at connect time (rebinding), and redirects introduce new hosts. `Control` sees the literal IP:port immediately before `connect(2)`, for every hop and every Happy Eyeballs attempt. See `internal/httpexec/client.go` (NewClient) and `TestDialTimeBlocksNameResolvingToLoopback`.
2. **What does the cron parser do with 02:30 on a spring-forward day, and why can't several gap times double-fire?** `wallToInstant` finds no instant with that wall clock and returns `gapEnd`, the transition instant (03:00 EDT). `Next` requires the result to be strictly after `after`, so later gap times mapping to the same instant are skipped. See `internal/cron/schedule.go` and `TestDSTGapCollapses`.
3. **What is the DRR fairness bound you test, and where does it come from?** Each round, a backlogged flow earns `weight × quantum` credit, so after N picks its count is within one round of credit (Σweights × quantum) of N·w/W. `TestSharesConverge` asserts exactly that bound. See `internal/fairsched/drr.go`.
4. **How does the timing wheel guarantee "never early"?** Deadlines round *up* to a tick index (`ceil`), and `Advance` processes only ticks ≤ `floor(now)`, so a timer fires at the first processed tick at or after its deadline. Late by under one tick, never early. See `internal/timingwheel/wheel.go` (Add) and `TestFiresOnceNeverEarly`.
5. **What exactly does the citation validator check?** Every `[[type:id]]`-shaped marker (including unknown types and empty IDs) is kept only if `(type, id)` is in the set of objects tools returned during this answer. Everything else becomes a visible "[unverified reference removed]", and the removals are counted. See `internal/ai/citations/citations.go` and `TestExactlyValidSurvive`.

### Session 2 (2026-12-20)
- Commits rewritten to remove a co-author trailer (they were local only); author is Shashwat Kumar Pandey. Module path is now `github.com/shashwatpandeyoffcog/kairos`.
- GitHub repo created: https://github.com/SHASHWATPANDEYOFFCOG/kairos (private, still empty). The push was **rejected** because the gh token lacks the `workflow` scope that GitHub requires to push `.github/workflows/ci.yml`. Fix: run `gh auth refresh -h github.com -s workflow`, then `git push -u origin main`.
- Added the `proto` CI job: `buf lint`, plus a check that generated code is current.
- `internal/auth` tests: `TestTokenRejectsAlgNone`, wrong key, expiry, malformed argon2 strings, and API-key scope routing (worker keys reach only WorkerService).

## Known issues / debt
- `-race` passes locally (session 2 onwards) but has never run in CI.
- API-key auth runs argon2id (~19 MiB, t=2) on **every** request. It needs a short-TTL verified-key cache before Phase 2 throughput work. `api_keys.last_used_at` is never updated.
- Login picks the user's first membership; there is no tenant switcher yet.
- Refresh tokens, logout and signing-secret rotation return `unimplemented`; access tokens live 15 minutes.
- Graceful shutdown (drain on SIGTERM) is written but untested: on Windows the demo server was stopped with `taskkill /F`.
- CI's integration job relies on Compose's `db/init/002-dev-roles.sql` to create login roles; it has never run.
- `chunk` counts words, not model tokens (documented in the package; the cap is chosen with a ~1.3 tokens/word ratio in mind).
- The per-node token bucket's global error bound is described in a comment, not measured (Phase 3 benchmark).
- `dag.Run` is a model of the SQL advancer. The real transactional SQL must be property-tested against it in Phase 7.
- The Next.js app is the unmodified scaffold. Its generated `AGENTS.md` says Next 16 differs from older docs, so read `node_modules/next/dist/docs/` before Phase 1 UI work.

## Decisions log
- Postgres image pinned to `pgvector/pgvector:1.0.0-pg18`.
- Go module path `github.com/shashwatpandeyoffcog/kairos`.
- connect-go **v2** (`connectrpc.com/connect/v2`): handlers take and return plain messages; interceptors wrap `ServerFunc`.
- Migrations run through goose as a library (`cmd/kairos-migrate`, migrations embedded with `//go:embed`), so there's no extra CLI to install.
- API keys can never call AuthService (no minting or revoking keys with a key); a scope mismatch returns `permission_denied`, a bad secret `unauthenticated`.
- Users can't create queue names starting with `_` (reserved for `_ai.*` system queues).
- Errors: only `connect.NewError` messages reach clients, each suffixed with `request_id`; unexpected database errors are logged and returned as `internal`.
- Cron day-field semantics follow Vixie, not robfig: [ADR-007 draft](adr/007-hand-written-cron-parser.draft.md).
- DAG join "none failed, ≥1 succeeded with edge taken": [ADR-013 draft](adr/013-dag-join-semantics.draft.md).
- SSRF blocklist is a superset of SPEC §6.8: [ADR-014 draft](adr/014-ssrf-strategy.draft.md).

## Open questions for the developer
1. ~~Module path~~ Resolved: `github.com/shashwatpandeyoffcog/kairos`.
2. **Docker.** Install Docker Desktop (with WSL2) to unblock Phases 0–2. With 5.8 GB RAM, the full 3-replica + observability stack will be tight; plan to run observability only when needed.
3. **Race detector.** Install a 64-bit gcc (WinLibs or MSYS2 `mingw-w64-x86_64-gcc`) and put it before `C:\MinGW\bin` on PATH, or run tests in WSL.
4. **Misfire details (SPEC §6.6 is silent).** I key a `fire_once` catch-up by the *latest* due time, and `fire_all` keeps the *most recent* 100 due times. Agree?
5. **Backoff.** SPEC says "full jitter between backoff_base_ms and backoff_max_ms". I implemented AWS-style full jitter: uniform in `[0, min(max, base·2^(n-1))]`. Do you want a floor of `base` instead?
6. **Branch conditions are per child, not per edge.** SPEC §6.7 says "`when` on edges", but `jobs.branch_condition` holds one per child job. I modelled one `when` per child, applied to every edge from a branch-kind parent, and it may only read branch parents. OK?
7. **Sleep durations from workflow input.** SPEC says demo delays "come from workflow input" but defines no field. I added `sleep_from_input` (the name of an input key). OK?
8. **Timing wheel.** SPEC calls it "hierarchical", but 100 ms × 600 slots covering the whole 60 s horizon is a single level, and anything beyond the horizon stays in Postgres. I built a single-level wheel. OK, or do you want a second level?
9. **Schema gaps for Phase 1.** The `tenants`/`users`/`api_keys` DDL is only described ("shared auth pattern"), and `job_events`/`llm_usage` are range-partitioned with no stated plan for creating future partitions. I propose a Kairos cron workflow that creates partitions 7 days ahead (dogfooding). Agree?
10. **Process.** Do you want to return to one phase per review from Phase 1 on, as PROMPT.md prescribes? Each remaining phase needs Docker-backed verification, and you'll need to rewrite these ADR drafts in your own words.
11. **Move the repo out of OneDrive** (for example to `C:\kdev\kairos`). OneDrive's reparse points break single-package Go builds (see Environment). Git already holds everything, so moving means `git clone` or copying the folder, then reopening it in VS Code.
12. **testcontainers-go vs an env-URL harness.** SPEC §13 names testcontainers; without Docker I built `storetest` (fresh database per test on a Postgres you point it at). Keep both (testcontainers when Docker is present), or write an ADR for the harness?
13. **Push.** Run `gh auth refresh -h github.com -s workflow`, then `git push -u origin main`, so CI runs for the first time.
