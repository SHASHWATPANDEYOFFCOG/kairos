// Package knowledge ingests Markdown into the RAG store and runs hybrid
// (vector + full-text, fused with RRF) retrieval over it (architecture §7.3, §7.4).
//
// Callers own the transaction: tenant documents are written as kairos_api
// under RLS, the global corpus as kairos_scheduler at startup.
package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"

	"github.com/shashwatpandeyoffcog/kairos/internal/ai/chunk"
	"github.com/shashwatpandeyoffcog/kairos/internal/ai/llm"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
)

// MaxDocumentBytes bounds one uploaded document.
const MaxDocumentBytes = 200 << 10

// Doc is one document to ingest.
type Doc struct {
	Tenant   *uuid.UUID // nil = global corpus
	Source   q.RagSource
	Ref      string
	Title    string
	Markdown string
}

// Hash identifies content plus the embedding model, so switching models
// re-embeds everything while unchanged documents are skipped.
func Hash(d Doc, embedModel string) string {
	h := sha256.New()
	for _, s := range []string{d.Title, d.Markdown, embedModel} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Ingest chunks, embeds and stores d. It reports unchanged=true (and writes
// nothing) when the stored content hash already matches.
func Ingest(ctx context.Context, qs *q.Queries, emb llm.Embedder, d Doc) (q.RagDocument, bool, error) {
	if len(d.Markdown) > MaxDocumentBytes {
		return q.RagDocument{}, false, fmt.Errorf("document exceeds %d KB", MaxDocumentBytes>>10)
	}
	hash := Hash(d, emb.Model())
	prev, err := qs.GetDocumentByRef(ctx, q.GetDocumentByRefParams{TenantID: d.Tenant, SourceType: d.Source, SourceRef: d.Ref})
	switch {
	case err == nil && prev.ContentHash == hash:
		return q.RagDocument{ID: prev.ID, TenantID: d.Tenant, SourceType: d.Source, SourceRef: d.Ref, Title: d.Title, ContentHash: hash}, true, nil
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return q.RagDocument{}, false, err
	}
	chunks, err := chunk.Split(d.Markdown, chunk.Options{MaxTokens: 400, Overlap: 60})
	if err != nil {
		return q.RagDocument{}, false, err
	}
	texts := make([]string, len(chunks))
	for i, c := range chunks {
		texts[i] = d.Title + "\n" + c.HeadingPath + "\n" + c.Content
	}
	vecs, err := emb.Embed(ctx, texts, false)
	if err != nil {
		return q.RagDocument{}, false, fmt.Errorf("embed: %w", err)
	}
	doc, err := qs.UpsertDocument(ctx, q.UpsertDocumentParams{TenantID: d.Tenant, SourceType: d.Source, SourceRef: d.Ref,
		Title: d.Title, ContentHash: hash, Metadata: []byte("{}")})
	if err != nil {
		return q.RagDocument{}, false, err
	}
	if err := qs.DeleteDocumentChunks(ctx, doc.ID); err != nil {
		return q.RagDocument{}, false, err
	}
	model := emb.Model()
	for i, c := range chunks {
		err := qs.InsertChunk(ctx, q.InsertChunkParams{DocumentID: doc.ID, TenantID: d.Tenant, Ordinal: int32(c.Ordinal),
			HeadingPath: c.HeadingPath, Content: c.Content, TokenCount: int32(c.TokenCount),
			Embedding: pgvector.NewVector(vecs[i]), EmbedModel: &model})
		if err != nil {
			return q.RagDocument{}, false, err
		}
	}
	return doc, false, nil
}

// Hit is one retrieval result.
type Hit = q.HybridSearchRow

// Search embeds the query and runs hybrid retrieval. RLS confines results to
// the global corpus plus the caller's tenant.
func Search(ctx context.Context, qs *q.Queries, emb llm.Embedder, query string, sources []string, limit int) ([]Hit, error) {
	if limit <= 0 {
		limit = 8
	}
	limit = min(limit, 50)
	vecs, err := emb.Embed(ctx, []string{query}, true)
	if err != nil {
		return nil, fmt.Errorf("embed query: %w", err)
	}
	if err := qs.SetSearchParams(ctx); err != nil {
		return nil, err
	}
	if sources == nil {
		sources = []string{}
	}
	return qs.HybridSearch(ctx, q.HybridSearchParams{MaxRows: int32(limit), Embedding: pgvector.NewVector(vecs[0]),
		Sources: sources, Query: query})
}

// Related is Search for "what might explain this?" panels: it returns at most
// one chunk per document and drops hits that are only near in vector space
// when the embedder is the lexical hash embedder (whose nearest neighbours
// are noise once no words are shared).
func Related(ctx context.Context, qs *q.Queries, emb llm.Embedder, query string, sources []string, limit int) ([]Hit, error) {
	hits, err := Search(ctx, qs, emb, query, sources, limit*4)
	if err != nil {
		return nil, err
	}
	lexical := strings.HasPrefix(emb.Model(), "kairos-hash")
	want := map[string]bool{}
	for _, t := range llm.Tokens(query) {
		want[t] = true
	}
	seen := map[uuid.UUID]bool{}
	var out []Hit
	for _, h := range hits {
		if seen[h.DocumentID] {
			continue
		}
		if h.TextRank == 0 && lexical && overlap(want, h.Title+" "+h.Content) < 2 {
			continue
		}
		seen[h.DocumentID] = true
		out = append(out, h)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func overlap(want map[string]bool, text string) int {
	got := map[string]bool{}
	for _, t := range llm.Tokens(text) {
		if want[t] {
			got[t] = true
		}
	}
	return len(got)
}
