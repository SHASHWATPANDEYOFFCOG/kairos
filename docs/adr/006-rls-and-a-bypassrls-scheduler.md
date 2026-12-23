# ADR-006: Row-level security on request paths, a BYPASSRLS role for the scheduler

Status: Accepted

## Context
Kairos is multi-tenant. A single forgotten `WHERE tenant_id = …` in a handler would leak another tenant's jobs. The scheduler loops, however, work across tenants by nature.

## Decision
- Request paths connect as `kairos_api`, with RLS enforced on every tenant table. Each request transaction calls `set_config('app.tenant_id', $1, true)`. The `true` makes it transaction-local, so a pooled connection cannot carry one tenant into the next request. The tenant comes only from the verified credential.
- Partition-owned loops connect as `kairos_scheduler`, which has `BYPASSRLS` and whose writes are all fenced.
- Lookups needed before a tenant is known (API keys, refresh sessions) go through narrow `SECURITY DEFINER` functions.
- Handlers still filter by tenant; RLS is the second wall.

## Alternatives considered
- **Filtering in application code only.** One bug away from a leak.
- **A schema or database per tenant.** Strong isolation, but migrations, pools and cross-tenant scheduling get much harder.

## Consequences
- An integration test runs an unfiltered query as `kairos_api` and proves it returns zero foreign rows.
- The Copilot's tools and retrieval run as `kairos_api`, so the AI layer inherits the same isolation.
- Code that uses the scheduler pool must be reviewed with care, since RLS does not protect it.
