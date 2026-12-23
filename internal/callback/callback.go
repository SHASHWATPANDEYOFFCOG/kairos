// Package callback is the `http.request` job handler run by kairos-worker
// (architecture §6.8). The server never makes outbound HTTP calls for tenants. All
// egress happens here, through httpexec's SSRF-checked dialer, signed with the
// tenant's callback secret.
package callback

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/shashwatpandeyoffcog/kairos/internal/httpexec"
	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

// Kind is the reserved job kind this handler serves.
const Kind = "http.request"

// Handler executes http.request tasks.
type Handler struct {
	Client  *http.Client     // must come from httpexec.NewClient so the SSRF dialer is in place
	Secrets SecretSource     // nil sends unsigned callbacks
	Now     func() time.Time // for tests; defaults to time.Now
}

// SecretSource yields the signing secret to use now (nil or empty: unsigned).
type SecretSource interface {
	Current(ctx context.Context) ([]byte, error)
}

// Static is a fixed secret.
type Static []byte

// Current implements SecretSource.
func (s Static) Current(context.Context) ([]byte, error) { return s, nil }

// Cached refreshes the secret from Fetch at most once per TTL, so a rotation
// reaches every worker within TTL. If a refresh fails it keeps the last good secret.
type Cached struct {
	Fetch func(ctx context.Context) ([]byte, error)
	TTL   time.Duration

	mu      sync.Mutex
	secret  []byte
	fetched time.Time
}

// Current implements SecretSource.
func (c *Cached) Current(ctx context.Context) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.fetched.IsZero() && time.Since(c.fetched) < c.TTL {
		return c.secret, nil
	}
	s, err := c.Fetch(ctx)
	if err != nil {
		if c.fetched.IsZero() {
			return nil, err
		}
		return c.secret, nil
	}
	c.secret, c.fetched = s, time.Now()
	return s, nil
}

// New builds a handler with the default SSRF policy.
func New(secrets SecretSource, timeout time.Duration) *Handler {
	return &Handler{Client: httpexec.NewClient(httpexec.DefaultPolicy, timeout), Secrets: secrets}
}

// Result is stored as the job result. The response body is not kept: callback
// responses can hold anything, and results are shown in the UI.
type Result struct {
	Status     int   `json:"status"`
	Truncated  bool  `json:"truncated"`
	DurationMS int64 `json:"duration_ms"`
}

// Handle is a kairos.Handler.
func (h *Handler) Handle(ctx context.Context, t *kairos.Task) (any, error) {
	req, err := Decode(t.Payload)
	if err != nil {
		return nil, kairos.Permanent(err)
	}
	if req.Headers == nil {
		req.Headers = map[string]string{}
	}
	// A stable idempotency key lets the receiver dedupe at-least-once deliveries.
	if _, ok := req.Headers["Idempotency-Key"]; !ok {
		key := t.IdempotencyKey
		if key == "" {
			key = t.JobID
		}
		req.Headers["Idempotency-Key"] = key
	}
	now := time.Now
	if h.Now != nil {
		now = h.Now
	}
	var signer *httpexec.Signer
	if h.Secrets != nil {
		secret, err := h.Secrets.Current(ctx)
		if err != nil {
			return nil, fmt.Errorf("http.request: signing secret unavailable: %w", err) // retryable
		}
		if len(secret) > 0 {
			signer = httpexec.NewSigner(secret)
		}
	}
	start := time.Now()
	resp, err := httpexec.Do(ctx, h.Client, req, signer, now())
	res := Result{Status: resp.Status, Truncated: resp.Truncated, DurationMS: time.Since(start).Milliseconds()}
	if err != nil {
		if Retryable(resp.Status, err) {
			return nil, err
		}
		return nil, kairos.Permanent(err)
	}
	return res, nil
}

// Decode turns the job payload into an httpexec.Request. body may be a string
// (sent as-is) or any JSON value (sent as JSON).
func Decode(p map[string]any) (httpexec.Request, error) {
	var r httpexec.Request
	u, _ := p["url"].(string)
	if u == "" {
		return r, errors.New("http.request: payload.url is required")
	}
	r.URL = u
	r.Method, _ = p["method"].(string)
	switch m := r.Method; m {
	case "", http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return r, fmt.Errorf("http.request: method %q not allowed", m)
	}
	if hs, ok := p["headers"].(map[string]any); ok {
		r.Headers = make(map[string]string, len(hs))
		for k, v := range hs {
			s, ok := v.(string)
			if !ok {
				return r, fmt.Errorf("http.request: header %q must be a string", k)
			}
			r.Headers[k] = s
		}
	}
	switch b := p["body"].(type) {
	case nil:
	case string:
		r.Body = []byte(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			return r, fmt.Errorf("http.request: body: %w", err)
		}
		r.Body = raw
		if r.Headers == nil {
			r.Headers = map[string]string{}
		}
		if _, ok := r.Headers["Content-Type"]; !ok {
			r.Headers["Content-Type"] = "application/json"
		}
	}
	if es, ok := p["expected_status"].([]any); ok {
		for _, v := range es {
			n, ok := v.(float64)
			if !ok || n < 100 || n > 599 || n != float64(int(n)) {
				return r, fmt.Errorf("http.request: expected_status entries must be HTTP status codes, got %v", v)
			}
			r.ExpectedStatus = append(r.ExpectedStatus, int(n))
		}
	}
	if tm, ok := p["timeout_ms"].(float64); ok {
		if tm <= 0 || tm > 300_000 {
			return r, errors.New("http.request: timeout_ms must be in (0, 300000]")
		}
		r.TimeoutMS = int(tm)
	}
	return r, nil
}

// Retryable classifies a failed callback. SSRF blocks and malformed URLs are
// permanent (retrying cannot change the destination). 408, 429 and 5xx are
// transient. Other unexpected statuses mean the receiver rejected the request,
// so they are permanent. Transport errors (DNS, reset, timeout) are retried.
func Retryable(status int, err error) bool {
	switch {
	case errors.Is(err, httpexec.ErrBlocked):
		return false
	case errors.Is(err, httpexec.ErrUnexpectedStatus):
		return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
	case status != 0:
		return false
	default:
		return true
	}
}

// ParseSecret accepts the secret as hex (what RotateSigningSecret returns) or raw text.
func ParseSecret(s string) []byte {
	if s == "" {
		return nil
	}
	if b, err := hex.DecodeString(s); err == nil {
		return b
	}
	return []byte(s)
}
