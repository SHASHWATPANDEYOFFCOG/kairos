-- +goose Up
-- Core scheduler schema (architecture §4): jobs, attempts, events, partitions,
-- membership, cron and workflows. Tenant tables get RLS for kairos_api;
-- kairos_scheduler (BYPASSRLS) runs the partition-owned loops.

CREATE TYPE job_state AS ENUM
  ('blocked','scheduled','ready','leased','succeeded','skipped','dead','cancelled');
CREATE TYPE misfire_policy AS ENUM ('skip','fire_once','fire_all');
CREATE TYPE node_kind AS ENUM ('task','sleep','branch');

CREATE TABLE jobs (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  queue_id uuid NOT NULL REFERENCES queues,
  partition_id smallint NOT NULL CHECK (partition_id BETWEEN 0 AND 63),
  kind text NOT NULL,
  node_kind node_kind NOT NULL DEFAULT 'task',
  payload jsonb NOT NULL DEFAULT '{}',
  payload_sensitive boolean NOT NULL DEFAULT false,
  priority smallint NOT NULL DEFAULT 0,
  state job_state NOT NULL,
  run_at timestamptz NOT NULL DEFAULT now(),
  attempts int NOT NULL DEFAULT 0,
  max_attempts int NOT NULL CHECK (max_attempts BETWEEN 1 AND 100),
  timeout_s int NOT NULL CHECK (timeout_s BETWEEN 1 AND 86400),
  deadline_at timestamptz,
  idempotency_key text,
  concurrency_key text,
  lease_worker_id text, lease_epoch bigint, lease_expires_at timestamptz,
  result jsonb, last_error text,
  workflow_run_id uuid, workflow_node text,
  pending_deps int NOT NULL DEFAULT 0,
  succeeded_parents int NOT NULL DEFAULT 0,
  branch_condition text,
  sleep_ms bigint,                       -- sleep nodes: duration applied when they become scheduled
  cron_schedule_id uuid,
  traceparent text,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz);

CREATE INDEX jobs_due      ON jobs (partition_id, run_at) WHERE state = 'scheduled';
CREATE INDEX jobs_ready    ON jobs (partition_id, queue_id, priority DESC, run_at) WHERE state = 'ready';
CREATE INDEX jobs_expiring ON jobs (partition_id, lease_expires_at) WHERE state = 'leased';
CREATE UNIQUE INDEX jobs_idem ON jobs (tenant_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE UNIQUE INDEX jobs_one_per_key ON jobs (tenant_id, concurrency_key)
  WHERE state = 'leased' AND concurrency_key IS NOT NULL;
CREATE INDEX jobs_by_run ON jobs (workflow_run_id) WHERE workflow_run_id IS NOT NULL;
CREATE INDEX jobs_list   ON jobs (tenant_id, queue_id, created_at DESC);
CREATE INDEX jobs_dead   ON jobs (tenant_id, queue_id, finished_at DESC) WHERE state = 'dead';

CREATE TABLE job_attempts (
  job_id uuid NOT NULL REFERENCES jobs ON DELETE CASCADE,
  attempt int NOT NULL,
  tenant_id uuid NOT NULL,               -- denormalised for RLS
  worker_id text NOT NULL, node_id text NOT NULL, epoch bigint NOT NULL,
  started_at timestamptz NOT NULL, finished_at timestamptz,
  outcome text, error text,
  PRIMARY KEY (job_id, attempt));

CREATE TABLE job_events (
  id bigint GENERATED ALWAYS AS IDENTITY,
  tenant_id uuid NOT NULL, job_id uuid NOT NULL,
  from_state job_state, to_state job_state NOT NULL,
  node_id text, epoch bigint, worker_id text,
  actor text NOT NULL,
  at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, at)) PARTITION BY RANGE (at);
-- The default partition takes every row; daily partitions can be attached
-- later without changing writers.
CREATE TABLE job_events_default PARTITION OF job_events DEFAULT;
CREATE INDEX job_events_job ON job_events (job_id, at);

CREATE TABLE partitions (
  id smallint PRIMARY KEY CHECK (id BETWEEN 0 AND 63),
  owner_node text, epoch bigint NOT NULL DEFAULT 0, lease_expires_at timestamptz);
INSERT INTO partitions (id) SELECT g FROM generate_series(0, 63) g;

CREATE TABLE nodes (
  id text PRIMARY KEY, rpc_address text NOT NULL,
  started_at timestamptz NOT NULL, heartbeat_at timestamptz NOT NULL);

CREATE TABLE cluster_events (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  kind text NOT NULL,
  partition_id smallint, node_id text, epoch bigint, detail jsonb,
  at timestamptz NOT NULL DEFAULT now());
CREATE INDEX cluster_events_at ON cluster_events (at);

CREATE TABLE workers (
  id text NOT NULL, tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  queues text[] NOT NULL,
  sdk text NOT NULL, sdk_version text NOT NULL, last_seen_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, id));

CREATE TABLE cron_schedules (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  queue_id uuid NOT NULL REFERENCES queues,
  partition_id smallint NOT NULL CHECK (partition_id BETWEEN 0 AND 63),
  name text NOT NULL,
  cron_expr text NOT NULL, timezone text NOT NULL DEFAULT 'UTC',
  job_template jsonb NOT NULL,
  misfire_policy misfire_policy NOT NULL DEFAULT 'fire_once',
  next_fire_at timestamptz NOT NULL, paused boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, name));
CREATE INDEX cron_due ON cron_schedules (partition_id, next_fire_at) WHERE NOT paused;

CREATE TABLE cron_fires (
  schedule_id uuid NOT NULL REFERENCES cron_schedules ON DELETE CASCADE,
  tenant_id uuid NOT NULL,
  fire_time timestamptz NOT NULL, job_id uuid NOT NULL,
  PRIMARY KEY (schedule_id, fire_time));

CREATE TABLE workflows (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  name text NOT NULL, version int NOT NULL, definition jsonb NOT NULL,
  topo_order text[] NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (tenant_id, name, version));

CREATE TABLE workflow_runs (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  workflow_id uuid NOT NULL REFERENCES workflows, state text NOT NULL,
  failure_policy text NOT NULL DEFAULT 'fail_fast' CHECK (failure_policy IN ('fail_fast','continue')),
  input jsonb, started_at timestamptz NOT NULL DEFAULT now(), finished_at timestamptz);
CREATE INDEX workflow_runs_list ON workflow_runs (tenant_id, started_at DESC);

CREATE TABLE workflow_edges (
  workflow_run_id uuid NOT NULL, tenant_id uuid NOT NULL,
  parent_job_id uuid NOT NULL, child_job_id uuid NOT NULL,
  PRIMARY KEY (parent_job_id, child_job_id));
CREATE INDEX workflow_edges_child ON workflow_edges (child_job_id);

-- RLS: every tenant-scoped table.
ALTER TABLE jobs           ENABLE ROW LEVEL SECURITY;
ALTER TABLE job_attempts   ENABLE ROW LEVEL SECURITY;
ALTER TABLE job_events     ENABLE ROW LEVEL SECURITY;
ALTER TABLE workers        ENABLE ROW LEVEL SECURITY;
ALTER TABLE cron_schedules ENABLE ROW LEVEL SECURITY;
ALTER TABLE cron_fires     ENABLE ROW LEVEL SECURITY;
ALTER TABLE workflows      ENABLE ROW LEVEL SECURITY;
ALTER TABLE workflow_runs  ENABLE ROW LEVEL SECURITY;
ALTER TABLE workflow_edges ENABLE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON jobs           TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON job_attempts   TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON job_events     TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON workers        TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON cron_schedules TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON cron_fires     TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON workflows      TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON workflow_runs  TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON workflow_edges TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());

GRANT SELECT, INSERT, UPDATE ON jobs, job_attempts, workers, cron_schedules, workflows, workflow_runs TO kairos_api;
GRANT SELECT, INSERT ON job_events, workflow_edges, cron_fires TO kairos_api;
GRANT DELETE ON cron_schedules TO kairos_api;
GRANT SELECT ON partitions, nodes, cluster_events TO kairos_api;

GRANT SELECT, INSERT, UPDATE ON jobs, job_attempts, partitions, nodes, workflow_runs, cron_schedules TO kairos_scheduler;
GRANT SELECT, INSERT ON job_events, cluster_events, cron_fires, workflow_edges, workflows TO kairos_scheduler;
GRANT SELECT ON tenants, workers TO kairos_scheduler;
GRANT DELETE ON nodes TO kairos_scheduler;

-- +goose Down
DROP TABLE IF EXISTS workflow_edges, workflow_runs, workflows, cron_fires, cron_schedules,
  workers, cluster_events, nodes, partitions, job_events, job_attempts, jobs;
DROP TYPE IF EXISTS node_kind, misfire_policy, job_state;
