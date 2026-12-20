-- Invariant 5: DAG correctness.
-- No child started before every parent was terminal with at least one taken,
-- succeeded parent. No skipped node ever ran. Sleep nodes never reach a worker.
-- Every returned row is a violation.
SELECT 'child_started_before_parent_terminal' AS violation, e.child_job_id AS job_id, e.parent_job_id, a.started_at, p.finished_at
FROM workflow_edges e
JOIN jobs p ON p.id = e.parent_job_id
JOIN job_attempts a ON a.job_id = e.child_job_id AND a.attempt = 1
WHERE p.finished_at IS NULL OR a.started_at < p.finished_at
   OR p.state NOT IN ('succeeded', 'skipped', 'dead', 'cancelled')
UNION ALL
SELECT 'child_ran_without_successful_parent', c.id, NULL, min(a.started_at), NULL
FROM jobs c
JOIN job_attempts a ON a.job_id = c.id
WHERE c.workflow_run_id IS NOT NULL
  AND EXISTS (SELECT 1 FROM workflow_edges e WHERE e.child_job_id = c.id)
  AND NOT EXISTS (SELECT 1 FROM workflow_edges e JOIN jobs p ON p.id = e.parent_job_id
                   WHERE e.child_job_id = c.id AND p.state = 'succeeded')
GROUP BY c.id
UNION ALL
SELECT 'skipped_node_ran', j.id, NULL, min(a.started_at), NULL
FROM jobs j JOIN job_attempts a ON a.job_id = j.id
WHERE j.state = 'skipped' GROUP BY j.id
UNION ALL
SELECT 'sleep_node_reached_worker', j.id, NULL, min(a.started_at), NULL
FROM jobs j JOIN job_attempts a ON a.job_id = j.id
WHERE j.node_kind = 'sleep' GROUP BY j.id;
