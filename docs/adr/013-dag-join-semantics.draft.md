# ADR-013 (DRAFT — rewrite in your own words): DAG join semantics and the skipped state

## Context
Branch nodes mean some children must not run. The engine needs one rule for when a node with several parents runs, and for what happens downstream of a branch that wasn't taken.

## Decision
- **Join rule:** a node becomes `scheduled` once every parent is terminal, provided none failed and at least one succeeded with its edge taken. A parent that is skipped, or a branch edge whose `when` evaluates to false, contributes no success.
- If all of a node's parents are skipped (or their edges are not taken), the node is `skipped`, and the skip propagates to its children through an explicit worklist (no recursion), in the same transaction.
- A `when` condition belongs to the child (one per child, matching `jobs.branch_condition`). It applies to edges from branch-kind parents and may read only those parents' results.
- **Failures:** `fail_fast` cancels every non-terminal node in the run. `continue` cancels only the dead node's descendants (BFS). So no node ever runs downstream of a failure.
- The semantics are captured by the pure model `internal/dag/run.go` and property-tested in `TestRunSemantics`. The SQL advancer must match that model.

## Alternatives considered
- "All parents succeeded" (Airflow `all_success`): breaks branches, because the not-taken side would block the join forever.
- "Any parent finished": runs nodes downstream of failures.

## Consequences
- A join after an if/else (both arms → merge) runs when the taken arm succeeds. That is the behaviour the dunning workflow needs.
- `skipped` is a terminal state the UI must render distinctly (hatched).

## Status
Draft (agent). Awaiting the developer's rewrite and approval.
