-- name: CreateQueue :one
INSERT INTO queues (tenant_id, name, weight, max_concurrency, rate_limit_per_sec,
                    default_max_attempts, default_timeout_s, backoff_base_ms, backoff_max_ms)
VALUES (@tenant_id, @name, @weight, @max_concurrency, sqlc.narg(rate_limit_per_sec),
        @default_max_attempts, @default_timeout_s, @backoff_base_ms, @backoff_max_ms)
RETURNING *;

-- name: GetQueue :one
SELECT * FROM queues WHERE tenant_id = @tenant_id AND name = @name;

-- name: ListQueues :many
-- Keyset pagination over (created_at, id): stable under concurrent inserts,
-- and O(page) instead of O(offset).
SELECT * FROM queues
WHERE tenant_id = @tenant_id
  AND (created_at, id) > (coalesce(sqlc.narg(after_created_at)::timestamptz, '-infinity'::timestamptz),
                          coalesce(sqlc.narg(after_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
ORDER BY created_at, id
LIMIT @page_size;

-- name: UpdateQueue :one
UPDATE queues SET
  weight               = coalesce(sqlc.narg(weight), weight),
  max_concurrency      = coalesce(sqlc.narg(max_concurrency), max_concurrency),
  rate_limit_per_sec   = CASE WHEN sqlc.narg(rate_limit_per_sec)::int IS NULL THEN rate_limit_per_sec
                              WHEN sqlc.narg(rate_limit_per_sec)::int = 0 THEN NULL
                              ELSE sqlc.narg(rate_limit_per_sec)::int END,
  default_max_attempts = coalesce(sqlc.narg(default_max_attempts), default_max_attempts),
  default_timeout_s    = coalesce(sqlc.narg(default_timeout_s), default_timeout_s),
  backoff_base_ms      = coalesce(sqlc.narg(backoff_base_ms), backoff_base_ms),
  backoff_max_ms       = coalesce(sqlc.narg(backoff_max_ms), backoff_max_ms)
WHERE tenant_id = @tenant_id AND name = @name
RETURNING *;

-- name: SetQueuePaused :one
UPDATE queues SET paused = @paused WHERE tenant_id = @tenant_id AND name = @name RETURNING *;
