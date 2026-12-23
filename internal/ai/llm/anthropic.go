package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Anthropic calls Claude through the official Go SDK. The SDK retries 429,
// 5xx and overloaded (529) responses with backoff and honours retry-after,
// so the gateway adds no second retry loop on top of it.
type Anthropic struct {
	client anthropic.Client
	fast   string
	smart  string
}

// NewAnthropic builds the provider. The SDK resolves credentials itself
// (ANTHROPIC_API_KEY or an `ant auth login` profile).
func NewAnthropic(fastModel, smartModel string, opts ...option.RequestOption) *Anthropic {
	opts = append([]option.RequestOption{option.WithMaxRetries(3), option.WithRequestTimeout(60 * time.Second)}, opts...)
	return &Anthropic{client: anthropic.NewClient(opts...), fast: fastModel, smart: smartModel}
}

func (a *Anthropic) Name() string   { return "anthropic" }
func (a *Anthropic) External() bool { return true }
func (a *Anthropic) Model(t Tier) string {
	if t == Smart {
		return a.smart
	}
	return a.fast
}

// fallbackModels can re-serve a policy decline on another model inside the
// same call (server-side fallbacks, "default" routing by refusal category).
var fallbackModels = map[string]bool{"claude-sonnet-5-5": true, "claude-opus-5-5": true}

func (a *Anthropic) Complete(ctx context.Context, model string, req Request) (Response, error) {
	params := anthropic.BetaMessageNewParams{
		Model:     model,
		MaxTokens: int64(maxTokens(req.MaxTokens)),
		Messages:  toSDKMessages(req.Messages),
	}
	if req.System != "" {
		params.System = []anthropic.BetaTextBlockParam{{Text: req.System}}
	}
	for _, t := range req.Tools {
		tp := anthropic.BetaToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.BetaToolInputSchemaParam{Properties: t.Properties, Required: t.Required},
		}
		if t.Strict {
			tp.Strict = anthropic.Bool(true)
			tp.InputSchema.ExtraFields = map[string]any{"additionalProperties": false}
		}
		params.Tools = append(params.Tools, anthropic.BetaToolUnionParam{OfTool: &tp})
	}
	if fallbackModels[model] {
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}
	msg, err := a.client.Beta.Messages.New(ctx, params)
	if err != nil {
		return Response{}, err
	}
	out := Response{StopReason: string(msg.StopReason), Model: string(msg.Model),
		Usage: Usage{In: msg.Usage.InputTokens + msg.Usage.CacheReadInputTokens + msg.Usage.CacheCreationInputTokens, Out: msg.Usage.OutputTokens}}
	if out.StopReason == "refusal" {
		return out, ErrRefused
	}
	for _, b := range msg.Content {
		switch v := b.AsAny().(type) {
		case anthropic.BetaTextBlock:
			out.Content = append(out.Content, Block{Type: "text", Text: v.Text})
		case anthropic.BetaToolUseBlock:
			out.Content = append(out.Content, Block{Type: "tool_use", ID: v.ID, Name: v.Name, Input: json.RawMessage(v.JSON.Input.Raw())})
		case anthropic.BetaThinkingBlock:
			out.Content = append(out.Content, Block{Type: "thinking", Text: v.Thinking, Signature: v.Signature})
		case anthropic.BetaRedactedThinkingBlock:
			out.Content = append(out.Content, Block{Type: "redacted_thinking", Data: v.Data})
		}
	}
	return out, nil
}

func maxTokens(n int) int {
	if n <= 0 {
		return 4096
	}
	return n
}

func toSDKMessages(ms []Message) []anthropic.BetaMessageParam {
	out := make([]anthropic.BetaMessageParam, 0, len(ms))
	for _, m := range ms {
		var blocks []anthropic.BetaContentBlockParamUnion
		for _, b := range m.Content {
			switch b.Type {
			case "text":
				blocks = append(blocks, anthropic.NewBetaTextBlock(b.Text))
			case "tool_result":
				blocks = append(blocks, anthropic.NewBetaToolResultBlock(b.ToolUseID, b.Content, b.IsError))
			case "tool_use":
				var input any = map[string]any{}
				if len(b.Input) > 0 {
					_ = json.Unmarshal(b.Input, &input)
				}
				blocks = append(blocks, anthropic.BetaContentBlockParamUnion{OfToolUse: &anthropic.BetaToolUseBlockParam{ID: b.ID, Name: b.Name, Input: input}})
			case "thinking":
				blocks = append(blocks, anthropic.BetaContentBlockParamUnion{OfThinking: &anthropic.BetaThinkingBlockParam{Thinking: b.Text, Signature: b.Signature}})
			case "redacted_thinking":
				blocks = append(blocks, anthropic.BetaContentBlockParamUnion{OfRedactedThinking: &anthropic.BetaRedactedThinkingBlockParam{Data: b.Data}})
			default:
				panic(fmt.Sprintf("llm: unknown block type %q", b.Type))
			}
		}
		if m.Role == "assistant" {
			out = append(out, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{Content: blocks}})
		} else {
			out = append(out, anthropic.NewBetaUserMessage(blocks...))
		}
	}
	return out
}
