-- Invariant 3: exactly-once cron.
-- Each fire time appears at most once in cron_fires (the primary key enforces
-- this) and produced exactly one job. chaosctl separately checks completeness:
-- every due fire time in the window, computed with internal/cron, is present.
-- Every returned row is a violation.
SELECT 'fire_without_exactly_one_job' AS violation, f.schedule_id, f.fire_time,
       (SELECT count(*) FROM jobs j
         WHERE j.tenant_id = f.tenant_id
           AND j.idempotency_key = 'cron:' || f.schedule_id || ':' || extract(epoch FROM f.fire_time)::bigint) AS jobs
FROM cron_fires f
WHERE (SELECT count(*) FROM jobs j
        WHERE j.tenant_id = f.tenant_id
          AND j.idempotency_key = 'cron:' || f.schedule_id || ':' || extract(epoch FROM f.fire_time)::bigint) <> 1
UNION ALL
SELECT 'cron_job_without_fire', NULL, NULL, count(*)
FROM jobs j
WHERE j.idempotency_key LIKE 'cron:%'
  AND NOT EXISTS (SELECT 1 FROM cron_fires f WHERE f.job_id = j.id)
HAVING count(*) > 0;
