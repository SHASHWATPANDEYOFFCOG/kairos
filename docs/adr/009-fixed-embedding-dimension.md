# ADR-009: One fixed embedding dimension

Status: Accepted

## Context
An HNSW index covers one vector dimension. Embedding models differ: Voyage models can emit 1024 dimensions, while the offline hashing embedder can be any size.

## Decision
All embeddings are 1024-dimensional. Voyage is called with `output_dimension = 1024`, and the hashing embedder produces 1024 buckets. A document's content hash includes the embedding model's name, so switching models re-embeds every document at the next ingest.

## Alternatives considered
- **A column per model.** Allows gradual migration, but doubles storage and complicates every query.
- **Variable dimensions per row.** Rules out a single index.

## Consequences
- Changing the embedding model re-embeds the corpus automatically. Failure-signature embeddings are computed once per group; after a model change, reset them with `UPDATE failure_fingerprints SET embedding = NULL` and they are recomputed at the next triage.
- A model that cannot produce 1024 dimensions needs a migration that changes the column type and rebuilds the index.
