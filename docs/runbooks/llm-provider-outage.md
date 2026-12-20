# LLM provider outage or AI budget exhausted

AI features (triage, Copilot, natural-language drafts) stop working or degrade. Scheduling must be unaffected.

## Symptoms
- Triage panels show no analysis; `_ai.triage` jobs retry with backoff or complete with outcome `skipped_budget`.
- The Copilot answers "AI is unavailable right now", or AI RPCs return `FAILED_PRECONDITION` with a budget reset date.
- `llm_usage` rows with `outcome` of `error`, `rate_limited` or `budget_exceeded`.

## Diagnosis
```sql
SELECT date_trunc('minute', at) AS minute, outcome, count(*)
FROM llm_usage WHERE at > now() - interval '1 hour' GROUP BY 1, 2 ORDER BY 1 DESC;

SELECT tenant_id, sum(tokens_in + tokens_out) AS tokens
FROM llm_usage WHERE at >= date_trunc('month', now()) GROUP BY 1 ORDER BY 2 DESC;
```
- `rate_limited` bursts mean provider 429s. The gateway retries with jitter and honours `retry-after`, and the `_ai` queue's rate limit should sit below the provider limit.
- Sustained `error` with no successes points to a provider outage or a revoked API key.
- `budget_exceeded` means the tenant hit `monthly_token_budget`. The budget check uses a cached aggregate refreshed every 30 s, so overshoot is bounded by about 30 s of traffic.

## Mitigation
- **Do nothing to the scheduler.** The core never depends on AI: jobs, cron and workflows keep running. Confirm by checking that schedule-to-start latency is normal.
- For an outage, wait. `_ai.*` jobs retry with backoff, and dead `_ai.triage` jobs are never themselves triaged (no recursion).
- For budget exhaustion, raise `monthly_token_budget` with `UpdateAISettings` (admin), or wait for the monthly reset.
- To switch AI off entirely, set `enabled = false` for the tenant; triage enqueueing stops in the same transaction that marks jobs dead.

## Prevention
- Set `_ai` queue `rate_limit_per_sec` from the provider's documented limits.
- Alert on the `llm_usage` error rate, and on tenants above 80% of their budget.
