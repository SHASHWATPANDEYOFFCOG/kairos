-- +goose Up
-- AI and RAG layer (architecture §5, §7). pgvector stores embeddings next to the data
-- they describe, so retrieval runs under the same RLS policies as everything else.
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE tenant_ai_settings (
  tenant_id uuid PRIMARY KEY REFERENCES tenants ON DELETE CASCADE,
  enabled boolean NOT NULL DEFAULT false,                   -- opt-in
  external_provider_allowed boolean NOT NULL DEFAULT false, -- false = local provider only
  monthly_token_budget bigint NOT NULL DEFAULT 2000000,
  send_payload_fields text[] NOT NULL DEFAULT '{}',         -- allow-list; payloads are never sent by default
  updated_at timestamptz NOT NULL DEFAULT now());

CREATE TYPE rag_source AS ENUM ('runbook','adr','doc','incident_note','failure','cluster_event');

CREATE TABLE rag_documents (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid REFERENCES tenants ON DELETE CASCADE,  -- NULL = global docs shipped with Kairos
  source_type rag_source NOT NULL,
  source_ref text NOT NULL,
  title text NOT NULL,
  content_hash text NOT NULL,                           -- unchanged content is never re-embedded
  metadata jsonb NOT NULL DEFAULT '{}',
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE NULLS NOT DISTINCT (tenant_id, source_type, source_ref));

CREATE TABLE rag_chunks (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  document_id uuid NOT NULL REFERENCES rag_documents ON DELETE CASCADE,
  tenant_id uuid,                                       -- denormalised for RLS and filtering
  ordinal int NOT NULL,
  heading_path text NOT NULL DEFAULT '',
  content text NOT NULL,
  token_count int NOT NULL,
  tsv tsvector GENERATED ALWAYS AS (to_tsvector('english', heading_path || ' ' || content)) STORED,
  embedding vector(1024),                               -- NULL until embedded
  embed_model text,
  UNIQUE (document_id, ordinal));
CREATE INDEX rag_chunks_hnsw ON rag_chunks USING hnsw (embedding vector_cosine_ops) WITH (m = 16, ef_construction = 64);
CREATE INDEX rag_chunks_tsv ON rag_chunks USING gin (tsv);
CREATE INDEX rag_chunks_tenant ON rag_chunks (tenant_id, document_id);

CREATE TABLE failure_fingerprints (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  kind text NOT NULL, queue_id uuid NOT NULL,
  fingerprint text NOT NULL,
  signature text NOT NULL,
  sample_job_id uuid NOT NULL,
  occurrences bigint NOT NULL DEFAULT 1,
  first_seen_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  embedding vector(1024),
  UNIQUE (tenant_id, kind, fingerprint));
CREATE INDEX failure_fp_hnsw ON failure_fingerprints USING hnsw (embedding vector_cosine_ops);

CREATE TABLE job_triage (
  job_id uuid PRIMARY KEY,
  tenant_id uuid NOT NULL,
  fingerprint_id uuid NOT NULL REFERENCES failure_fingerprints,
  summary text NOT NULL,
  suspected_cause text NOT NULL,
  confidence text NOT NULL CHECK (confidence IN ('low','medium','high')),
  citations jsonb NOT NULL,
  removed_citations int NOT NULL DEFAULT 0,
  reused_from_job_id uuid,
  model text, tokens_in int, tokens_out int,
  created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX job_triage_fp ON job_triage (fingerprint_id, created_at DESC);

CREATE TABLE triage_feedback (
  job_id uuid NOT NULL REFERENCES job_triage ON DELETE CASCADE,
  tenant_id uuid NOT NULL,
  user_id uuid NOT NULL, helpful boolean NOT NULL, comment text,
  created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (job_id, user_id));

CREATE TABLE incident_notes (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid NOT NULL, fingerprint_id uuid REFERENCES failure_fingerprints,
  author_user_id uuid NOT NULL, title text NOT NULL, body text NOT NULL, resolution text,
  created_at timestamptz NOT NULL DEFAULT now());

CREATE TABLE copilot_sessions (
  id uuid PRIMARY KEY DEFAULT uuidv7(), tenant_id uuid NOT NULL, user_id uuid NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE copilot_messages (
  id uuid PRIMARY KEY DEFAULT uuidv7(), session_id uuid NOT NULL REFERENCES copilot_sessions ON DELETE CASCADE,
  tenant_id uuid NOT NULL, role text NOT NULL CHECK (role IN ('user','assistant','tool')),
  content text NOT NULL, citations jsonb, tool_calls jsonb, removed_citations int NOT NULL DEFAULT 0,
  tokens_in int, tokens_out int, created_at timestamptz NOT NULL DEFAULT now());

CREATE TABLE llm_usage (
  id bigint GENERATED ALWAYS AS IDENTITY,
  tenant_id uuid NOT NULL, feature text NOT NULL,   -- triage | copilot | nl_cron | nl_workflow | embed
  provider text NOT NULL, model text NOT NULL,
  tokens_in int NOT NULL, tokens_out int NOT NULL, cost_micros bigint NOT NULL,
  latency_ms int NOT NULL, cache_hit boolean NOT NULL, outcome text NOT NULL,
  at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (id, at)) PARTITION BY RANGE (at);
CREATE TABLE llm_usage_default PARTITION OF llm_usage DEFAULT;
CREATE INDEX llm_usage_tenant_at ON llm_usage (tenant_id, at);

-- The key includes the tenant, so a cache hit can never return another tenant's response.
CREATE TABLE llm_cache (
  key text PRIMARY KEY,
  tenant_id uuid NOT NULL,
  response jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), expires_at timestamptz NOT NULL);

ALTER TABLE tenant_ai_settings   ENABLE ROW LEVEL SECURITY;
ALTER TABLE rag_documents        ENABLE ROW LEVEL SECURITY;
ALTER TABLE rag_chunks           ENABLE ROW LEVEL SECURITY;
ALTER TABLE failure_fingerprints ENABLE ROW LEVEL SECURITY;
ALTER TABLE job_triage           ENABLE ROW LEVEL SECURITY;
ALTER TABLE triage_feedback      ENABLE ROW LEVEL SECURITY;
ALTER TABLE incident_notes       ENABLE ROW LEVEL SECURITY;
ALTER TABLE copilot_sessions     ENABLE ROW LEVEL SECURITY;
ALTER TABLE copilot_messages     ENABLE ROW LEVEL SECURITY;
ALTER TABLE llm_usage            ENABLE ROW LEVEL SECURITY;
ALTER TABLE llm_cache            ENABLE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON tenant_ai_settings   TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON failure_fingerprints TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON job_triage           TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON triage_feedback      TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON incident_notes       TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON copilot_sessions     TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON copilot_messages     TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON llm_usage            TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON llm_cache            TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
-- Knowledge: tenants read global docs (tenant_id IS NULL) plus their own, and write only their own.
CREATE POLICY read_global_and_own ON rag_documents FOR SELECT TO kairos_api USING (tenant_id IS NULL OR tenant_id = app_tenant());
CREATE POLICY write_own_insert    ON rag_documents FOR INSERT TO kairos_api WITH CHECK (tenant_id = app_tenant());
CREATE POLICY write_own_update    ON rag_documents FOR UPDATE TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY write_own_delete    ON rag_documents FOR DELETE TO kairos_api USING (tenant_id = app_tenant());
CREATE POLICY read_global_and_own ON rag_chunks FOR SELECT TO kairos_api USING (tenant_id IS NULL OR tenant_id = app_tenant());
CREATE POLICY write_own_insert    ON rag_chunks FOR INSERT TO kairos_api WITH CHECK (tenant_id = app_tenant());
CREATE POLICY write_own_update    ON rag_chunks FOR UPDATE TO kairos_api USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY write_own_delete    ON rag_chunks FOR DELETE TO kairos_api USING (tenant_id = app_tenant());

GRANT SELECT, INSERT, UPDATE ON tenant_ai_settings, failure_fingerprints, job_triage, triage_feedback, llm_cache TO kairos_api;
GRANT SELECT, INSERT, UPDATE, DELETE ON rag_documents, rag_chunks TO kairos_api;
GRANT SELECT, INSERT ON incident_notes, copilot_sessions, copilot_messages, llm_usage TO kairos_api;
-- The scheduler role ingests the global corpus and reads AI settings in the
-- dead-job hook (which runs inside fenced scheduler transactions).
GRANT SELECT, INSERT, UPDATE, DELETE ON rag_documents, rag_chunks TO kairos_scheduler;
GRANT SELECT ON tenant_ai_settings TO kairos_scheduler;

-- +goose Down
DROP TABLE IF EXISTS llm_cache, llm_usage, copilot_messages, copilot_sessions, incident_notes,
  triage_feedback, job_triage, failure_fingerprints, rag_chunks, rag_documents, tenant_ai_settings;
DROP TYPE IF EXISTS rag_source;
