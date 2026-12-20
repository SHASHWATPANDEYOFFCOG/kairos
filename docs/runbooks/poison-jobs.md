# Poison jobs

A job fails every attempt for the same reason, burns its retries and lands in the DLQ. Or it crashes the worker process each time.

## Symptoms
- Jobs reach `dead` with `attempts = max_attempts` and an identical `last_error` on every attempt (`ListAttempts`).
- Worker processes restart repeatedly. Leases expire with outcome `lease_expired`, attempt after attempt, for the same job IDs.
- A sudden rise in dead jobs of one `kind` after a deploy.

## Diagnosis
1. Look at the attempts timeline:
   ```sql
   SELECT attempt, worker_id, outcome, left(error, 120) FROM job_attempts WHERE job_id = '...' ORDER BY attempt;
   ```
2. Identical errors on every attempt mean a deterministic bug: a bad payload, schema drift, or a missing downstream record.
3. `lease_expired` on every attempt with no error means the handler hangs or crashes the process (out of memory, panic in non-recovered code, infinite loop). The SDKs recover panics into failures. A process crash still shows up as an expired lease.
4. Check whether the payload changed shape. `GetJob` shows it unless the job is `payload_sensitive`.

## Mitigation
- Stop the bleeding: wrap known-unrecoverable errors with `Permanent(...)` (Go) or `PermanentError` (TS), so they go to `dead` on the first attempt instead of retrying.
- Fix the handler or the data, then replay: `ReplayDeadJobs(queue, kind, fingerprint, dry_run = true)` first, then for real. Replay gives each job a fresh retry budget.
- For a single job, `RetryJob`.
- `CancelJob` jobs that should never run.

## Prevention
- Validate payloads at enqueue time in the producer.
- Set `timeout_seconds` realistically, so hung handlers free their slot.
- Alert on dead jobs per kind, not just in total.
