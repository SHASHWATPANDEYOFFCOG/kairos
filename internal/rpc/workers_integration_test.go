//go:build integration

package rpc_test

import "testing"

// ListWorkers is tenant-scoped: each tenant sees only its own workers, with
// liveness and the number of jobs currently leased to each one.
func TestListWorkersIsTenantScoped(t *testing.T) {
	c, count := newAPI(t)
	tokA, tenantA := signup(c, "workers-a@example.com", "A")
	tokB, tenantB := signup(c, "workers-b@example.com", "B")
	for _, w := range []struct{ tenant, id string }{{tenantA, "w-a1"}, {tenantA, "w-a2"}, {tenantB, "w-b1"}} {
		count(`WITH i AS (INSERT INTO workers (id, tenant_id, queues, sdk, sdk_version, last_seen_at)
			VALUES ($1, $2, '{emails}', 'go', '0.1.0', now()) RETURNING 1) SELECT count(*) FROM i`, w.id, w.tenant)
	}
	ids := func(tok string) map[string]bool {
		out := map[string]bool{}
		ws, _ := c.ok("/kairos.v1.ClusterService/ListWorkers", tok, map[string]any{})["workers"].([]any)
		for _, w := range ws {
			m := w.(map[string]any)
			if m["live"] != true {
				t.Errorf("worker %v should be live", m["id"])
			}
			out[m["id"].(string)] = true
		}
		return out
	}
	if a := ids(tokA); len(a) != 2 || !a["w-a1"] || !a["w-a2"] {
		t.Fatalf("tenant A sees %v", a)
	}
	if b := ids(tokB); len(b) != 1 || !b["w-b1"] {
		t.Fatalf("tenant B sees %v", b)
	}
	c.wantCode("/kairos.v1.ClusterService/ListWorkers", "", map[string]any{}, "unauthenticated")
}
