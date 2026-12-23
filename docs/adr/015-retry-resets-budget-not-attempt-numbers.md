# ADR-015: Retry and replay reset the retry budget, not the attempt number

Status: Accepted

## Context
A dead job can be retried (RetryJob) or replayed with its failure group (ReplayDeadJobs). Setting `attempts` back to 0 looks natural, but:

- `job_attempts` has `PRIMARY KEY (job_id, attempt)`. After a reset the next lease would insert attempt 1 again, collide with the history row and leave the job impossible to lease.
- The lease token is the attempt number. Reusing token 1 would let a stale worker from the original attempt 1 heartbeat, or in a narrow window complete, the new attempt.

## Decision
Retry and replay set `max_attempts = attempts + max_attempts` and leave `attempts` increasing. The job gets a full new budget, every attempt keeps its own history row, and every lease token stays unique for the job's lifetime.

## Alternatives considered
- **A generation column**, with attempts keyed by `(job_id, generation, attempt)`. Closer to "start again from 1", but it needs a migration and a two-part lease token.

## Consequences
- After a replay, the first new task has `attempt = previous + 1`.
- `max_attempts` grows with each manual retry, and GetJob shows the effective ceiling.
