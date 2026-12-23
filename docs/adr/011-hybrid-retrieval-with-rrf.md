# ADR-011: Hybrid retrieval fused with Reciprocal Rank Fusion

Status: Accepted

## Context
Operators search with error codes, function names and natural-language questions. Embeddings are good at paraphrase and weak at exact tokens such as `SQLSTATE 40001`; full-text search is the opposite.

## Decision
Every search runs both: the vector top 50 (cosine distance over HNSW) and the full-text top 50 (`ts_rank_cd`, with the query's terms ORed so a natural question still matches). The two lists are fused with Reciprocal Rank Fusion, `score = Σ 1 / (60 + rank)`, in a single SQL statement. Search results expose both ranks so that relevance can be debugged.

## Alternatives considered
- **Vector only.** Misses exact identifiers.
- **Weighted score blending.** Needs the two score scales normalised, and the weights drift whenever the model or corpus changes.
- **A cross-encoder re-ranker.** Better ordering, but another model call on every search.

## Consequences
- No tuning: RRF needs only ranks.
- Panels that explain a failure keep one chunk per document. With the hashing embedder they also require shared words, because its nearest neighbours carry no meaning without them.
