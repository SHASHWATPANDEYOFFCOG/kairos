-- Partition-owned scheduler loops, run as kairos_scheduler (BYPASSRLS).
-- Every transaction here starts with FencePartition: a FOR SHARE lock on the
-- partition row that succeeds only if this node still holds the epoch. The
-- share lock makes a concurrent acquire (which must UPDATE the row and bump
-- the epoch) wait until this transaction ends, so the fence holds for the
-- whole transaction, not just the first statement.

-- name: FencePartition :one
SELECT epoch FROM partitions WHERE id = @id AND owner_node = @owner_node AND epoch = @epoch FOR SHARE;

-- name: DueJobs :many
SELECT id, partition_id, run_at FROM jobs
WHERE state = 'scheduled' AND partition_id = ANY(@partition_ids::smallint[]) AND run_at <= @horizon
ORDER BY run_at LIMIT @max_rows;

-- name: PromoteJobs :many
UPDATE jobs SET state = CASE
    WHEN deadline_at IS NOT NULL AND deadline_at <= now() THEN 'cancelled'::job_state
    WHEN node_kind = 'sleep' THEN 'succeeded'::job_state
    ELSE 'ready'::job_state END,
  finished_at = CASE WHEN node_kind = 'sleep' OR (deadline_at IS NOT NULL AND deadline_at <= now()) THEN now() END,
  updated_at = now()
WHERE partition_id = @partition_id AND id = ANY(@ids::uuid[]) AND state = 'scheduled' AND run_at <= now()
RETURNING id, tenant_id, queue_id, state, node_kind, workflow_run_id;

-- name: InsertEvents :exec
INSERT INTO job_events (tenant_id, job_id, from_state, to_state, node_id, epoch, actor)
SELECT unnest(@tenant_ids::uuid[]), unnest(@job_ids::uuid[]), @from_state::job_state,
       unnest(@to_states::text[])::job_state, @node_id::text, @epoch::bigint, @actor::text;

-- name: ReadyCounts :many
SELECT j.queue_id, max(q.weight)::int AS weight, count(*)::int AS n FROM jobs j JOIN queues q ON q.id = j.queue_id
WHERE j.state = 'ready' AND j.partition_id = ANY(@partition_ids::smallint[])
GROUP BY j.queue_id;

-- name: QueueLimits :many
SELECT id, weight, rate_limit_per_sec, paused FROM queues WHERE id = ANY(@ids::uuid[]);

-- name: LeaseCandidate :one
SELECT j.id, j.partition_id FROM jobs j
WHERE j.tenant_id = @tenant_id AND j.queue_id = @queue_id AND j.state = 'ready'
  AND j.partition_id = ANY(@partition_ids::smallint[])
  AND NOT (j.id = ANY(coalesce(@exclude::uuid[], '{}'::uuid[])))  -- a NULL array would filter every row
  AND (j.concurrency_key IS NULL OR NOT EXISTS (
        SELECT 1 FROM jobs l WHERE l.tenant_id = j.tenant_id AND l.concurrency_key = j.concurrency_key
          AND l.state = 'leased'))
ORDER BY j.priority DESC, j.run_at
LIMIT 1 FOR UPDATE OF j SKIP LOCKED;

-- name: TakeQueueSlot :one
UPDATE queues SET inflight = inflight + 1
WHERE id = @id AND inflight < max_concurrency AND NOT paused
RETURNING id;

-- name: LeaseJob :one
UPDATE jobs SET state = 'leased', attempts = attempts + 1, lease_worker_id = @worker_id,
  lease_epoch = @epoch, lease_expires_at = now() + make_interval(secs => timeout_s), updated_at = now()
WHERE id = @id AND state = 'ready'
RETURNING *;

-- name: InsertAttempt :exec
INSERT INTO job_attempts (job_id, attempt, tenant_id, worker_id, node_id, epoch, started_at)
VALUES (@job_id, @attempt, @tenant_id, @worker_id, @node_id, @epoch, now());

-- name: ExpiredLeases :many
SELECT j.id, j.tenant_id, j.queue_id, j.attempts, j.max_attempts, j.deadline_at, j.workflow_run_id,
       q.backoff_base_ms, q.backoff_max_ms, q.system
FROM jobs j JOIN queues q ON q.id = j.queue_id
WHERE j.partition_id = @partition_id AND j.state = 'leased' AND j.lease_expires_at < now()
ORDER BY j.lease_expires_at LIMIT 200
FOR UPDATE OF j SKIP LOCKED;

-- name: ExpireLease :one
UPDATE jobs SET state = @state, run_at = @run_at, last_error = 'lease expired',
  finished_at = CASE WHEN @state::job_state IN ('dead','cancelled') THEN now() ELSE NULL END,
  lease_worker_id = NULL, lease_expires_at = NULL, updated_at = now()
WHERE id = @id AND state = 'leased'
RETURNING *;

-- name: SchedulerDecrementInflight :exec
UPDATE queues SET inflight = greatest(inflight - 1, 0) WHERE id = @id;

-- name: SchedulerFinishAttempt :exec
UPDATE job_attempts SET finished_at = now(), outcome = @outcome, error = sqlc.narg(error)
WHERE job_id = @job_id AND attempt = @attempt;

-- name: SchedulerNotifyDue :exec
SELECT pg_notify('kairos_due', @payload::text);
