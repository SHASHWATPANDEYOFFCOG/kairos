//go:build integration

package rpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	"github.com/shashwatpandeyoffcog/kairos/internal/rpc"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/storetest"
)

// These tests drive the real handler over HTTP using the Connect JSON
// protocol (the same thing curl does): POST /<service>/<method>, JSON body.
// The pool connects as kairos_api, so RLS is enforced exactly as in production.

type apiClient struct {
	t    *testing.T
	base string
}

type reply struct {
	status int
	body   map[string]any
}

func (r reply) code() string { s, _ := r.body["code"].(string); return s }

func (c apiClient) call(proc, token string, req any) reply {
	c.t.Helper()
	b, _ := json.Marshal(req)
	hr, _ := http.NewRequest(http.MethodPost, c.base+proc, bytes.NewReader(b))
	hr.Header.Set("Content-Type", "application/json")
	if token != "" {
		hr.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		c.t.Fatalf("%s: %v", proc, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	out := reply{status: resp.StatusCode, body: map[string]any{}}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out.body); err != nil {
			c.t.Fatalf("%s: non-JSON body %q", proc, raw)
		}
	}
	if resp.Header.Get("Kairos-Request-Id") == "" {
		c.t.Errorf("%s: missing Kairos-Request-Id header", proc)
	}
	return out
}

func (c apiClient) ok(proc, token string, req any) map[string]any {
	c.t.Helper()
	r := c.call(proc, token, req)
	if r.status != http.StatusOK {
		c.t.Fatalf("%s: HTTP %d %v", proc, r.status, r.body)
	}
	return r.body
}

func (c apiClient) wantCode(proc, token string, req any, code string) {
	c.t.Helper()
	if r := c.call(proc, token, req); r.code() != code {
		c.t.Fatalf("%s: want %s, got HTTP %d %v", proc, code, r.status, r.body)
	}
}

func newAPI(t *testing.T) (apiClient, func(sql string, args ...any) int) {
	t.Helper()
	migrator, url := storetest.NewWithURL(t)
	api := storetest.AsRole(t, url, "kairos_api")
	signer, err := auth.NewSigner([]byte("integration-test-signing-key-32bytes!!"))
	if err != nil {
		t.Fatal(err)
	}
	h := rpc.NewHandler(rpc.Config{Pool: api, Signer: signer, HashParams: auth.DefaultParams, Log: slog.New(slog.DiscardHandler)})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	count := func(sql string, args ...any) int {
		var n int
		if err := migrator.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	return apiClient{t: t, base: srv.URL}, count
}

func signup(c apiClient, email, tenant string) (token, tenantID string) {
	b := c.ok("/kairos.v1.AuthService/Signup", "", map[string]any{
		"email": email, "password": "correct horse battery", "tenantName": tenant})
	return b["accessToken"].(string), b["tenantId"].(string)
}

func queueNames(b map[string]any) []string {
	var out []string
	qs, _ := b["queues"].([]any)
	for _, q := range qs {
		out = append(out, q.(map[string]any)["name"].(string))
	}
	return out
}

const (
	createQ = "/kairos.v1.QueueService/CreateQueue"
	listQ   = "/kairos.v1.QueueService/ListQueues"
	pauseQ  = "/kairos.v1.QueueService/PauseQueue"
	updateQ = "/kairos.v1.QueueService/UpdateQueue"
)

func TestAPIQueueLifecycleAndTenantIsolation(t *testing.T) {
	c, count := newAPI(t)
	tokA, tenantA := signup(c, "a@example.com", "Tenant A")
	tokB, _ := signup(c, "b@example.com", "Tenant B")

	q := c.ok(createQ, tokA, map[string]any{"name": "emails", "weight": 3, "maxConcurrency": 10})["queue"].(map[string]any)
	if q["weight"].(float64) != 3 || q["defaultMaxAttempts"].(float64) != 5 {
		t.Fatalf("defaults/overrides wrong: %v", q)
	}
	c.wantCode(createQ, tokA, map[string]any{"name": "emails"}, "already_exists")
	c.wantCode(createQ, tokA, map[string]any{"name": "_ai.sneaky"}, "invalid_argument")
	c.wantCode(createQ, tokA, map[string]any{"name": "w", "weight": 101}, "invalid_argument")

	if got := queueNames(c.ok(listQ, tokA, map[string]any{})); len(got) != 1 || got[0] != "emails" {
		t.Fatalf("tenant A list = %v", got)
	}
	// Tenant B: sees nothing, cannot touch A's queue, may reuse the name.
	if got := queueNames(c.ok(listQ, tokB, map[string]any{})); len(got) != 0 {
		t.Fatalf("tenant B sees %v", got)
	}
	c.wantCode(pauseQ, tokB, map[string]any{"name": "emails"}, "not_found")
	c.wantCode(updateQ, tokB, map[string]any{"name": "emails", "weight": 50}, "not_found")
	c.ok(createQ, tokB, map[string]any{"name": "emails"})

	paused := c.ok(pauseQ, tokA, map[string]any{"name": "emails"})["queue"].(map[string]any)
	if paused["paused"] != true {
		t.Fatalf("pause: %v", paused)
	}
	upd := c.ok(updateQ, tokA, map[string]any{"name": "emails", "weight": 7})["queue"].(map[string]any)
	if upd["weight"].(float64) != 7 || upd["maxConcurrency"].(float64) != 10 {
		t.Fatalf("partial update clobbered fields: %v", upd)
	}
	// An update that would make the queue invalid is rolled back.
	c.wantCode(updateQ, tokA, map[string]any{"name": "emails", "backoffMaxMs": 1}, "invalid_argument")

	if n := count("SELECT count(*) FROM audit_log WHERE tenant_id = $1 AND action LIKE 'queue.%'", tenantA); n != 3 {
		t.Fatalf("audit rows for tenant A queue actions = %d, want 3 (create, pause, update)", n)
	}
	// An empty queue: no depth, and it is the tenant's only queue, so its weight share is 1.
	stats := c.ok("/kairos.v1.QueueService/GetQueueStats", tokA, map[string]any{"name": "emails"})
	if stats["weightShare"] != float64(1) || stats["depthByState"] != nil {
		t.Fatalf("stats for an empty queue: %v", stats)
	}
	c.wantCode("/kairos.v1.QueueService/GetQueueStats", tokA, map[string]any{"name": "nope"}, "not_found")
}

func TestAPIAuthFailures(t *testing.T) {
	c, _ := newAPI(t)
	signup(c, "a@example.com", "Tenant A")

	c.wantCode(listQ, "", map[string]any{}, "unauthenticated")
	c.wantCode(listQ, "not-a-jwt", map[string]any{}, "unauthenticated")
	c.wantCode("/kairos.v1.AuthService/Login", "", map[string]any{"email": "a@example.com", "password": "wrong password!!"}, "unauthenticated")
	c.wantCode("/kairos.v1.AuthService/Login", "", map[string]any{"email": "nobody@example.com", "password": "whatever12345"}, "unauthenticated")
	c.wantCode("/kairos.v1.AuthService/Signup", "", map[string]any{"email": "a@example.com", "password": "correct horse battery", "tenantName": "dup"}, "already_exists")
	c.wantCode("/kairos.v1.AuthService/Signup", "", map[string]any{"email": "c@example.com", "password": "short", "tenantName": "x"}, "invalid_argument")

	tok := c.ok("/kairos.v1.AuthService/Login", "", map[string]any{"email": "a@example.com", "password": "correct horse battery"})["accessToken"].(string)
	c.ok(listQ, tok, map[string]any{})
}

func TestAPIKeys(t *testing.T) {
	c, _ := newAPI(t)
	tok, _ := signup(c, "a@example.com", "Tenant A")
	c.ok(createQ, tok, map[string]any{"name": "emails"})

	k := c.ok("/kairos.v1.AuthService/CreateApiKey", tok, map[string]any{"name": "ci", "scope": "API_KEY_SCOPE_FULL"})
	secret := k["secret"].(string)
	keyID := k["key"].(map[string]any)["id"].(string)
	if got := queueNames(c.ok(listQ, secret, map[string]any{})); len(got) != 1 {
		t.Fatalf("full key list = %v", got)
	}
	// A key cannot mint more keys.
	c.wantCode("/kairos.v1.AuthService/CreateApiKey", secret, map[string]any{"name": "x", "scope": "API_KEY_SCOPE_FULL"}, "permission_denied")

	w := c.ok("/kairos.v1.AuthService/CreateApiKey", tok, map[string]any{"name": "worker", "scope": "API_KEY_SCOPE_WORKER"})["secret"].(string)
	c.wantCode(createQ, w, map[string]any{"name": "nope"}, "permission_denied")

	// A tampered secret with a valid prefix fails.
	c.wantCode(listQ, secret[:len(secret)-1]+"x", map[string]any{}, "unauthenticated")

	keys := c.ok("/kairos.v1.AuthService/ListApiKeys", tok, map[string]any{})["keys"].([]any)
	if len(keys) != 2 {
		t.Fatalf("ListApiKeys = %d keys", len(keys))
	}
	for _, kk := range keys {
		if _, leaked := kk.(map[string]any)["hash"]; leaked {
			t.Fatal("hash leaked in ListApiKeys")
		}
	}
	c.ok("/kairos.v1.AuthService/RevokeApiKey", tok, map[string]any{"id": keyID})
	c.wantCode(listQ, secret, map[string]any{}, "unauthenticated")
	c.wantCode("/kairos.v1.AuthService/RevokeApiKey", tok, map[string]any{"id": keyID}, "not_found")
}

func TestAPIListQueuesPagination(t *testing.T) {
	c, _ := newAPI(t)
	tok, _ := signup(c, "a@example.com", "Tenant A")
	for _, n := range []string{"q1", "q2", "q3", "q4", "q5"} {
		c.ok(createQ, tok, map[string]any{"name": n})
	}
	var all []string
	token := ""
	pages := 0
	for {
		b := c.ok(listQ, tok, map[string]any{"pageSize": 2, "pageToken": token})
		all = append(all, queueNames(b)...)
		pages++
		token, _ = b["nextPageToken"].(string)
		if token == "" {
			break
		}
	}
	if pages != 3 || len(all) != 5 || all[0] != "q1" || all[4] != "q5" {
		t.Fatalf("pages=%d all=%v", pages, all)
	}
	c.wantCode(listQ, tok, map[string]any{"pageToken": "garbage!"}, "invalid_argument")
}
