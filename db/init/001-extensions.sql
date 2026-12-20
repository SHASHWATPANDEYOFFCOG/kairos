-- Runs once, on first start of an empty data volume (docker-entrypoint-initdb.d).
-- Proves the pgvector extension is installable in this image (Phase 0 gate).
CREATE EXTENSION IF NOT EXISTS vector;
