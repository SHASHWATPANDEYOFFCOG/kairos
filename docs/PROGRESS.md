# Kairos — progress log

## Status
Current phase: **0 — Learn + Phase 0 (gate NOT passed).** Last gate passed: none.

Session 1 (2026-12-20): the developer asked for "all of it in one go", overriding the one-phase-per-review protocol for this session. This machine has **no Docker**, so nothing that needs Postgres could be built *and verified*. The session therefore delivered:

1. the Phase 0 scaffold, and
2. every **pure, database-free package** from Phases 3, 5, 6, 7, 8 and 9 (the parts PROMPT.md says to test first), each with property and table tests that were run.

No database, RPC, SDK, scheduler loop, AI provider or UI feature exists yet. Those phases are untouched and their gates are open.

## Environment
Hardware: AMD Ryzen 5 5500U, 5.8 GB RAM, Windows 11 Home (10.0.26300).
Versions (verified this session): go 1.27.5 windows/amd64 · node 24.14.0 · pnpm 12.29.0 · git 2.50.1 · next 16.5.3 · react 19.3.1 · tailwindcss 4.3.3 · pgregory.net/rapid v1.3.0 · github.com/robfig/cron/v3 v3.0.1 (tests only) · Postgres image `pgvector/pgvector:1.0.0-pg18` (tag confirmed on Docker Hub, **not yet run**).
Toolchain added in session 2: WinLibs gcc 16.2.0 (64-bit, copied to `C:\kdev\mingw64` because gcc breaks on the space in the user folder name), buf 1.76.0, protoc-gen-go 1.36.12, protoc-gen-connect-go 2.2.0 (connect-go **v2**), golangci-lint 2.16.0, connectrpc.com/connect/v2 v2.2.0, golang-jwt/jwt/v5 v5.4.0, golang.org/x/crypto v0.62.0.
Still missing: Docker, GNU make, sqlc, goose, MSVC (so pgvector can't be built on Windows). PostgreSQL 18.7 Windows binaries are downloaded and checksum-verified in `%LOCALAPPDATA%\kairos-dev\dl`, but extracting and running them was blocked in session 2.
Models: `claude-sonnet-5-5`, `claude-haiku-5-5` (default IDs; not yet called). Voyage model and its dimension: **not yet verified** (Phase 8, rule 13).

## Plan (from SPEC §15)
| Wk | Phase | Status | Gate date |
|---|---|---|---|
| 0 | Learn + Phase 0 | scaffold done; gate blocked on Docker + first CI run | |
| 1 | 1 Foundations | started: Auth + Queue protos (`buf lint` clean, codegen committed), `internal/auth` (argon2id, API keys, JWT, roles; 93.3% coverage). Migrations, RLS and handlers blocked on Postgres | |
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
- `-race` has never run on this code (toolchain). It must pass in CI before Gate 0 closes.
- `chunk` counts words, not model tokens (documented in the package; the cap is chosen with a ~1.3 tokens/word ratio in mind).
- The per-node token bucket's global error bound is described in a comment, not measured (Phase 3 benchmark).
- `dag.Run` is a model of the SQL advancer. The real transactional SQL must be property-tested against it in Phase 7.
- The Next.js app is the unmodified scaffold. Its generated `AGENTS.md` says Next 16 differs from older docs, so read `node_modules/next/dist/docs/` before Phase 1 UI work.

## Decisions log
- Postgres image pinned to `pgvector/pgvector:1.0.0-pg18`.
- Go module path `kairos` (placeholder: see open question 1).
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
