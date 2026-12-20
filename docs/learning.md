# Learning glossary

Short explanations of concepts as they appear in the code. Each links to the file that uses it.

## Go
- **Modules and packages.** `go.mod` declares the module (`github.com/shashwatpandeyoffcog/kairos`); each directory is a package. Lower-case names are package-private. Docs: https://go.dev/doc/modules/layout
- **Generics.** `timingwheel.Wheel[K comparable]` works for any comparable key type (job UUIDs in production, ints in tests).
- **Table-driven tests.** A slice of `{input, want}` cases in one loop: `cron_test.go` `TestParseErrors`.
- **Property tests (`pgregory.net/rapid`).** Instead of hand-picked cases, rapid generates thousands of random inputs and *shrinks* a failure to the smallest one. That is how `* 0 * * 1/1` was found. Rerun a failure with `-rapid.seed=<n>`; widen the search with `-rapid.checks=5000`.
- **Monotonic clock.** `time.Now()` carries a monotonic reading, so `t2.Sub(t1)` is immune to wall-clock jumps. The partition safety deadline relies on this (`partition.SafetyDeadline`).
- **Error wrapping.** `fmt.Errorf("%w: ...", ErrBlocked)` lets callers test with `errors.Is(err, ErrBlocked)` while the message keeps detail (`httpexec`).
- **Race detector.** `go test -race` instruments memory accesses and needs cgo with a 64-bit C compiler (here: WinLibs gcc copied to `C:\kdev\mingw64`, because gcc breaks on spaces in paths).
- **Build tags.** `//go:build integration` at the top of a file excludes it unless you pass `-tags=integration`, which keeps database tests out of `go test ./...`. `internal/store/rls_integration_test.go`.
- **`//go:embed`.** Compiles files into the binary as an `embed.FS`, so `kairos-migrate` carries its own SQL. `db/embed.go`.
- **`context.Context`.** Carries cancellation, deadlines and request-scoped values (the authenticated `Principal`, the request id) down the call chain. Store values under an unexported key type so packages can't collide. `internal/tenancy`.

## Protobuf and Connect
- **Protobuf.** `.proto` files define messages and services; `buf generate` turns them into Go structs (`internal/gen/kairos/v1/*.pb.go`) and service interfaces. Fields are numbered and the numbers are the wire format, so never reuse one. `buf lint` enforces naming; `buf breaking` catches incompatible changes.
- **Connect.** One handler serves three protocols: Connect (plain HTTP POST with JSON or binary bodies, curl-friendly), gRPC and gRPC-Web. A call is `POST /<package>.<Service>/<Method>`. Errors are JSON `{"code":"not_found","message":…}` with a matching HTTP status. `internal/rpc/server.go`.
- **connect-go v2.** Handlers are plain `func(ctx, *Req) (*Resp, error)`. Headers come from `connect.CallInfoForServerContext(ctx)`. Interceptors wrap a `ServerFunc` and run for every call, which is where auth, request ids and panic recovery live. `internal/rpc/interceptors.go`.

## PostgreSQL
- **Row-level security (RLS).** `ALTER TABLE … ENABLE ROW LEVEL SECURITY` plus a `POLICY … USING (tenant_id = app_tenant())` makes Postgres add that predicate to every query the role runs, including ones that forget a `WHERE`. Superusers and `BYPASSRLS` roles (`kairos_scheduler`) skip it. `db/migrations/00001_foundations.sql`.
- **`set_config(name, value, true)`.** The function form of `SET LOCAL`: transaction-scoped and parameterisable. `tenancy.Tx` uses it to pin `app.tenant_id` for exactly one transaction on a pooled connection.
- **`SECURITY DEFINER` functions.** Run with the owner's privileges, not the caller's: a narrow, audited hole through RLS, here "fetch the API key with this prefix". Always pin `search_path` on them so a caller can't shadow tables.
- **Migrations (goose).** Numbered SQL files with `-- +goose Up` / `Down` sections, applied in order and recorded in `goose_db_version`. Never edit an applied migration; add a new one.
- **sqlc.** You write SQL in `db/queries/*.sql` with `-- name: X :one|:many|:exec|:execrows`; `sqlc generate` type-checks it against the migrations and generates Go methods (`internal/store/q`). No ORM, no string-built SQL. `sqlc.narg` makes a nullable parameter (used for optional update fields and the pagination cursor).
- **Keyset pagination.** `WHERE (created_at, id) > ($cursor) ORDER BY created_at, id LIMIT n+1`: stable under inserts and O(page) at any depth, unlike `OFFSET`. Fetching n+1 rows tells you whether there's a next page. `db/queries/queues.sql`, `internal/rpc/queues.go`.
- **SQLSTATE codes.** `23505` unique violation → `already_exists`, `23514` check violation → `invalid_argument`, `42501` insufficient privilege (what an RLS `WITH CHECK` failure raises). `internal/rpc/errors.go`.

## Distributed systems
- **Rendezvous (highest-random-weight) hashing.** Every node scores `hash(node, partition)`, and the highest score owns the partition. Removing a node moves only that node's partitions; adding one moves partitions only to it, about 1/N of them. No ring or virtual nodes needed. `internal/partition`.
- **Lease vs fencing token.** A lease says "you own this until T", but a paused process can't tell that T has passed. A fencing token (the partition `epoch`) is checked by the *database* on every write, so a stale owner's writes touch zero rows. (SQL lands in Phase 5.)
- **Full-jitter backoff.** Retry after `uniform(0, min(cap, base·2ⁿ⁻¹))`, so simultaneous failures don't retry in lockstep. `internal/leases/backoff.go`.

## Scheduling algorithms
- **Timing wheel.** A circular array of time slots, each holding the timers due in that tick. Insert and cancel are O(1), versus O(log n) for a heap. `internal/timingwheel`.
- **Deficit round robin.** Each flow earns `weight × quantum` credit per round and spends one per dispatch, so shares converge to the weights within one round of credit. `internal/fairsched`.
- **Kahn's algorithm and three-colour DFS.** Kahn repeatedly removes nodes with in-degree 0 to produce a topological order. The DFS marks nodes grey while on the current path; reaching a grey node means a cycle, and the stack holds its path. `internal/dag/dag.go`.
- **Recursive-descent parsing.** One function per grammar rule, each consuming tokens from a lexer: `internal/cron/parser.go` and `internal/dag/expr.go`. Never `eval`.

## Security
- **SSRF and DNS rebinding.** See ADR-014 and `internal/httpexec/client.go`.
- **HMAC signatures.** A shared-secret MAC over `timestamp.body`, compared in constant time (`hmac.Equal`) so response timing doesn't leak how many bytes matched.
- **argon2id.** A memory-hard password hash (OWASP: 19 MiB, 2 passes). The parameters and salt are stored inside the hash string, so they can be raised later without breaking old hashes. `internal/auth/hash.go`.
- **JWT pinning.** Parse with `WithValidMethods([]string{"HS256"})` so a token claiming `alg: none` or RS256 is rejected (`TestTokenRejectsAlgNone`).
- **Timing equalisation.** On a lookup miss (unknown email or API-key prefix) still verify against a dummy hash, so response time doesn't reveal which accounts or keys exist.
- **Fail-closed authorisation.** Every procedure has an explicit minimum role in one map; a procedure missing from it is denied, so a new RPC can't ship unprotected by accident.

## LLM engineering (pure parts so far)
- **Citation grounding.** The model may cite only IDs that tools returned in this answer; everything else is stripped visibly. `internal/ai/citations`.
- **Failure fingerprints.** Normalise volatile values (UUIDs, numbers, IPs) out of error text, then hash it, so identical failures group without an LLM call. `internal/ai/fingerprint`.
- **Redaction.** Pattern-based removal of keys, tokens, emails and Luhn-valid card numbers, plus a payload field allow-list. `internal/ai/redact`.
