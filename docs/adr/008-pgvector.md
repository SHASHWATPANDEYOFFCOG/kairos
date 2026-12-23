# ADR-008: pgvector instead of a dedicated vector database

Status: Accepted

## Context
The AI layer embeds runbook chunks, incident notes and failure signatures, and searches them per tenant.

## Decision
Store vectors in PostgreSQL with pgvector: an HNSW index with cosine distance on `rag_chunks.embedding` and `failure_fingerprints.embedding`, next to the rows they describe.

## Alternatives considered
- **Qdrant, Weaviate or Pinecone.** Better at hundreds of millions of vectors, but a second system to run, back up and keep consistent, and no transactional joins with tenants and RLS.

## Consequences
- Retrieval obeys the same RLS policies as everything else, and an ingest commits its document and chunks atomically.
- The corpus Kairos targets (runbooks, notes and failure groups per tenant) is far below the size where HNSW in Postgres struggles.
- Moving to a dedicated store later means replacing one package, `internal/ai/knowledge`.
