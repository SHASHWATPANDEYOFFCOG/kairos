# ADR-015: RetryJob / ReplayDeadJobs reset the retry budget, not the attempt number

Status: **Proposed** (awaiting approval; implemented provisionally so the DLQ flow works)

## Context

SPEC §state machine says `dead --> scheduled: RetryJob / DLQ replay (attempts reset)`.
Two other SPEC rules conflict with a literal `attempts = 0`:

- `job_attempts` has `PRIMARY KEY (job_id, attempt)`. Resetting to 0 makes the next
  lease insert attempt 1 again. That collides with the history row (23505), and the
  dispatcher could never lease the job again. The e2e test `TestFailDeadRetryAndReplay`
  showed this: zero tasks after replay.
- The lease token *is* `attempts`. Reusing token 1 would let a stale worker from the
  original attempt 1 heartbeat (or, in a narrow window, complete) the new attempt 1.

## Decision

Retry and replay set `max_attempts = attempts + max_attempts`, and leave `attempts`
monotonic. The job gets a full fresh budget of retries, every attempt keeps its own
`job_attempts` row, and every lease token stays unique for the job's lifetime.

## Consequences

- A replayed job's first new task has `attempt = previous + 1`, not 1.
- `max_attempts` grows on each manual retry, so GetJob shows the effective ceiling.
- No schema change was needed.

Alternative considered: add a `generation` column and key attempts by
`(job_id, generation, attempt)`. That is closer to the SPEC wording but needs a migration
and a two-part lease token. It can be revisited if approved.
