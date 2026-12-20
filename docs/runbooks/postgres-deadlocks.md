# Postgres deadlocks and serialization failures

Jobs fail with `deadlock detected` or `could not serialize access due to concurrent update`.

## Symptoms
- `last_error` contains `pq: deadlock detected`, `ERROR: deadlock detected (SQLSTATE 40P01)` or `could not serialize access (SQLSTATE 40001)`.
- Failures cluster in time and across many jobs of the same kind, often a batch or reconcile job.
- The Postgres log shows `Process 4242 waits for ShareLock on transaction ...; blocked by process 4343.`

## Diagnosis
1. Group the failures. Triage fingerprints normalise PIDs and numbers away, so all deadlocks of one kind share a fingerprint on `/failures`.
2. Find the competing statements in the Postgres log (`log_lock_waits = on` helps). Deadlocks come from two transactions locking the same rows **in different orders**.
3. Check whether a handler updates rows in an order that depends on input (for example iterating a map or a hash set).

## Mitigation
- These errors are transient. Fail the job as **retryable** so Kairos retries with exponential backoff and full jitter; most retries succeed.
- If a job was marked dead because the handler wrapped it as permanent, replay it after the fix: `ReplayDeadJobs` with a fingerprint filter, starting with a dry run.
- Use a `concurrency_key` (for example the account ID) to serialise jobs that touch the same rows.

## Prevention
- Lock rows in a deterministic order (`ORDER BY id ... FOR UPDATE`).
- Keep transactions short, and never call external services inside them.
- Treat SQLSTATE 40P01 and 40001 as retryable in every handler.
