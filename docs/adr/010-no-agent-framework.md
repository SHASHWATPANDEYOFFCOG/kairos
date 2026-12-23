# ADR-010: No agent framework

Status: Accepted

## Context
The Copilot is a tool-use loop: ask the model, run the tools it calls, feed back the results, repeat. Agent frameworks package this loop together with memory, planners and integrations.

## Decision
The loop is written directly in `internal/ai/copilot` (under 300 lines): at most 8 steps, a 30 s deadline, strict tool schemas, results wrapped as untrusted data, and citation validation before anything is returned. Providers sit behind a small interface in `internal/ai/llm`.

## Alternatives considered
- **A framework.** Faster to start, but it hides prompts, retries and tool dispatch, which are exactly the parts that need to be audited for prompt injection and cost.

## Consequences
- Every prompt, tool definition and limit is visible in the code and covered by tests.
- The same loop runs against the hosted provider and the local provider, so integration tests exercise it without network access.
- New capabilities (streaming, more tools) are added by hand.
