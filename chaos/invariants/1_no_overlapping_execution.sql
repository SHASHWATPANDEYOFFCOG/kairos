-- Invariant 1: no overlapping execution.
-- For any job, no two attempts on different workers have overlapping
-- [started_at, finished_at] intervals, unless the earlier lease had expired
-- (outcome 'lease_expired'), in which case its late Complete must have been
-- rejected: so at most one attempt per job may ever be recorded as succeeded,
-- and a succeeded job's success must be its final attempt.
-- Every returned row is a violation.
SELECT 'overlap' AS violation, a.job_id, a.attempt AS first_attempt, b.attempt AS second_attempt,
       a.worker_id AS first_worker, b.worker_id AS second_worker
FROM job_attempts a
JOIN job_attempts b ON b.job_id = a.job_id AND b.attempt > a.attempt AND b.worker_id <> a.worker_id
WHERE coalesce(a.outcome, '') <> 'lease_expired'
  AND tstzrange(a.started_at, coalesce(a.finished_at, 'infinity'), '[)')
   && tstzrange(b.started_at, coalesce(b.finished_at, 'infinity'), '[)')
UNION ALL
SELECT 'double_success', job_id, min(attempt), max(attempt), NULL, NULL
FROM job_attempts WHERE outcome = 'succeeded'
GROUP BY job_id HAVING count(*) > 1
UNION ALL
SELECT 'success_not_final_attempt', j.id, a.attempt, j.attempts, a.worker_id, NULL
FROM jobs j JOIN job_attempts a ON a.job_id = j.id AND a.outcome = 'succeeded'
WHERE j.state = 'succeeded' AND a.attempt <> j.attempts;
