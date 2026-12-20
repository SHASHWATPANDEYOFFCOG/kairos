-- Worker-side half of fencing: Complete, Fail and Heartbeat match the lease
-- token (attempts) and state, so a worker whose lease moved on writes nothing.

-- name: CompleteJob :one
UPDATE jobs SET state = 'succeeded', result = @result, finished_at = now(), updated_at = now(),
  lease_worker_id = NULL, lease_expires_at = NULL
WHERE tenant_id = @tenant_id AND id = @id AND state = 'leased' AND attempts = @lease_token
RETURNING *;

-- name: LockLeasedJob :one
SELECT j.*, q.backoff_base_ms, q.backoff_max_ms FROM jobs j JOIN queues q ON q.id = j.queue_id
WHERE j.tenant_id = @tenant_id AND j.id = @id AND j.state = 'leased' AND j.attempts = @lease_token
FOR UPDATE OF j;

-- name: SetJobAfterFailure :one
UPDATE jobs SET state = @state, run_at = @run_at, last_error = @last_error,
  finished_at = CASE WHEN @state::job_state IN ('dead','cancelled') THEN now() ELSE NULL END,
  lease_worker_id = NULL, lease_expires_at = NULL, updated_at = now()
WHERE id = @id
RETURNING *;

-- name: ExtendLease :one
UPDATE jobs SET lease_expires_at = now() + make_interval(secs => timeout_s), updated_at = now()
WHERE tenant_id = @tenant_id AND id = @id AND state = 'leased' AND attempts = @lease_token
RETURNING id;

-- name: DecrementInflight :exec
UPDATE queues SET inflight = greatest(inflight - 1, 0) WHERE id = @id;

-- name: FinishAttempt :exec
UPDATE job_attempts SET finished_at = now(), outcome = @outcome, error = sqlc.narg(error)
WHERE job_id = @job_id AND attempt = @attempt;

-- name: UpsertWorker :exec
INSERT INTO workers (id, tenant_id, queues, sdk, sdk_version, last_seen_at)
VALUES (@id, @tenant_id, @queues, @sdk, @sdk_version, now())
ON CONFLICT (tenant_id, id) DO UPDATE SET queues = excluded.queues, sdk = excluded.sdk,
  sdk_version = excluded.sdk_version, last_seen_at = now();

-- name: ListWorkers :many
SELECT * FROM workers WHERE tenant_id = @tenant_id ORDER BY last_seen_at DESC LIMIT 200;

-- name: QueuesByNames :many
SELECT * FROM queues WHERE tenant_id = @tenant_id AND name = ANY(@names::text[]);
