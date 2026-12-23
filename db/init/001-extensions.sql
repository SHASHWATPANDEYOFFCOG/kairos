-- Runs once, on first start of an empty data volume (docker-entrypoint-initdb.d).
-- Fails fast if the image cannot load pgvector.
CREATE EXTENSION IF NOT EXISTS vector;
