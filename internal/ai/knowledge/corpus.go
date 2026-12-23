package knowledge

import (
	"context"
	"io/fs"
	"path"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/ai/llm"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

// CorpusDocs lists the global documents in fsys (runbooks/*.md, adr/*.md).
func CorpusDocs(fsys fs.FS) ([]Doc, error) {
	var out []Doc
	for dir, src := range map[string]q.RagSource{"runbooks": q.RagSourceRunbook, "adr": q.RagSourceAdr} {
		names, err := fs.Glob(fsys, dir+"/*.md")
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			b, err := fs.ReadFile(fsys, n)
			if err != nil {
				return nil, err
			}
			out = append(out, Doc{Source: src, Ref: n, Title: titleOf(string(b), n), Markdown: string(b)})
		}
	}
	return out, nil
}

// titleOf returns the first "# " heading, else the file name.
func titleOf(md, name string) string {
	for line := range strings.Lines(md) {
		if t, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok {
			return strings.TrimSpace(t)
		}
	}
	return strings.TrimSuffix(path.Base(name), ".md")
}

// IngestCorpus writes the global corpus with the scheduler pool (BYPASSRLS:
// global rows have tenant_id NULL, which kairos_api may read but not write).
// Unchanged documents are skipped, so restarts are cheap.
func IngestCorpus(ctx context.Context, schedPool *pgxpool.Pool, emb llm.Embedder, fsys fs.FS) (written, unchanged int, err error) {
	docs, err := CorpusDocs(fsys)
	if err != nil {
		return 0, 0, err
	}
	for _, d := range docs {
		err := tenancy.Tx(ctx, schedPool, tenancy.Scope{}, func(qs *q.Queries) error {
			_, same, err := Ingest(ctx, qs, emb, d)
			if same {
				unchanged++
			} else if err == nil {
				written++
			}
			return err
		})
		if err != nil {
			return written, unchanged, err
		}
	}
	return written, unchanged, nil
}
