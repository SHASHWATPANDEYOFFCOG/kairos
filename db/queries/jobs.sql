-- Request-path job queries. They run as kairos_api, so RLS applies; every
-- statement also filters tenant_id explicitly (defence in depth).

-- name: InsertJob :one
INSERT INTO jobs (id, tenant_id, queue_id, partition_id, kind, node_kind, payload, payload_sensitive,
                  priority, state, run_at, max_attempts, timeout_s, deadline_at, idempotency_key,
                  concurrency_key, workflow_run_id, workflow_node, pending_deps, branch_condition,
                  sleep_ms, cron_schedule_id, traceparent)
VALUES (@id, @tenant_id, @queue_id, @partition_id, @kind, @node_kind, @payload, @payload_sensitive,
        @priority, @state, @run_at, @max_attempts, @timeout_s, sqlc.narg(deadline_at), sqlc.narg(idempotency_key),
        sqlc.narg(concurrency_key), sqlc.narg(workflow_run_id), sqlc.narg(workflow_node), @pending_deps,
        sqlc.narg(branch_condition), sqlc.narg(sleep_ms), sqlc.narg(cron_schedule_id), sqlc.narg(traceparent))
ON CONFLICT (tenant_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
RETURNING *;

-- name: GetJobByIdempotencyKey :one
SELECT * FROM jobs WHERE tenant_id = @tenant_id AND idempotency_key = @idempotency_key;

-- name: GetJob :one
SELECT * FROM jobs WHERE tenant_id = @tenant_id AND id = @id;

-- name: ListJobs :many
SELECT * FROM jobs
WHERE tenant_id = @tenant_id
  AND (sqlc.narg(queue_id)::uuid IS NULL OR queue_id = sqlc.narg(queue_id)::uuid)
  AND (sqlc.narg(state)::job_state IS NULL OR state = sqlc.narg(state)::job_state)
  AND (sqlc.narg(kind)::text IS NULL OR kind = sqlc.narg(kind)::text)
  AND (sqlc.narg(idempotency_key)::text IS NULL OR idempotency_key = sqlc.narg(idempotency_key)::text)
  AND (created_at, id) < (coalesce(sqlc.narg(before_created_at)::timestamptz, 'infinity'::timestamptz),
                          coalesce(sqlc.narg(before_id)::uuid, 'ffffffff-ffff-ffff-ffff-ffffffffffff'::uuid))
ORDER BY created_at DESC, id DESC
LIMIT @page_size;

-- name: ListDeadJobs :many
SELECT * FROM jobs
WHERE tenant_id = @tenant_id AND state = 'dead'
  AND (sqlc.narg(queue_id)::uuid IS NULL OR queue_id = sqlc.narg(queue_id)::uuid)
  AND (finished_at, id) < (coalesce(sqlc.narg(before_finished_at)::timestamptz, 'infinity'::timestamptz),
                           coalesce(sqlc.narg(before_id)::uuid, 'ffffffff-ffff-ffff-ffff-ffffffffffff'::uuid))
ORDER BY finished_at DESC, id DESC
LIMIT @page_size;

-- name: ReplayCandidates :many
SELECT id, kind, last_error FROM jobs
WHERE tenant_id = @tenant_id AND state = 'dead'
  AND (sqlc.narg(queue_id)::uuid IS NULL OR queue_id = sqlc.narg(queue_id)::uuid)
  AND (sqlc.narg(kind)::text IS NULL OR kind = sqlc.narg(kind)::text)
  AND finished_at >= coalesce(sqlc.narg(since)::timestamptz, '-infinity'::timestamptz)
  AND finished_at <= coalesce(sqlc.narg(until)::timestamptz, 'infinity'::timestamptz)
ORDER BY finished_at
LIMIT 10000;

-- name: ReplayJobs :many
UPDATE jobs SET state = 'scheduled', max_attempts = attempts + max_attempts, run_at = now(), finished_at = NULL, updated_at = now()
WHERE tenant_id = @tenant_id AND id = ANY(@ids::uuid[]) AND state = 'dead'
RETURNING id, partition_id, run_at;

-- name: CancelJob :one
WITH c AS (SELECT j.id, j.state AS from_state FROM jobs j
           WHERE j.tenant_id = @tenant_id AND j.id = @id AND j.state IN ('blocked','scheduled','ready')
           FOR UPDATE)
UPDATE jobs SET state = 'cancelled', finished_at = now(), updated_at = now()
FROM c WHERE jobs.id = c.id
RETURNING jobs.*, c.from_state;

-- name: RetryJob :one
UPDATE jobs SET state = 'scheduled', max_attempts = attempts + max_attempts, run_at = now(), finished_at = NULL, updated_at = now()
WHERE tenant_id = @tenant_id AND id = @id AND state = 'dead'
RETURNING *;

-- name: ListAttempts :many
SELECT * FROM job_attempts WHERE tenant_id = @tenant_id AND job_id = @job_id ORDER BY attempt;

-- name: ListJobEvents :many
SELECT * FROM job_events WHERE tenant_id = @tenant_id AND job_id = @job_id ORDER BY at, id;

-- name: InsertJobEvent :exec
INSERT INTO job_events (tenant_id, job_id, from_state, to_state, node_id, epoch, worker_id, actor)
VALUES (@tenant_id, @job_id, sqlc.narg(from_state), @to_state, sqlc.narg(node_id), sqlc.narg(epoch),
        sqlc.narg(worker_id), @actor);

-- name: NotifyDue :exec
SELECT pg_notify('kairos_due', @payload::text);

-- name: GetQueueByID :one
SELECT * FROM queues WHERE id = @id;

-- name: QueueStats :many
SELECT state, count(*)::bigint AS n FROM jobs
WHERE tenant_id = @tenant_id AND queue_id = @queue_id GROUP BY state;

-- name: QueueThroughput :one
SELECT count(*) FILTER (WHERE to_state = 'succeeded')::bigint AS succeeded_5m,
       count(*) FILTER (WHERE to_state = 'leased')::bigint AS dispatched_5m
FROM job_events e
WHERE e.tenant_id = @tenant_id AND e.at > now() - interval '5 minutes'
  AND e.job_id IN (SELECT id FROM jobs WHERE tenant_id = @tenant_id AND queue_id = @queue_id);

-- name: OldestReadyAge :one
SELECT coalesce(extract(epoch FROM now() - min(run_at)), 0)::float8 AS lag_seconds
FROM jobs WHERE tenant_id = @tenant_id AND queue_id = @queue_id AND state IN ('ready','scheduled') AND run_at <= now();
