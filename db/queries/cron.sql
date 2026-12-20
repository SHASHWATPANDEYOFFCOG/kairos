-- name: CreateSchedule :one
INSERT INTO cron_schedules (tenant_id, queue_id, partition_id, name, cron_expr, timezone, job_template,
                            misfire_policy, next_fire_at)
VALUES (@tenant_id, @queue_id, @partition_id, @name, @cron_expr, @timezone, @job_template, @misfire_policy, @next_fire_at)
RETURNING *;

-- name: GetSchedule :one
SELECT * FROM cron_schedules WHERE tenant_id = @tenant_id AND name = @name;

-- name: UpdateSchedule :one
UPDATE cron_schedules SET cron_expr = @cron_expr, timezone = @timezone, misfire_policy = @misfire_policy,
  paused = @paused, job_template = @job_template, next_fire_at = @next_fire_at
WHERE tenant_id = @tenant_id AND name = @name
RETURNING *;

-- name: DeleteSchedule :execrows
DELETE FROM cron_schedules WHERE tenant_id = @tenant_id AND name = @name;

-- name: ListSchedules :many
SELECT s.*, q.name AS queue_name FROM cron_schedules s JOIN queues q ON q.id = s.queue_id
WHERE s.tenant_id = @tenant_id ORDER BY s.name;

-- name: DueSchedules :many
SELECT s.*, q.name AS queue_name, q.default_max_attempts, q.default_timeout_s
FROM cron_schedules s JOIN queues q ON q.id = s.queue_id
WHERE s.partition_id = @partition_id AND NOT s.paused AND s.next_fire_at <= now()
ORDER BY s.next_fire_at LIMIT 100
FOR UPDATE OF s SKIP LOCKED;

-- name: InsertCronFire :execrows
INSERT INTO cron_fires (schedule_id, tenant_id, fire_time, job_id) VALUES (@schedule_id, @tenant_id, @fire_time, @job_id)
ON CONFLICT DO NOTHING;

-- name: InsertCronJob :exec
INSERT INTO jobs (id, tenant_id, queue_id, partition_id, kind, payload, priority, state, run_at,
                  max_attempts, timeout_s, idempotency_key, cron_schedule_id)
VALUES (@id, @tenant_id, @queue_id, @partition_id, @kind, @payload, @priority, 'scheduled', now(),
        @max_attempts, @timeout_s, @idempotency_key, @cron_schedule_id);

-- name: AdvanceSchedule :exec
UPDATE cron_schedules SET next_fire_at = @next_fire_at WHERE id = @id;
