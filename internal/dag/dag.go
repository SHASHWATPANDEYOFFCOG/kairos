// Package dag validates workflow definitions (cycle detection with the cycle
// path, topological order, size and sleep checks, branch expressions) and
// holds a pure in-memory model of run advancement. The model mirrors the SQL
// advancer in SPEC §6.7 so its semantics can be property-tested without a
// database; the transactional SQL version lands with the Phase 7 store code.
package dag

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// NodeKind mirrors the node_kind enum.
type NodeKind string

const (
	KindTask   NodeKind = "task"
	KindSleep  NodeKind = "sleep"
	KindBranch NodeKind = "branch" // a task whose result feeds children's `when`
)

// MaxNodes is the registration limit (SPEC §6.7, §9).
const MaxNodes = 500

// Node is one node of a workflow definition (the JSON stored in workflows.definition).
type Node struct {
	ID        string   `json:"id"`
	Kind      NodeKind `json:"kind"`
	Queue     string   `json:"queue,omitempty"`
	JobKind   string   `json:"job_kind,omitempty"` // task/branch: the worker handler
	DependsOn []string `json:"depends_on,omitempty"`
	// When is a branch condition evaluated on edges from branch-kind parents.
	When string `json:"when,omitempty"`
	// Sleep is a Go duration ("72h"); SleepFromInput names a workflow-input
	// key holding a duration instead, so demos can compress time.
	Sleep          string `json:"sleep,omitempty"`
	SleepFromInput string `json:"sleep_from_input,omitempty"`
}

// Definition is a workflow definition.
type Definition struct {
	Name  string `json:"name"`
	Nodes []Node `json:"nodes"`
}

// Validated is a definition that passed Validate.
type Validated struct {
	Def       Definition
	TopoOrder []string
	byID      map[string]*Node
	children  map[string][]string
	when      map[string]Expr
}

// CycleError reports a dependency cycle with its path, e.g. a -> b -> c -> a.
type CycleError struct{ Path []string }

func (e *CycleError) Error() string {
	return "dag: cycle detected: " + strings.Join(e.Path, " -> ")
}

// Validate checks a definition and computes its topological order.
func Validate(def Definition) (*Validated, error) {
	if len(def.Nodes) == 0 {
		return nil, errors.New("dag: workflow has no nodes")
	}
	if len(def.Nodes) > MaxNodes {
		return nil, fmt.Errorf("dag: %d nodes exceeds the limit of %d", len(def.Nodes), MaxNodes)
	}
	v := &Validated{Def: def, byID: map[string]*Node{}, children: map[string][]string{}, when: map[string]Expr{}}
	for i := range def.Nodes {
		n := &def.Nodes[i]
		if n.ID == "" || strings.ContainsAny(n.ID, " .$") {
			return nil, fmt.Errorf("dag: node %d: invalid id %q", i, n.ID)
		}
		if _, dup := v.byID[n.ID]; dup {
			return nil, fmt.Errorf("dag: duplicate node id %q", n.ID)
		}
		v.byID[n.ID] = n
	}
	for _, n := range def.Nodes {
		switch n.Kind {
		case KindTask, KindBranch:
			if n.JobKind == "" {
				return nil, fmt.Errorf("dag: node %q: job_kind is required for %s nodes", n.ID, n.Kind)
			}
			if n.Sleep != "" || n.SleepFromInput != "" {
				return nil, fmt.Errorf("dag: node %q: only sleep nodes may set a sleep", n.ID)
			}
		case KindSleep:
			if (n.Sleep == "") == (n.SleepFromInput == "") {
				return nil, fmt.Errorf("dag: sleep node %q: set exactly one of sleep or sleep_from_input", n.ID)
			}
			if n.Sleep != "" {
				d, err := time.ParseDuration(n.Sleep)
				if err != nil || d <= 0 {
					return nil, fmt.Errorf("dag: sleep node %q: duration %q must be positive", n.ID, n.Sleep)
				}
			}
		default:
			return nil, fmt.Errorf("dag: node %q: unknown kind %q", n.ID, n.Kind)
		}
		seen := map[string]bool{}
		for _, d := range n.DependsOn {
			if _, ok := v.byID[d]; !ok {
				return nil, fmt.Errorf("dag: node %q depends on unknown node %q", n.ID, d)
			}
			if seen[d] {
				return nil, fmt.Errorf("dag: node %q lists dependency %q twice", n.ID, d)
			}
			seen[d] = true
			v.children[d] = append(v.children[d], n.ID)
		}
	}
	if path := findCycle(def, v.children); path != nil {
		return nil, &CycleError{Path: path}
	}
	for _, n := range def.Nodes {
		if n.When == "" {
			continue
		}
		e, err := ParseExpr(n.When)
		if err != nil {
			return nil, fmt.Errorf("dag: node %q: %w", n.ID, err)
		}
		branchParents := map[string]bool{}
		for _, d := range n.DependsOn {
			if v.byID[d].Kind == KindBranch {
				branchParents[d] = true
			}
		}
		if len(branchParents) == 0 {
			return nil, fmt.Errorf("dag: node %q has a when condition but no branch parent", n.ID)
		}
		for _, ref := range Refs(e) {
			if !branchParents[ref] {
				return nil, fmt.Errorf("dag: node %q: condition reads $.%s, which is not a branch parent", n.ID, ref)
			}
		}
		v.when[n.ID] = e
	}
	v.TopoOrder = kahn(def, v.children)
	return v, nil
}

// findCycle runs an iterative three-colour DFS (white = unvisited, grey = on
// the current path, black = finished). Reaching a grey node closes a cycle,
// and the explicit stack gives its path. Iterative so a 500-node chain cannot
// overflow the goroutine stack.
func findCycle(def Definition, children map[string][]string) []string {
	const (
		white = iota
		grey
		black
	)
	colour := map[string]int{}
	type frame struct {
		id  string
		idx int
	}
	for _, root := range def.Nodes {
		if colour[root.ID] != white {
			continue
		}
		stack := []frame{{root.ID, 0}}
		colour[root.ID] = grey
		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			kids := children[top.id]
			if top.idx == len(kids) {
				colour[top.id] = black
				stack = stack[:len(stack)-1]
				continue
			}
			next := kids[top.idx]
			top.idx++
			switch colour[next] {
			case grey:
				var path []string
				start := slices.IndexFunc(stack, func(f frame) bool { return f.id == next })
				for _, f := range stack[start:] {
					path = append(path, f.id)
				}
				return append(path, next)
			case white:
				colour[next] = grey
				stack = append(stack, frame{next, 0})
			}
		}
	}
	return nil
}

// kahn returns a topological order, breaking ties by definition order so the
// result is deterministic.
func kahn(def Definition, children map[string][]string) []string {
	indeg := map[string]int{}
	for _, n := range def.Nodes {
		indeg[n.ID] = len(n.DependsOn)
	}
	var queue, order []string
	for _, n := range def.Nodes {
		if indeg[n.ID] == 0 {
			queue = append(queue, n.ID)
		}
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		order = append(order, id)
		for _, c := range children[id] {
			indeg[c]--
			if indeg[c] == 0 {
				queue = append(queue, c)
			}
		}
	}
	return order
}

// Children returns the direct children of a node.
func (v *Validated) Children(id string) []string { return v.children[id] }

// Node returns a node by ID.
func (v *Validated) Node(id string) *Node { return v.byID[id] }

// When returns the parsed condition for a node, or nil.
func (v *Validated) When(id string) Expr { return v.when[id] }
