package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/docs"
	"github.com/shashwatpandeyoffcog/kairos/internal/ai/copilot"
	"github.com/shashwatpandeyoffcog/kairos/internal/ai/knowledge"
	"github.com/shashwatpandeyoffcog/kairos/internal/ai/llm"
	"github.com/shashwatpandeyoffcog/kairos/internal/ai/triage"
	"github.com/shashwatpandeyoffcog/kairos/internal/jobs"
	"github.com/shashwatpandeyoffcog/kairos/internal/rpc"
)

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// buildAI assembles the AI layer (architecture §7). Tenants opt in individually;
// with no provider configured every feature runs on the in-process local
// provider and nothing leaves the deployment.
//
//	AI_DISABLED=true          turn the layer off entirely
//	AI_PROVIDER=anthropic     use Claude (credentials: ANTHROPIC_API_KEY or `ant auth login`);
//	                          also implied by ANTHROPIC_API_KEY being set
//	AI_MODEL_FAST / _SMART    default claude-haiku-5-5 / claude-sonnet-5-5
//	VOYAGE_API_KEY            embed with Voyage (VOYAGE_MODEL, default voyage-3.5)
//	                          instead of the built-in hashing embedder
func buildAI(ctx context.Context, apiPool, schedPool *pgxpool.Pool, log *slog.Logger) *rpc.AIConfig {
	if os.Getenv("AI_DISABLED") == "true" {
		return nil
	}
	var emb llm.Embedder = llm.HashEmbedder{D: 1024}
	if key := os.Getenv("VOYAGE_API_KEY"); key != "" {
		emb = llm.Voyage{Key: key, Name: envOr("VOYAGE_MODEL", "voyage-3.5")}
	}
	local := &llm.Local{Responders: map[string]llm.Responder{
		"triage":  triage.LocalResponder,
		"copilot": copilot.LocalResponder,
	}}
	var external llm.Provider
	if os.Getenv("AI_PROVIDER") == "anthropic" || os.Getenv("ANTHROPIC_API_KEY") != "" {
		external = llm.NewAnthropic(envOr("AI_MODEL_FAST", "claude-haiku-5-5"), envOr("AI_MODEL_SMART", "claude-sonnet-5-5"))
	}
	gw := llm.NewGateway(apiPool, local, external, log)

	// Dead jobs enqueue triage in the same transaction that kills them.
	jobs.DeadHook = triage.Enqueue

	go func() {
		written, unchanged, err := knowledge.IngestCorpus(ctx, schedPool, emb, docs.Corpus)
		if err != nil {
			log.Warn("knowledge corpus ingest failed", "err", err)
			return
		}
		log.Info("knowledge corpus ready", "written", written, "unchanged", unchanged, "embed_model", emb.Model())
	}()
	provider := "local"
	if external != nil {
		provider = external.Name()
	}
	log.Info("AI layer enabled", "external_provider", provider, "embed_model", emb.Model())
	return &rpc.AIConfig{Gateway: gw, Embedder: emb, External: external != nil}
}
