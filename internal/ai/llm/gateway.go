package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/ai/redact"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

// Price is USD per million tokens, which equals micro-dollars per token.
type Price struct{ In, Out float64 }

// DefaultPrices are first-party API list prices (checked 2026-12).
var DefaultPrices = map[string]Price{
	"claude-haiku-5-5":  {In: 0.10, Out: 0.50},
	"claude-sonnet-5-5": {In: 2.00, Out: 10.00},
	"claude-opus-5-5":   {In: 4.00, Out: 20.00},
}

// Settings is a tenant's AI configuration.
type Settings struct {
	Enabled          bool
	ExternalAllowed  bool
	MonthlyBudget    int64
	SendPayloadField []string
}

// Gateway is the only path from features to providers.
type Gateway struct {
	pool     *pgxpool.Pool // kairos_api: usage, cache and settings under RLS
	local    Provider
	external Provider // nil when no external provider is configured
	prices   map[string]Price
	log      *slog.Logger
	timeout  time.Duration

	mu       sync.Mutex
	settings map[uuid.UUID]cached[Settings]
	used     map[uuid.UUID]cached[int64]
	breakers map[string]*breaker
	now      func() time.Time
}

type cached[T any] struct {
	v  T
	at time.Time
}

// refresh bounds staleness of settings and the budget aggregate. Budget
// overshoot is therefore at most one refresh interval of traffic per node.
const refresh = 30 * time.Second

// NewGateway wires providers. local must be non-nil; external may be nil.
func NewGateway(pool *pgxpool.Pool, local, external Provider, log *slog.Logger) *Gateway {
	return &Gateway{pool: pool, local: local, external: external, prices: DefaultPrices, log: log,
		timeout: 45 * time.Second, settings: map[uuid.UUID]cached[Settings]{}, used: map[uuid.UUID]cached[int64]{},
		breakers: map[string]*breaker{}, now: time.Now}
}

// Settings returns the tenant's AI settings (cached for 30 s).
func (g *Gateway) Settings(ctx context.Context, tenant uuid.UUID) (Settings, error) {
	g.mu.Lock()
	c, ok := g.settings[tenant]
	g.mu.Unlock()
	if ok && g.now().Sub(c.at) < refresh {
		return c.v, nil
	}
	var s Settings
	err := tenancy.Tx(ctx, g.pool, tenancy.Scope{Tenant: &tenant}, func(qs *q.Queries) error {
		row, err := qs.GetAiSettings(ctx, tenant)
		if errors.Is(err, pgx.ErrNoRows) {
			s = Settings{MonthlyBudget: 2_000_000}
			return nil
		}
		s = Settings{Enabled: row.Enabled, ExternalAllowed: row.ExternalProviderAllowed, MonthlyBudget: row.MonthlyTokenBudget,
			SendPayloadField: row.SendPayloadFields}
		return err
	})
	if err != nil {
		return Settings{}, err
	}
	g.mu.Lock()
	g.settings[tenant] = cached[Settings]{s, g.now()}
	g.mu.Unlock()
	return s, nil
}

// Invalidate drops cached settings after an update on this node.
func (g *Gateway) Invalidate(tenant uuid.UUID) {
	g.mu.Lock()
	delete(g.settings, tenant)
	g.mu.Unlock()
}

// ProviderFor returns the provider a tenant's calls use.
func (g *Gateway) ProviderFor(s Settings) Provider {
	if s.ExternalAllowed && g.external != nil {
		return g.external
	}
	return g.local
}

// Used returns tokens used this month (cached for 30 s).
func (g *Gateway) Used(ctx context.Context, tenant uuid.UUID) (int64, error) {
	g.mu.Lock()
	c, ok := g.used[tenant]
	g.mu.Unlock()
	if ok && g.now().Sub(c.at) < refresh {
		return c.v, nil
	}
	var n int64
	err := tenancy.Tx(ctx, g.pool, tenancy.Scope{Tenant: &tenant}, func(qs *q.Queries) error {
		var err error
		n, err = qs.MonthlyTokens(ctx, q.MonthlyTokensParams{TenantID: tenant, Since: MonthStart(g.now())})
		return err
	})
	if err != nil {
		return 0, err
	}
	g.mu.Lock()
	g.used[tenant] = cached[int64]{n, g.now()}
	g.mu.Unlock()
	return n, nil
}

func (g *Gateway) addUsed(tenant uuid.UUID, n int64) {
	g.mu.Lock()
	if c, ok := g.used[tenant]; ok {
		c.v += n
		g.used[tenant] = c
	}
	g.mu.Unlock()
}

// Complete runs one call through the middleware chain.
func (g *Gateway) Complete(ctx context.Context, tenant uuid.UUID, req Request) (Response, error) {
	s, err := g.Settings(ctx, tenant)
	if err != nil {
		return Response{}, err
	}
	if !s.Enabled {
		return Response{}, ErrDisabled
	}
	used, err := g.Used(ctx, tenant)
	if err != nil {
		return Response{}, err
	}
	if used >= s.MonthlyBudget {
		start := MonthStart(g.now())
		return Response{}, &BudgetError{ResetsAt: start.AddDate(0, 1, 0)}
	}
	p := g.ProviderFor(s)
	model := p.Model(req.Tier)
	req = Redact(req)

	var key string
	if req.Cacheable {
		key = cacheKey(tenant, p.Name(), model, req)
		if resp, ok := g.cacheGet(ctx, tenant, key); ok {
			resp.CacheHit = true
			g.record(ctx, tenant, req.Feature, p.Name(), model, Usage{}, 0, true, "ok")
			return resp, nil
		}
	}

	br := g.breaker(p.Name())
	if !br.allow(g.now()) {
		g.record(ctx, tenant, req.Feature, p.Name(), model, Usage{}, 0, false, "circuit_open")
		return Response{}, ErrUnavailable
	}
	cctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	start := g.now()
	resp, err := p.Complete(cctx, model, req)
	latency := g.now().Sub(start)
	switch {
	case errors.Is(err, ErrRefused):
		br.success()
		g.record(ctx, tenant, req.Feature, p.Name(), model, resp.Usage, latency, false, "refused")
		return Response{}, err
	case err != nil:
		br.failure(g.now())
		g.record(ctx, tenant, req.Feature, p.Name(), model, resp.Usage, latency, false, "error")
		g.log.WarnContext(ctx, "llm call failed", "feature", req.Feature, "provider", p.Name(), "err", err)
		return Response{}, ErrUnavailable
	}
	br.success()
	g.record(ctx, tenant, req.Feature, p.Name(), model, resp.Usage, latency, false, "ok")
	if req.Cacheable {
		g.cachePut(ctx, tenant, key, resp)
	}
	return resp, nil
}

// Redact scrubs secrets and personal data from every text the request sends.
func Redact(req Request) Request {
	out := req
	out.System, _ = redact.Text(req.System)
	out.Messages = make([]Message, len(req.Messages))
	for i, m := range req.Messages {
		nm := Message{Role: m.Role, Content: make([]Block, len(m.Content))}
		for j, b := range m.Content {
			nb := b
			if b.Type == "text" {
				nb.Text, _ = redact.Text(b.Text)
			}
			if b.Type == "tool_result" {
				nb.Content, _ = redact.Text(b.Content)
			}
			nm.Content[j] = nb
		}
		out.Messages[i] = nm
	}
	return out
}

func cacheKey(tenant uuid.UUID, provider, model string, req Request) string {
	b, _ := json.Marshal(struct {
		T, P, M string
		R       Request
	}{tenant.String(), provider, model, req})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (g *Gateway) cacheGet(ctx context.Context, tenant uuid.UUID, key string) (Response, bool) {
	var resp Response
	err := tenancy.Tx(ctx, g.pool, tenancy.Scope{Tenant: &tenant}, func(qs *q.Queries) error {
		raw, err := qs.GetCachedResponse(ctx, q.GetCachedResponseParams{Key: key, TenantID: tenant})
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, &resp)
	})
	return resp, err == nil
}

func (g *Gateway) cachePut(ctx context.Context, tenant uuid.UUID, key string, resp Response) {
	raw, err := json.Marshal(resp)
	if err != nil {
		return
	}
	err = tenancy.Tx(ctx, g.pool, tenancy.Scope{Tenant: &tenant}, func(qs *q.Queries) error {
		return qs.PutCachedResponse(ctx, q.PutCachedResponseParams{Key: key, TenantID: tenant, Response: raw,
			ExpiresAt: g.now().Add(7 * 24 * time.Hour)})
	})
	if err != nil {
		g.log.WarnContext(ctx, "llm cache write failed", "err", err)
	}
}

// record writes the llm_usage row: metadata only, never prompt or output text.
func (g *Gateway) record(ctx context.Context, tenant uuid.UUID, feature, provider, model string, u Usage, latency time.Duration, hit bool, outcome string) {
	p := g.prices[model]
	cost := int64(float64(u.In)*p.In + float64(u.Out)*p.Out)
	err := tenancy.Tx(ctx, g.pool, tenancy.Scope{Tenant: &tenant}, func(qs *q.Queries) error {
		return qs.InsertUsage(ctx, q.InsertUsageParams{TenantID: tenant, Feature: feature, Provider: provider, Model: model,
			TokensIn: int32(u.In), TokensOut: int32(u.Out), CostMicros: cost, LatencyMs: int32(latency.Milliseconds()),
			CacheHit: hit, Outcome: outcome})
	})
	if err != nil {
		g.log.WarnContext(ctx, "llm usage write failed", "err", err)
		return
	}
	g.addUsed(tenant, u.In+u.Out)
}

// breaker opens after 5 consecutive failures and half-opens after 30 s.
type breaker struct {
	mu        sync.Mutex
	failures  int
	openUntil time.Time
}

func (g *Gateway) breaker(name string) *breaker {
	g.mu.Lock()
	defer g.mu.Unlock()
	b, ok := g.breakers[name]
	if !ok {
		b = &breaker{}
		g.breakers[name] = b
	}
	return b
}

func (b *breaker) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !now.Before(b.openUntil)
}

func (b *breaker) success() {
	b.mu.Lock()
	b.failures = 0
	b.mu.Unlock()
}

func (b *breaker) failure(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	if b.failures >= 5 {
		b.openUntil = now.Add(30 * time.Second)
		b.failures = 0
	}
}
