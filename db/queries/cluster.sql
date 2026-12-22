-- name: HeartbeatNode :exec
INSERT INTO nodes (id, rpc_address, started_at, heartbeat_at) VALUES (@id, @rpc_address, @started_at, now())
ON CONFLICT (id) DO UPDATE SET rpc_address = excluded.rpc_address, heartbeat_at = now();

-- name: LiveNodes :many
SELECT id FROM nodes WHERE heartbeat_at > now() - interval '6 seconds' ORDER BY id;

-- name: RemoveNode :exec
DELETE FROM nodes WHERE id = @id;

-- name: AcquirePartition :one
UPDATE partitions
SET owner_node = @owner_node, epoch = epoch + 1, lease_expires_at = now() + make_interval(secs => @ttl_seconds::int)
WHERE id = @id AND (owner_node IS NULL OR lease_expires_at < now())
RETURNING epoch;

-- name: RenewPartition :execrows
UPDATE partitions SET lease_expires_at = now() + make_interval(secs => @ttl_seconds::int)
WHERE id = @id AND owner_node = @owner_node AND epoch = @epoch;

-- name: ReleasePartition :execrows
UPDATE partitions SET owner_node = NULL, lease_expires_at = NULL
WHERE id = @id AND owner_node = @owner_node AND epoch = @epoch;

-- name: InsertClusterEvent :exec
INSERT INTO cluster_events (kind, partition_id, node_id, epoch, detail)
VALUES (@kind, sqlc.narg(partition_id), sqlc.narg(node_id), sqlc.narg(epoch), sqlc.narg(detail));

-- name: ListNodes :many
SELECT n.*, (n.heartbeat_at > now() - interval '6 seconds') AS live,
  (SELECT count(*) FROM partitions p WHERE p.owner_node = n.id AND p.lease_expires_at > now())::int AS owned
FROM nodes n ORDER BY n.id;

-- name: ListPartitions :many
SELECT p.*, (SELECT count(*) FROM jobs j WHERE j.partition_id = p.id AND j.state = 'scheduled' AND j.run_at <= now())::bigint AS due
FROM partitions p ORDER BY p.id;

-- name: ListClusterEvents :many
SELECT * FROM cluster_events WHERE at >= @since ORDER BY id DESC LIMIT @max_rows;

-- name: ListWorkers :many
SELECT w.id, w.queues, w.sdk, w.sdk_version, w.last_seen_at,
  (w.last_seen_at > now() - interval '30 seconds') AS live,
  (SELECT count(*) FROM jobs j WHERE j.tenant_id = w.tenant_id AND j.state = 'leased' AND j.lease_worker_id = w.id)::int AS inflight
FROM workers w WHERE w.tenant_id = @tenant_id ORDER BY w.last_seen_at DESC LIMIT 500;
