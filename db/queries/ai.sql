-- AI layer queries (architecture §7). Tenant-scoped ones run as kairos_api under RLS
-- and also filter by tenant_id explicitly.

-- name: GetAiSettings :one
SELECT * FROM tenant_ai_settings WHERE tenant_id = @tenant_id;

-- name: UpsertAiSettings :one
INSERT INTO tenant_ai_settings (tenant_id, enabled, external_provider_allowed, monthly_token_budget, send_payload_fields)
VALUES (@tenant_id, @enabled, @external_provider_allowed, @monthly_token_budget, @send_payload_fields)
ON CONFLICT (tenant_id) DO UPDATE SET enabled = excluded.enabled,
  external_provider_allowed = excluded.external_provider_allowed,
  monthly_token_budget = excluded.monthly_token_budget,
  send_payload_fields = excluded.send_payload_fields, updated_at = now()
RETURNING *;

-- name: EnsureSystemQueue :exec
-- _ai.* queues are created by Kairos (users cannot create '_' names).
INSERT INTO queues (tenant_id, name, system, weight, max_concurrency, default_max_attempts, default_timeout_s,
                    backoff_base_ms, backoff_max_ms)
VALUES (@tenant_id, @name, true, 1, @max_concurrency, 4, 120, 2000, 300000)
ON CONFLICT (tenant_id, name) DO NOTHING;

-- name: TriageQueueForTenant :one
-- Used by the dead-job hook in the same transaction as the job dying.
SELECT q.id FROM queues q JOIN tenant_ai_settings s ON s.tenant_id = q.tenant_id
WHERE q.tenant_id = @tenant_id AND q.name = '_ai.triage' AND s.enabled;

-- name: ActiveTriageQueues :many
-- The in-process AI worker polls these (scheduler role, all tenants).
SELECT q.id, q.tenant_id FROM queues q JOIN tenant_ai_settings s ON s.tenant_id = q.tenant_id
WHERE q.name = '_ai.triage' AND s.enabled AND NOT q.paused;

-- name: MonthlyTokens :one
SELECT coalesce(sum(tokens_in + tokens_out), 0)::bigint FROM llm_usage
WHERE tenant_id = @tenant_id AND at >= @since;

-- name: UsageByFeature :many
SELECT feature, count(*)::bigint AS requests, coalesce(sum(tokens_in), 0)::bigint AS tokens_in,
  coalesce(sum(tokens_out), 0)::bigint AS tokens_out, coalesce(sum(cost_micros), 0)::bigint AS cost_micros,
  count(*) FILTER (WHERE cache_hit)::bigint AS cache_hits
FROM llm_usage WHERE tenant_id = @tenant_id AND at >= @since GROUP BY feature ORDER BY feature;

-- name: InsertUsage :exec
INSERT INTO llm_usage (tenant_id, feature, provider, model, tokens_in, tokens_out, cost_micros, latency_ms, cache_hit, outcome)
VALUES (@tenant_id, @feature, @provider, @model, @tokens_in, @tokens_out, @cost_micros, @latency_ms, @cache_hit, @outcome);

-- name: GetCachedResponse :one
SELECT response FROM llm_cache WHERE key = @key AND tenant_id = @tenant_id AND expires_at > now();

-- name: PutCachedResponse :exec
INSERT INTO llm_cache (key, tenant_id, response, expires_at) VALUES (@key, @tenant_id, @response, @expires_at)
ON CONFLICT (key) DO UPDATE SET response = excluded.response, created_at = now(), expires_at = excluded.expires_at;

-- name: GetDocumentByRef :one
SELECT id, content_hash, embed_model FROM rag_documents d
LEFT JOIN LATERAL (SELECT embed_model FROM rag_chunks c WHERE c.document_id = d.id LIMIT 1) m ON true
WHERE d.tenant_id IS NOT DISTINCT FROM sqlc.narg(tenant_id)::uuid AND d.source_type = @source_type AND d.source_ref = @source_ref;

-- name: UpsertDocument :one
INSERT INTO rag_documents (tenant_id, source_type, source_ref, title, content_hash, metadata)
VALUES (sqlc.narg(tenant_id), @source_type, @source_ref, @title, @content_hash, @metadata)
ON CONFLICT (tenant_id, source_type, source_ref) DO UPDATE SET title = excluded.title,
  content_hash = excluded.content_hash, metadata = excluded.metadata, updated_at = now()
RETURNING *;

-- name: DeleteDocumentChunks :exec
DELETE FROM rag_chunks WHERE document_id = @document_id;

-- name: InsertChunk :exec
INSERT INTO rag_chunks (document_id, tenant_id, ordinal, heading_path, content, token_count, embedding, embed_model)
VALUES (@document_id, sqlc.narg(tenant_id), @ordinal, @heading_path, @content, @token_count, @embedding, @embed_model);

-- name: ListDocuments :many
SELECT d.id, d.tenant_id, d.source_type, d.source_ref, d.title, d.updated_at,
  count(c.id)::int AS chunks, count(c.embedding)::int AS embedded
FROM rag_documents d LEFT JOIN rag_chunks c ON c.document_id = d.id
WHERE d.source_type <> 'failure'
GROUP BY d.id ORDER BY d.tenant_id NULLS FIRST, d.source_type, d.title;

-- name: SetSearchParams :exec
-- Keeps recall up when filters prune HNSW candidates (pgvector ≥ 0.8).
SELECT set_config('hnsw.ef_search', '80', true), set_config('hnsw.iterative_scan', 'relaxed_order', true);

-- name: HybridSearch :many
-- Reciprocal Rank Fusion (k = 60) of the vector top 50 and the full-text top
-- 50. RLS limits both to global documents plus the caller's tenant. Full-text
-- terms are ORed (websearch_to_tsquery ANDs them, so a natural question would
-- match almost nothing); ts_rank_cd still ranks chunks with more terms first.
WITH vec AS (
  SELECT c.id, row_number() OVER (ORDER BY c.embedding <=> @embedding::vector) AS r
  FROM rag_chunks c JOIN rag_documents d ON d.id = c.document_id
  WHERE c.embedding IS NOT NULL AND (cardinality(@sources::text[]) = 0 OR d.source_type::text = ANY(@sources::text[]))
  ORDER BY c.embedding <=> @embedding::vector LIMIT 50),
fts AS (
  SELECT c.id, row_number() OVER (ORDER BY ts_rank_cd(c.tsv, w.tq) DESC) AS r
  FROM rag_chunks c JOIN rag_documents d ON d.id = c.document_id,
       (SELECT CAST(nullif(replace(CAST(websearch_to_tsquery('english', @query::text) AS text), ' & ', ' | '), '') AS tsquery) AS tq) w
  WHERE c.tsv @@ w.tq AND (cardinality(@sources::text[]) = 0 OR d.source_type::text = ANY(@sources::text[]))
  ORDER BY ts_rank_cd(c.tsv, w.tq) DESC LIMIT 50),
fused AS (
  SELECT u.id,
    coalesce(max(u.r) FILTER (WHERE u.m = 'v'), 0)::int AS vector_rank,
    coalesce(max(u.r) FILTER (WHERE u.m = 't'), 0)::int AS text_rank,
    sum(1.0 / (60 + u.r))::float8 AS rrf
  FROM (SELECT id, r, 'v' AS m FROM vec UNION ALL SELECT id, r, 't' AS m FROM fts) u
  GROUP BY u.id)
SELECT c.id, c.document_id, d.title, d.source_type::text AS source_type, d.source_ref, c.heading_path, c.content,
  f.vector_rank, f.text_rank, f.rrf
FROM fused f JOIN rag_chunks c ON c.id = f.id JOIN rag_documents d ON d.id = c.document_id
ORDER BY f.rrf DESC, c.id LIMIT @max_rows;

-- name: UpsertFingerprint :one
INSERT INTO failure_fingerprints (tenant_id, kind, queue_id, fingerprint, signature, sample_job_id)
VALUES (@tenant_id, @kind, @queue_id, @fingerprint, @signature, @sample_job_id)
-- A retried triage of the same job doesn't count twice.
ON CONFLICT (tenant_id, kind, fingerprint) DO UPDATE SET occurrences = failure_fingerprints.occurrences
    + CASE WHEN failure_fingerprints.sample_job_id = excluded.sample_job_id THEN 0 ELSE 1 END,
  last_seen_at = now(), sample_job_id = excluded.sample_job_id
RETURNING id, occurrences, (embedding IS NOT NULL)::bool AS embedded;

-- name: SetFingerprintEmbedding :exec
UPDATE failure_fingerprints SET embedding = @embedding WHERE tenant_id = @tenant_id AND id = @id;

-- name: ListFingerprints :many
SELECT f.id, f.kind, f.fingerprint, f.signature, f.sample_job_id, f.occurrences, f.first_seen_at, f.last_seen_at,
  q.name AS queue_name
FROM failure_fingerprints f JOIN queues q ON q.id = f.queue_id
WHERE f.tenant_id = @tenant_id ORDER BY f.last_seen_at DESC LIMIT @max_rows;

-- name: GetFingerprint :one
SELECT f.id, f.kind, f.fingerprint, f.signature, f.sample_job_id, f.occurrences, f.first_seen_at, f.last_seen_at,
  q.name AS queue_name
FROM failure_fingerprints f JOIN queues q ON q.id = f.queue_id
WHERE f.tenant_id = @tenant_id AND f.id = @id;

-- name: SimilarFingerprints :many
-- Nearest failure groups to @source_id by signature embedding.
SELECT f.id, f.kind, f.fingerprint, f.signature, f.sample_job_id, f.occurrences, f.first_seen_at, f.last_seen_at,
  q.name AS queue_name, (1 - (f.embedding <=> src.embedding))::float8 AS similarity
FROM failure_fingerprints f JOIN queues q ON q.id = f.queue_id,
     (SELECT s.embedding FROM failure_fingerprints s WHERE s.tenant_id = @tenant_id AND s.id = @source_id) src
WHERE f.tenant_id = @tenant_id AND f.id <> @source_id AND f.embedding IS NOT NULL AND src.embedding IS NOT NULL
ORDER BY f.embedding <=> src.embedding LIMIT @max_rows;

-- name: DailyTriageCounts :many
SELECT (date_trunc('day', created_at AT TIME ZONE 'UTC'))::date AS day, count(*)::bigint AS n
FROM job_triage WHERE tenant_id = @tenant_id AND fingerprint_id = @fingerprint_id AND created_at > now() - interval '14 days'
GROUP BY day ORDER BY day;

-- name: GetTriage :one
SELECT * FROM job_triage WHERE tenant_id = @tenant_id AND job_id = @job_id;

-- name: ReusableTriage :one
-- A triage for the same fingerprint from the last 24 h with net-positive
-- feedback is reused instead of calling the model again (architecture §7.6).
SELECT t.* FROM job_triage t
WHERE t.tenant_id = @tenant_id AND t.fingerprint_id = @fingerprint_id AND t.created_at > now() - interval '24 hours'
  AND (SELECT coalesce(sum(CASE WHEN f.helpful THEN 1 ELSE -1 END), 0) FROM triage_feedback f WHERE f.job_id = t.job_id) > 0
ORDER BY t.created_at DESC LIMIT 1;

-- name: LatestTriageForFingerprint :one
SELECT * FROM job_triage WHERE tenant_id = @tenant_id AND fingerprint_id = @fingerprint_id
ORDER BY created_at DESC LIMIT 1;

-- name: InsertTriage :exec
INSERT INTO job_triage (job_id, tenant_id, fingerprint_id, summary, suspected_cause, confidence, citations,
                        removed_citations, reused_from_job_id, model, tokens_in, tokens_out)
VALUES (@job_id, @tenant_id, @fingerprint_id, @summary, @suspected_cause, @confidence, @citations,
        @removed_citations, sqlc.narg(reused_from_job_id), sqlc.narg(model), sqlc.narg(tokens_in), sqlc.narg(tokens_out))
ON CONFLICT (job_id) DO NOTHING;

-- name: TriageVotes :one
SELECT count(*) FILTER (WHERE helpful)::int AS helpful, count(*) FILTER (WHERE NOT helpful)::int AS unhelpful,
  coalesce(bool_or(helpful) FILTER (WHERE user_id = @user_id), false)::bool AS mine,
  (count(*) FILTER (WHERE user_id = @user_id) > 0)::bool AS voted
FROM triage_feedback WHERE tenant_id = @tenant_id AND job_id = @job_id;

-- name: UpsertTriageFeedback :exec
INSERT INTO triage_feedback (job_id, tenant_id, user_id, helpful, comment)
VALUES (@job_id, @tenant_id, @user_id, @helpful, sqlc.narg(comment))
ON CONFLICT (job_id, user_id) DO UPDATE SET helpful = excluded.helpful, comment = excluded.comment, created_at = now();

-- name: InsertIncidentNote :one
INSERT INTO incident_notes (tenant_id, fingerprint_id, author_user_id, title, body, resolution)
VALUES (@tenant_id, sqlc.narg(fingerprint_id), @author_user_id, @title, @body, sqlc.narg(resolution))
RETURNING *;

-- name: NotesForFingerprints :many
SELECT * FROM incident_notes WHERE tenant_id = @tenant_id AND fingerprint_id = ANY(@ids::uuid[])
ORDER BY created_at DESC LIMIT 20;

-- name: CreateCopilotSession :one
INSERT INTO copilot_sessions (tenant_id, user_id) VALUES (@tenant_id, @user_id) RETURNING *;

-- name: GetCopilotSession :one
SELECT * FROM copilot_sessions WHERE tenant_id = @tenant_id AND id = @id AND user_id = @user_id;

-- name: ListCopilotSessions :many
SELECT s.id, s.created_at,
  coalesce((SELECT left(m.content, 80) FROM copilot_messages m WHERE m.session_id = s.id AND m.role = 'user'
            ORDER BY m.created_at LIMIT 1), '')::text AS title
FROM copilot_sessions s WHERE s.tenant_id = @tenant_id AND s.user_id = @user_id
ORDER BY s.created_at DESC LIMIT 50;

-- name: InsertCopilotMessage :one
INSERT INTO copilot_messages (session_id, tenant_id, role, content, citations, tool_calls, removed_citations, tokens_in, tokens_out)
VALUES (@session_id, @tenant_id, @role, @content, @citations, @tool_calls, @removed_citations, sqlc.narg(tokens_in), sqlc.narg(tokens_out))
RETURNING *;

-- name: ListCopilotMessages :many
SELECT * FROM copilot_messages WHERE tenant_id = @tenant_id AND session_id = @session_id ORDER BY created_at, id;
