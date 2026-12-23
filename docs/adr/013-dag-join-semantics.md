# ADR-013: DAG join semantics and the skipped state

Status: Accepted

## Context
Branch nodes mean some children must not run. The engine needs one rule for when a node with several parents runs, and for what happens downstream of a branch that was not taken.

## Decision
- **Join rule.** A node is scheduled once every parent is terminal, provided none failed and at least one succeeded with its edge taken. A skipped parent, or a branch edge whose `when` evaluates to false, contributes no success.
- If no parent contributes a success, the node is `skipped`, and the skip propagates to its children through an explicit worklist in the same transaction.
- A `when` condition belongs to the child and reads only the results of its branch-kind parents.
- **Failures.** `fail_fast` cancels every unfinished node in the run; `continue` cancels only the dead node's descendants. No node ever runs downstream of a failure.
- The pure model in `internal/dag/run.go` captures these semantics and is property-tested (`TestRunSemantics`); the SQL advancer follows it.

## Alternatives considered
- **All parents succeeded** (Airflow's `all_success`). The side of a branch that was not taken would block the join forever.
- **Any parent finished.** Runs nodes downstream of failures.

## Consequences
- A join after an if/else runs when the taken arm succeeds, which is what the dunning workflow needs.
- `skipped` is a terminal state of its own, shown distinctly in the dashboard.
