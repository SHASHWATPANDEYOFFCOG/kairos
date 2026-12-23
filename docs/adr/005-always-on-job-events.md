# ADR-005: Always-on job events

Status: Accepted

## Context
Operators need a timeline of every job: who moved it, from which state, on which node and epoch. The chaos invariants need the same facts to be checkable after the fact, and the AI layer needs them as evidence.

## Decision
Every state transition writes a `job_events` row (from, to, actor, node, epoch, worker) in the same transaction as the transition. Ownership changes write `cluster_events`. Writing an event is not optional and cannot be switched off.

## Alternatives considered
- **Application logs.** Not transactional; a crash between the state change and the log line loses the record.
- **Events only in test builds.** Cheaper, but then production has no timeline and the invariants have nothing to check.

## Consequences
- The timeline on the job page can never disagree with the job row.
- Chaos invariant 4 is plain SQL over `job_events`, and the timeline gives operators and the AI layer the same facts.
- Writes cost one extra insert per transition. Terminal events can be archived with their jobs.
