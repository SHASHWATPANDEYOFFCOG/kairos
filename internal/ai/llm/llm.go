// Package llm is the LLM gateway (architecture §7.9). Features talk to a Gateway,
// never to a provider directly. The gateway applies, in order: the tenant
// gate, the monthly token budget, redaction, the response cache, the circuit
// breaker and timeout, then records an llm_usage row (metadata only, never
// prompts). Providers implement a small provider-neutral message model.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Block is one content block: text, a tool call, or a tool result.
type Block struct {
	Type      string          `json:"type"` // text | tool_use | tool_result
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`   // tool_use id
	Name      string          `json:"name,omitempty"` // tool name
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"` // tool_result body
	IsError   bool            `json:"is_error,omitempty"`
	// Provider reasoning blocks, passed back unchanged in tool loops.
	Signature string `json:"signature,omitempty"`
	Data      string `json:"data,omitempty"`
}

// Message is one turn.
type Message struct {
	Role    string  `json:"role"` // user | assistant
	Content []Block `json:"content"`
}

// Text is a user or assistant message holding one text block.
func Text(role, text string) Message {
	return Message{Role: role, Content: []Block{{Type: "text", Text: text}}}
}

// Tool is a client tool the model may call. Strict tools get schema-valid
// arguments from the provider (all properties listed in Required).
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Properties  map[string]any `json:"properties"`
	Required    []string       `json:"required"`
	Strict      bool           `json:"strict"`
}

// Tier picks the model class; the deployment maps tiers to concrete models.
type Tier string

const (
	Fast  Tier = "fast"  // triage, NL→cron
	Smart Tier = "smart" // Copilot
)

// Request is one completion call.
type Request struct {
	Feature   string // triage | copilot | nl_cron
	Tier      Tier
	System    string
	Messages  []Message
	Tools     []Tool
	MaxTokens int
	// Cacheable marks deterministic calls (same input ⇒ reusable output).
	Cacheable bool
}

// Usage counts provider tokens.
type Usage struct {
	In  int64 `json:"in"`
	Out int64 `json:"out"`
}

// Response is the provider's answer.
type Response struct {
	Content    []Block `json:"content"`
	StopReason string  `json:"stop_reason"` // end_turn | tool_use | max_tokens | refusal
	Usage      Usage   `json:"usage"`
	Model      string  `json:"model"`
	CacheHit   bool    `json:"-"`
}

// TextOut joins the response's text blocks.
func (r Response) TextOut() string {
	var b strings.Builder
	for _, c := range r.Content {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

// ToolUses returns the tool calls in the response.
func (r Response) ToolUses() []Block {
	var out []Block
	for _, c := range r.Content {
		if c.Type == "tool_use" {
			out = append(out, c)
		}
	}
	return out
}

// Provider is a completion backend.
type Provider interface {
	Name() string
	// External reports whether calls leave the deployment (tenant opt-in needed).
	External() bool
	Model(t Tier) string
	Complete(ctx context.Context, model string, req Request) (Response, error)
}

// Embedder turns text into unit vectors of Dim() dimensions.
type Embedder interface {
	Model() string
	Dim() int
	// Embed embeds documents (query=false) or a search query (query=true).
	Embed(ctx context.Context, texts []string, query bool) ([][]float32, error)
}

var (
	// ErrDisabled: the tenant has not enabled AI features.
	ErrDisabled = errors.New("AI features are disabled for this tenant")
	// ErrUnavailable: the provider's circuit breaker is open.
	ErrUnavailable = errors.New("AI provider unavailable")
	// ErrRefused: the provider declined the request.
	ErrRefused = errors.New("the model declined this request")
)

// BudgetError reports an exhausted monthly token budget.
type BudgetError struct{ ResetsAt time.Time }

func (e *BudgetError) Error() string {
	return "monthly AI token budget exhausted; resets " + e.ResetsAt.Format(time.RFC3339)
}

// MonthStart returns the first instant of t's calendar month in UTC.
func MonthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}
