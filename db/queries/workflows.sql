-- DAG advancement queries. They take no role-specific privileges, so the same
-- code runs inside a worker's Complete (kairos_api, RLS) and inside the
-- owner's sleep-node promotion (kairos_scheduler, fenced).

-- name: InsertWorkflow :one
INSERT INTO workflows (tenant_id, name, version, definition, topo_order)
VALUES (@tenant_id, @name,
        coalesce((SELECT max(version) FROM workflows w WHERE w.tenant_id = @tenant_id AND w.name = @name), 0) + 1,
        @definition, @topo_order)
RETURNING *;

-- name: GetWorkflow :one
SELECT * FROM workflows WHERE tenant_id = @tenant_id AND name = @name
  AND (@version::int = 0 OR version = @version::int)
ORDER BY version DESC LIMIT 1;

-- name: GetWorkflowByID :one
SELECT * FROM workflows WHERE id = @id;

-- name: ListWorkflows :many
SELECT DISTINCT ON (name) * FROM workflows WHERE tenant_id = @tenant_id ORDER BY name, version DESC;

-- name: InsertRun :one
INSERT INTO workflow_runs (id, tenant_id, workflow_id, state, failure_policy, input)
VALUES (@id, @tenant_id, @workflow_id, 'running', @failure_policy, @input)
RETURNING *;

-- name: InsertEdge :exec
INSERT INTO workflow_edges (workflow_run_id, tenant_id, parent_job_id, child_job_id)
VALUES (@workflow_run_id, @tenant_id, @parent_job_id, @child_job_id);

-- name: GetRun :one
SELECT r.*, w.name AS workflow_name, w.definition FROM workflow_runs r JOIN workflows w ON w.id = r.workflow_id
WHERE r.id = @id;

-- name: ListRuns :many
SELECT r.*, w.name AS workflow_name FROM workflow_runs r JOIN workflows w ON w.id = r.workflow_id
WHERE r.tenant_id = @tenant_id ORDER BY r.started_at DESC LIMIT @max_rows;

-- name: RunJobs :many
SELECT * FROM jobs WHERE workflow_run_id = @workflow_run_id ORDER BY created_at, id;

-- name: ChildEdges :many
SELECT c.id, c.branch_condition FROM workflow_edges e JOIN jobs c ON c.id = e.child_job_id
WHERE e.parent_job_id = @parent_job_id;

-- name: RunResults :many
SELECT workflow_node, result FROM jobs
WHERE workflow_run_id = @workflow_run_id AND state = 'succeeded' AND workflow_node IS NOT NULL;

-- name: DecrementChild :one
UPDATE jobs SET pending_deps = pending_deps - 1,
  succeeded_parents = succeeded_parents + CASE WHEN @edge_taken::bool THEN 1 ELSE 0 END,
  updated_at = now()
WHERE id = @id AND state = 'blocked'
RETURNING id, tenant_id, pending_deps, succeeded_parents, node_kind, sleep_ms;

-- name: ScheduleChild :one
UPDATE jobs SET state = 'scheduled', run_at = now() + make_interval(secs => coalesce(sleep_ms, 0)::float8 / 1000),
  updated_at = now()
WHERE id = @id AND state = 'blocked'
RETURNING id, partition_id, run_at;

-- name: SkipChild :one
UPDATE jobs SET state = 'skipped', finished_at = now(), updated_at = now()
WHERE id = @id AND state = 'blocked'
RETURNING id;

-- name: CancelRunJobs :many
WITH c AS (SELECT j.id, j.tenant_id, j.state AS from_state FROM jobs j
           WHERE j.workflow_run_id = @workflow_run_id AND j.state IN ('blocked','scheduled','ready')
           FOR UPDATE)
UPDATE jobs SET state = 'cancelled', finished_at = now(), updated_at = now()
FROM c WHERE jobs.id = c.id
RETURNING jobs.id, jobs.tenant_id, c.from_state;

-- name: CancelDescendants :many
WITH RECURSIVE d(id) AS (
  SELECT we.child_job_id FROM workflow_edges we WHERE we.parent_job_id = @root_job_id::uuid
  UNION
  SELECT e.child_job_id FROM workflow_edges e JOIN d ON e.parent_job_id = d.id),
c AS (SELECT j.id, j.tenant_id, j.state AS from_state FROM jobs j JOIN d ON d.id = j.id
      WHERE j.state IN ('blocked','scheduled','ready') FOR UPDATE OF j)
UPDATE jobs SET state = 'cancelled', finished_at = now(), updated_at = now()
FROM c WHERE jobs.id = c.id
RETURNING jobs.id, jobs.tenant_id, c.from_state;

-- name: RunPolicy :one
SELECT failure_policy, state FROM workflow_runs WHERE id = @id FOR UPDATE;

-- name: RunTerminalSummary :one
SELECT count(*) FILTER (WHERE state NOT IN ('succeeded','skipped','dead','cancelled'))::bigint AS open,
       count(*) FILTER (WHERE state = 'dead')::bigint AS dead,
       count(*) FILTER (WHERE state = 'cancelled')::bigint AS cancelled
FROM jobs WHERE workflow_run_id = @workflow_run_id;

-- name: FinishRun :exec
UPDATE workflow_runs SET state = @state, finished_at = now() WHERE id = @id AND finished_at IS NULL;
