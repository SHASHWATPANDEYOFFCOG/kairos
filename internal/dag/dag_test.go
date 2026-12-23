package dag

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func task(id string, deps ...string) Node {
	return Node{ID: id, Kind: KindTask, JobKind: "k", DependsOn: deps}
}

func TestExprEval(t *testing.T) {
	res := map[string]any{
		"charge": map[string]any{"status": "failed", "amount": 120.0, "meta": map[string]any{"retry": true}},
	}
	cases := []struct {
		src  string
		want bool
	}{
		{`$.charge.result.status == "failed"`, true},
		{`$.charge.result.status != "failed"`, false},
		{`$.charge.result.amount > 100`, true},
		{`$.charge.result.amount < 100`, false},
		{`$.charge.result.status > 1`, false}, // non-numeric comparison is false
		{`$.charge.result.status in ["failed", "declined"]`, true},
		{`$.charge.result.meta.retry == true`, true},
		{`$.charge.result.missing == null`, true},
		{`$.charge.result.missing.deeper != null`, false},
		{`$.charge.result.status == "ok" || $.charge.result.amount == 120`, true},
		{`$.charge.result.status == "failed" && ($.charge.result.amount < 0 || $.charge.result.meta.retry == true)`, true},
		{`$.other.result.x == null`, true}, // unknown node reads as null
	}
	for _, c := range cases {
		e, err := ParseExpr(c.src)
		if err != nil {
			t.Fatalf("ParseExpr(%q): %v", c.src, err)
		}
		if got := Eval(e, res); got != c.want {
			t.Errorf("%s = %v, want %v", c.src, got, c.want)
		}
	}
}

func TestExprParseErrors(t *testing.T) {
	bad := []string{
		``,
		`charge.result.status == "x"`,
		`$.charge.payload.x == 1`,      // only .result is readable
		`$.charge.result.status = "x"`, // single =
		`$.charge.result.status == `,
		`$.charge.result.status in "x"`,
		`$.charge.result.status == "unterminated`,
		`($.a.result.x == 1`,
		`$.a.result.x == 1 $.b.result.y == 2`,
		`$.a.result.x == foo`,
		strings.Repeat("(", 40) + `$.a.result.x == 1` + strings.Repeat(")", 40), // nesting cap
		`$.a.result.x == 1; drop table jobs`,
	}
	for _, src := range bad {
		if _, err := ParseExpr(src); err == nil {
			t.Errorf("ParseExpr(%q) succeeded, want error", src)
		}
	}
}

func TestValidateErrors(t *testing.T) {
	big := Definition{}
	for i := range MaxNodes + 1 {
		big.Nodes = append(big.Nodes, task(fmt.Sprintf("n%d", i)))
	}
	cases := []struct {
		name string
		def  Definition
		want string
	}{
		{"empty", Definition{}, "no nodes"},
		{"too big", big, "exceeds the limit"},
		{"dup", Definition{Nodes: []Node{task("a"), task("a")}}, "duplicate"},
		{"unknown dep", Definition{Nodes: []Node{task("a", "zzz")}}, "unknown node"},
		{"bad kind", Definition{Nodes: []Node{{ID: "a", Kind: "lambda"}}}, "unknown kind"},
		{"no job kind", Definition{Nodes: []Node{{ID: "a", Kind: KindTask}}}, "job_kind is required"},
		{"zero sleep", Definition{Nodes: []Node{{ID: "s", Kind: KindSleep, Sleep: "0s"}}}, "must be positive"},
		{"negative sleep", Definition{Nodes: []Node{{ID: "s", Kind: KindSleep, Sleep: "-5m"}}}, "must be positive"},
		{"both sleeps", Definition{Nodes: []Node{{ID: "s", Kind: KindSleep, Sleep: "1m", SleepFromInput: "d"}}}, "exactly one"},
		{"when without branch", Definition{Nodes: []Node{task("a"), {ID: "b", Kind: KindTask, JobKind: "k", DependsOn: []string{"a"}, When: `$.a.result.x == 1`}}}, "no branch parent"},
		{"when reads non-parent", Definition{Nodes: []Node{
			{ID: "br", Kind: KindBranch, JobKind: "k"}, task("x"),
			{ID: "c", Kind: KindTask, JobKind: "k", DependsOn: []string{"br"}, When: `$.x.result.v == 1`}}}, "not a branch parent"},
		{"bad id", Definition{Nodes: []Node{task("a.b")}}, "invalid id"},
	}
	for _, c := range cases {
		_, err := Validate(c.def)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want substring %q", c.name, err, c.want)
		}
	}
}

func TestCyclePath(t *testing.T) {
	def := Definition{Nodes: []Node{task("a", "c"), task("b", "a"), task("c", "b"), task("d")}}
	_, err := Validate(def)
	var ce *CycleError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want CycleError", err)
	}
	if len(ce.Path) != 4 || ce.Path[0] != ce.Path[len(ce.Path)-1] {
		t.Fatalf("cycle path %v should start and end on the same node", ce.Path)
	}
	if !strings.Contains(err.Error(), "->") {
		t.Fatalf("error %q should show the path", err)
	}
}

// genDAG builds a random acyclic definition: node i may depend only on nodes < i.
func genDAG(t *rapid.T, withBranches bool) Definition {
	n := rapid.IntRange(1, 25).Draw(t, "n")
	var def Definition
	for i := range n {
		id := fmt.Sprintf("n%d", i)
		kind := KindTask
		if withBranches && rapid.IntRange(0, 4).Draw(t, id+"isBranch") == 0 {
			kind = KindBranch
		}
		node := Node{ID: id, Kind: kind, JobKind: "k"}
		for j := range i {
			if rapid.IntRange(0, 3).Draw(t, fmt.Sprintf("%s<-%d", id, j)) == 0 {
				node.DependsOn = append(node.DependsOn, fmt.Sprintf("n%d", j))
			}
		}
		if withBranches {
			for _, d := range node.DependsOn {
				if def.Nodes[atoiSuffix(d)].Kind == KindBranch && rapid.Bool().Draw(t, id+"when") {
					node.When = fmt.Sprintf(`$.%s.result.go == true`, d)
					break
				}
			}
		}
		def.Nodes = append(def.Nodes, node)
	}
	return def
}

func atoiSuffix(id string) int {
	var n int
	_, _ = fmt.Sscanf(id, "n%d", &n)
	return n
}

// Property: the stored topological order respects every edge.
func TestTopoOrderRespectsEdges(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		def := genDAG(t, false)
		v, err := Validate(def)
		if err != nil {
			t.Fatal(err)
		}
		pos := map[string]int{}
		for i, id := range v.TopoOrder {
			pos[id] = i
		}
		if len(pos) != len(def.Nodes) {
			t.Fatalf("topo order has %d nodes, want %d", len(pos), len(def.Nodes))
		}
		for _, n := range def.Nodes {
			for _, d := range n.DependsOn {
				if pos[d] >= pos[n.ID] {
					t.Fatalf("edge %s -> %s violated by order %v", d, n.ID, v.TopoOrder)
				}
			}
		}
	})
}

// Property: adding any back-edge to a random DAG is always detected, and the
// reported path is a real cycle in the graph.
func TestCyclesAlwaysDetected(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		def := genDAG(t, false)
		if len(def.Nodes) < 2 {
			def.Nodes = append(def.Nodes, task("n1", "n0"))
		}
		// Find any edge u->v (v depends on u) or create one, then add v->u.
		lo := rapid.IntRange(0, len(def.Nodes)-2).Draw(t, "lo")
		hi := rapid.IntRange(lo+1, len(def.Nodes)-1).Draw(t, "hi")
		loID, hiID := def.Nodes[lo].ID, def.Nodes[hi].ID
		if !slices.Contains(def.Nodes[hi].DependsOn, loID) {
			def.Nodes[hi].DependsOn = append(def.Nodes[hi].DependsOn, loID)
		}
		def.Nodes[lo].DependsOn = append(def.Nodes[lo].DependsOn, hiID)

		_, err := Validate(def)
		var ce *CycleError
		if !errors.As(err, &ce) {
			t.Fatalf("cycle %s <-> %s not detected: %v", loID, hiID, err)
		}
		deps := map[string][]string{}
		for _, n := range def.Nodes {
			deps[n.ID] = n.DependsOn
		}
		for i := 0; i+1 < len(ce.Path); i++ {
			parent, child := ce.Path[i], ce.Path[i+1]
			if !slices.Contains(deps[child], parent) {
				t.Fatalf("reported path %v has non-edge %s -> %s", ce.Path, parent, child)
			}
		}
	})
}

// Property (architecture §13): simulate random runs. No node is ever scheduled before
// all its parents are terminal, no node runs when every parent was skipped or
// had its branch edge not taken, no child of a dead node runs, and every run
// terminates with all nodes terminal.
func TestRunSemantics(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		def := genDAG(t, true)
		v, err := Validate(def)
		if err != nil {
			t.Fatal(err)
		}
		policy := FailFast
		if rapid.Bool().Draw(t, "continue") {
			policy = Continue
		}
		r := Start(v, policy)
		for step := 0; !r.Done(); step++ {
			if step > 10*len(def.Nodes)+10 {
				t.Fatal("run did not terminate")
			}
			ready := r.Runnable()
			if len(ready) == 0 {
				t.Fatalf("no runnable nodes but run not done: %+v", r.Log)
			}
			id := ready[rapid.IntRange(0, len(ready)-1).Draw(t, "pick")]
			// Invariant at the moment a node runs.
			for _, p := range v.Node(id).DependsOn {
				if !r.State(p).Terminal() {
					t.Fatalf("%s runs while parent %s is %s", id, p, r.State(p))
				}
				if r.State(p) == Dead {
					t.Fatalf("%s runs although parent %s is dead", id, p)
				}
			}
			if deps := v.Node(id).DependsOn; len(deps) > 0 {
				anySucceeded := false
				for _, p := range deps {
					anySucceeded = anySucceeded || r.State(p) == Succeeded
				}
				if !anySucceeded {
					t.Fatalf("%s runs although no parent succeeded", id)
				}
			}
			if rapid.IntRange(0, 9).Draw(t, id+"fails") == 0 {
				_ = r.Fail(id)
			} else {
				_ = r.Succeed(id, map[string]any{"go": rapid.Bool().Draw(t, id+"go")})
			}
		}
		// Skipped nodes never ran.
		ran := map[string]bool{}
		for _, tr := range r.Log {
			if tr.To == Succeeded || tr.To == Dead {
				ran[tr.Node] = true
			}
		}
		for _, n := range def.Nodes {
			if r.State(n.ID) == Skipped && ran[n.ID] {
				t.Fatalf("skipped node %s ran", n.ID)
			}
		}
	})
}

// The dunning shape from the dunning example: charge (branch) -> on failure sleep
// then retry; on success email. The not-taken side is skipped, and the skip
// propagates through the sleep to the retry.
func TestBranchAndSkipPropagation(t *testing.T) {
	def := Definition{Nodes: []Node{
		{ID: "charge", Kind: KindBranch, JobKind: "charge-card"},
		{ID: "wait", Kind: KindSleep, Sleep: "72h", DependsOn: []string{"charge"}, When: `$.charge.result.status == "failed"`},
		{ID: "retry", Kind: KindTask, JobKind: "charge-card", DependsOn: []string{"wait"}},
		{ID: "receipt", Kind: KindTask, JobKind: "email", DependsOn: []string{"charge"}, When: `$.charge.result.status == "ok"`},
	}}
	v, err := Validate(def)
	if err != nil {
		t.Fatal(err)
	}
	r := Start(v, FailFast)
	_ = r.Succeed("charge", map[string]any{"status": "ok"})
	if r.State("receipt") != Scheduled || r.State("wait") != Skipped || r.State("retry") != Skipped {
		t.Fatalf("states: receipt=%s wait=%s retry=%s", r.State("receipt"), r.State("wait"), r.State("retry"))
	}

	r = Start(v, FailFast)
	_ = r.Succeed("charge", map[string]any{"status": "failed"})
	if r.State("wait") != Scheduled || r.State("receipt") != Skipped {
		t.Fatalf("failed charge: wait=%s receipt=%s", r.State("wait"), r.State("receipt"))
	}
	_ = r.Succeed("wait", nil) // sleep timer elapsed
	if r.State("retry") != Scheduled {
		t.Fatalf("retry = %s after sleep", r.State("retry"))
	}
}

func TestFailurePolicies(t *testing.T) {
	// a -> b -> c ; a -> d (independent branch)
	def := Definition{Nodes: []Node{task("a"), task("b", "a"), task("c", "b"), task("d", "a"), task("e")}}
	v, _ := Validate(def)

	r := Start(v, FailFast)
	_ = r.Succeed("a", nil)
	_ = r.Fail("b")
	for _, id := range []string{"c", "d", "e"} {
		if r.State(id) != Cancelled {
			t.Errorf("fail_fast: %s = %s, want cancelled", id, r.State(id))
		}
	}

	r = Start(v, Continue)
	_ = r.Succeed("a", nil)
	_ = r.Fail("b")
	if r.State("c") != Cancelled || r.State("d") != Scheduled || r.State("e") != Scheduled {
		t.Errorf("continue: c=%s d=%s e=%s", r.State("c"), r.State("d"), r.State("e"))
	}
}

// Fan-in: the join waits for every parent.
func TestFanIn(t *testing.T) {
	def := Definition{Nodes: []Node{task("fetch"), task("bank1", "fetch"), task("bank2", "fetch"), task("report", "bank1", "bank2")}}
	v, _ := Validate(def)
	r := Start(v, FailFast)
	_ = r.Succeed("fetch", nil)
	_ = r.Succeed("bank1", nil)
	if r.State("report") != Blocked {
		t.Fatalf("report = %s before bank2 finished", r.State("report"))
	}
	_ = r.Succeed("bank2", nil)
	if r.State("report") != Scheduled {
		t.Fatalf("report = %s after both banks", r.State("report"))
	}
}

// A 500-node chain validates and skip-propagates without recursion.
func TestLongChainIterative(t *testing.T) {
	def := Definition{Nodes: []Node{{ID: "n0", Kind: KindBranch, JobKind: "k"}}}
	def.Nodes = append(def.Nodes, Node{ID: "n1", Kind: KindTask, JobKind: "k", DependsOn: []string{"n0"}, When: `$.n0.result.go == true`})
	for i := 2; i < MaxNodes; i++ {
		def.Nodes = append(def.Nodes, task(fmt.Sprintf("n%d", i), fmt.Sprintf("n%d", i-1)))
	}
	v, err := Validate(def)
	if err != nil {
		t.Fatal(err)
	}
	r := Start(v, FailFast)
	_ = r.Succeed("n0", map[string]any{"go": false})
	if !r.Done() || r.State(fmt.Sprintf("n%d", MaxNodes-1)) != Skipped {
		t.Fatal("skip did not propagate down the whole chain")
	}
}
