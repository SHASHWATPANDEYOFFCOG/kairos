package dag

import "fmt"

// State mirrors the subset of job_state a workflow node can be in.
type State string

const (
	Blocked   State = "blocked"
	Scheduled State = "scheduled" // includes ready/leased: "may run now"
	Succeeded State = "succeeded"
	Skipped   State = "skipped"
	Dead      State = "dead"
	Cancelled State = "cancelled"
)

// Terminal reports whether s is final.
func (s State) Terminal() bool {
	return s == Succeeded || s == Skipped || s == Dead || s == Cancelled
}

// FailurePolicy mirrors workflow_runs.failure_policy.
type FailurePolicy string

const (
	FailFast FailurePolicy = "fail_fast" // a dead node cancels every non-terminal node
	Continue FailurePolicy = "continue"  // a dead node cancels only its descendants
)

type nodeRun struct {
	state            State
	pendingDeps      int
	succeededParents int
	result           map[string]any
}

// Run is an in-memory model of one workflow run. Its transitions are exactly
// those of the SQL advancer (architecture §6.7):
//
//   - On a parent reaching succeeded or skipped, each child gets
//     pending_deps-1 and, if the parent succeeded and the edge is taken,
//     succeeded_parents+1.
//   - A child whose pending_deps reaches 0 becomes scheduled when
//     succeeded_parents > 0, otherwise skipped, and a skip propagates to its
//     children in turn. The propagation uses a worklist, never recursion.
//
// Join rule (ADR-013): a node runs when none of its parents failed and at
// least one succeeded with its edge taken.
type Run struct {
	def    *Validated
	policy FailurePolicy
	nodes  map[string]*nodeRun
	// Log records every transition in order, for tests and timelines.
	Log []Transition
}

// Transition is one node state change.
type Transition struct {
	Node     string
	From, To State
}

// Start creates the run: parentless nodes are scheduled, the rest blocked
// with pending_deps = in-degree (what StartWorkflow inserts in one transaction).
func Start(v *Validated, policy FailurePolicy) *Run {
	r := &Run{def: v, policy: policy, nodes: map[string]*nodeRun{}}
	for _, n := range v.Def.Nodes {
		nr := &nodeRun{state: Blocked, pendingDeps: len(n.DependsOn)}
		if nr.pendingDeps == 0 {
			nr.state = Scheduled
		}
		r.nodes[n.ID] = nr
		r.Log = append(r.Log, Transition{n.ID, "", nr.state})
	}
	return r
}

// State returns a node's state.
func (r *Run) State(id string) State { return r.nodes[id].state }

// Done reports whether every node is terminal.
func (r *Run) Done() bool {
	for _, n := range r.nodes {
		if !n.state.Terminal() {
			return false
		}
	}
	return true
}

// Runnable lists nodes currently scheduled, in topological order.
func (r *Run) Runnable() []string {
	var out []string
	for _, id := range r.def.TopoOrder {
		if r.nodes[id].state == Scheduled {
			out = append(out, id)
		}
	}
	return out
}

func (r *Run) set(id string, to State) {
	n := r.nodes[id]
	r.Log = append(r.Log, Transition{id, n.state, to})
	n.state = to
}

// Succeed records a node's success with its result and advances children.
// Sleep nodes succeed this way too, when their timer elapses.
func (r *Run) Succeed(id string, result map[string]any) error {
	if r.nodes[id].state != Scheduled {
		return fmt.Errorf("dag: Succeed(%q) in state %s", id, r.nodes[id].state)
	}
	r.nodes[id].result = result
	r.set(id, Succeeded)
	r.advance(id)
	return nil
}

// Fail records a node going dead and applies the failure policy.
func (r *Run) Fail(id string) error {
	if r.nodes[id].state != Scheduled {
		return fmt.Errorf("dag: Fail(%q) in state %s", id, r.nodes[id].state)
	}
	r.set(id, Dead)
	if r.policy == FailFast {
		for _, nid := range r.def.TopoOrder {
			if !r.nodes[nid].state.Terminal() {
				r.set(nid, Cancelled)
			}
		}
		return nil
	}
	// continue: BFS over descendants.
	queue := append([]string{}, r.def.Children(id)...)
	seen := map[string]bool{}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if seen[c] {
			continue
		}
		seen[c] = true
		if !r.nodes[c].state.Terminal() {
			r.set(c, Cancelled)
		}
		queue = append(queue, r.def.Children(c)...)
	}
	return nil
}

// results gathers succeeded nodes' results for branch evaluation.
func (r *Run) results() map[string]any {
	out := map[string]any{}
	for id, n := range r.nodes {
		if n.state == Succeeded {
			out[id] = n.result
		}
	}
	return out
}

// edgeTaken evaluates the child's condition if the parent is a branch node.
func (r *Run) edgeTaken(parent, child string) bool {
	if r.def.Node(parent).Kind != KindBranch {
		return true
	}
	e := r.def.When(child)
	if e == nil {
		return true
	}
	return Eval(e, r.results())
}

// advance is the incremental Kahn step, run iteratively for skip propagation.
func (r *Run) advance(start string) {
	work := []string{start}
	for len(work) > 0 {
		parent := work[0]
		work = work[1:]
		parentSucceeded := r.nodes[parent].state == Succeeded
		for _, c := range r.def.Children(parent) {
			cn := r.nodes[c]
			if cn.state != Blocked {
				continue // cancelled by a failure policy
			}
			cn.pendingDeps--
			if parentSucceeded && r.edgeTaken(parent, c) {
				cn.succeededParents++
			}
			if cn.pendingDeps > 0 {
				continue
			}
			if cn.succeededParents > 0 {
				r.set(c, Scheduled)
			} else {
				r.set(c, Skipped)
				work = append(work, c)
			}
		}
	}
}
