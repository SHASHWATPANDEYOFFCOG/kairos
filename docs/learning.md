# Learning glossary

Short explanations of concepts as they appear in the code. Each links to the file that uses it.

## Go
- **Modules and packages.** `go.mod` declares the module (`kairos`); each directory is a package. Lower-case names are package-private. Docs: https://go.dev/doc/modules/layout
- **Generics.** `timingwheel.Wheel[K comparable]` works for any comparable key type (job UUIDs in production, ints in tests).
- **Table-driven tests.** A slice of `{input, want}` cases in one loop: `cron_test.go` `TestParseErrors`.
- **Property tests (`pgregory.net/rapid`).** Instead of hand-picked cases, rapid generates thousands of random inputs and *shrinks* a failure to the smallest one. That is how `* 0 * * 1/1` was found. Rerun a failure with `-rapid.seed=<n>`; widen the search with `-rapid.checks=5000`.
- **Monotonic clock.** `time.Now()` carries a monotonic reading, so `t2.Sub(t1)` is immune to wall-clock jumps. The partition safety deadline relies on this (`partition.SafetyDeadline`).
- **Error wrapping.** `fmt.Errorf("%w: ...", ErrBlocked)` lets callers test with `errors.Is(err, ErrBlocked)` while the message keeps detail (`httpexec`).
- **Race detector.** `go test -race` instruments memory accesses and needs cgo with a 64-bit C compiler. It cannot run on this machine yet (see PROGRESS open question 3).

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

## LLM engineering (pure parts so far)
- **Citation grounding.** The model may cite only IDs that tools returned in this answer; everything else is stripped visibly. `internal/ai/citations`.
- **Failure fingerprints.** Normalise volatile values (UUIDs, numbers, IPs) out of error text, then hash it, so identical failures group without an LLM call. `internal/ai/fingerprint`.
- **Redaction.** Pattern-based removal of keys, tokens, emails and Luhn-valid card numbers, plus a payload field allow-list. `internal/ai/redact`.
