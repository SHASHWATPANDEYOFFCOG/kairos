package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Voyage embeds with Voyage AI's embeddings endpoint (1024 dimensions for
// voyage-3.5, matching the vector(1024) columns). Used when VOYAGE_API_KEY
// is set; otherwise the deterministic HashEmbedder is used.
type Voyage struct {
	Key    string
	Name   string // e.g. voyage-3.5
	Client *http.Client
}

func (v Voyage) Model() string { return v.Name }
func (v Voyage) Dim() int      { return 1024 }

func (v Voyage) Embed(ctx context.Context, texts []string, query bool) ([][]float32, error) {
	kind := "document"
	if query {
		kind = "query"
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += 64 { // batches of 64 (architecture §7.3)
		batch := texts[start:min(start+64, len(texts))]
		body, _ := json.Marshal(map[string]any{"input": batch, "model": v.Name, "input_type": kind, "output_dimension": 1024})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.voyageai.com/v1/embeddings", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+v.Key)
		req.Header.Set("Content-Type", "application/json")
		c := v.Client
		if c == nil {
			c = &http.Client{Timeout: 30 * time.Second}
		}
		resp, err := c.Do(req)
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("voyage embeddings: HTTP %d", resp.StatusCode)
		}
		var parsed struct {
			Data []struct {
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, err
		}
		if len(parsed.Data) != len(batch) {
			return nil, fmt.Errorf("voyage embeddings: got %d vectors for %d inputs", len(parsed.Data), len(batch))
		}
		for _, d := range parsed.Data {
			out = append(out, d.Embedding)
		}
	}
	return out, nil
}
