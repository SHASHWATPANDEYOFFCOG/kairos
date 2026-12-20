-- Invariant 2: no lost jobs.
-- After faults stop, load stops and cron schedules are paused, every job created
-- during the run reaches a terminal state within the quiescence window. Jobs
-- still waiting on a future run_at (for example a long durable sleep) are not lost.
-- Every returned row is a violation.
SELECT j.id AS job_id, j.state, j.kind, j.attempts, j.run_at, j.lease_expires_at, j.partition_id
FROM jobs j
WHERE j.state NOT IN ('succeeded', 'skipped', 'dead', 'cancelled')
  AND NOT (j.state = 'scheduled' AND j.run_at > now())
ORDER BY j.created_at;
