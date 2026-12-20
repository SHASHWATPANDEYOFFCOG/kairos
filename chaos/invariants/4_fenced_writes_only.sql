-- Invariant 4: fenced writes only.
-- No job_events transition by a scheduler actor carries an epoch that was
-- already stale when the transaction began. A newer epoch's
-- 'partition_acquired' event is written in its own statement *after* the
-- acquiring UPDATE got the partition row lock. Every fenced transaction holds
-- FOR SHARE on that row from FencePartition to commit, so a legitimately
-- fenced event's transaction start (job_events.at = now()) always precedes the
-- next epoch's acquisition record.
-- Also, the node must actually have acquired that (partition, epoch).
-- Every returned row is a violation.
SELECT 'stale_epoch' AS violation, e.id AS event_id, e.job_id, e.node_id, e.epoch, e.at,
       c.epoch AS newer_epoch, c.node_id AS newer_owner, c.at AS newer_acquired_at
FROM job_events e
JOIN jobs j ON j.id = e.job_id
JOIN cluster_events c ON c.kind = 'partition_acquired' AND c.partition_id = j.partition_id
                     AND c.epoch > e.epoch AND c.at <= e.at
WHERE e.actor LIKE 'scheduler:%'
UNION ALL
SELECT 'epoch_never_acquired_by_node', e.id, e.job_id, e.node_id, e.epoch, e.at, NULL, NULL, NULL
FROM job_events e
JOIN jobs j ON j.id = e.job_id
WHERE e.actor LIKE 'scheduler:%'
  AND NOT EXISTS (SELECT 1 FROM cluster_events c
                   WHERE c.kind = 'partition_acquired' AND c.partition_id = j.partition_id
                     AND c.epoch = e.epoch AND c.node_id = e.node_id)
UNION ALL
SELECT 'scheduler_event_without_epoch', e.id, e.job_id, e.node_id, NULL, e.at, NULL, NULL, NULL
FROM job_events e
WHERE e.actor LIKE 'scheduler:%' AND (e.epoch IS NULL OR e.node_id IS NULL);
