//go:build integration

// Package e2e drives real kairos nodes (scheduler + Connect handler over
// HTTP) against a real Postgres, using the Go SDK as the client.
package e2e

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/rpc"
	"github.com/shashwatpandeyoffcog/kairos/internal/scheduler"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/storetest"
	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

type env struct {
	t        *testing.T
	migrator *pgxpool.Pool
	api      *pgxpool.Pool
	sched    *pgxpool.Pool
	signer   *auth.Signer
	nodes    []*node
}

type node struct {
	id     string
	sched  *scheduler.Scheduler
	srv    *httptest.Server
	cancel context.CancelFunc
	done   chan struct{}
}

func fastConfig(id, addr string) scheduler.Config {
	return scheduler.Config{NodeID: id, RPCAddr: addr, LeaseTTL: 3 * time.Second, RenewEvery: 300 * time.Millisecond,
		SafetyMargin: time.Second, WheelTick: 20 * time.Millisecond, WheelHorizon: 10 * time.Second,
		RefillEvery: time.Second, ExpiryEvery: 200 * time.Millisecond, CronEvery: 200 * time.Millisecond}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	migrator, url := storetest.NewWithURL(t)
	e := &env{t: t, migrator: migrator, api: storetest.AsRole(t, url, "kairos_api"), sched: storetest.AsRole(t, url, "kairos_scheduler")}
	var err error
	if e.signer, err = auth.NewSigner([]byte("e2e-signing-key-that-is-32-bytes-long")); err != nil {
		t.Fatal(err)
	}
	rpc.MaxPollDuration = 3 * time.Second
	t.Cleanup(func() {
		for _, n := range e.nodes {
			n.stop()
		}
	})
	return e
}

var quiet = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

func (e *env) startNode(id string) *node {
	var mu sync.RWMutex
	var h http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		defer mu.RUnlock()
		h.ServeHTTP(w, r)
	}))
	s := scheduler.New(fastConfig(id, srv.URL), e.sched, quiet)
	mu.Lock()
	h = rpc.NewHandler(rpc.Config{Pool: e.api, Signer: e.signer, HashParams: auth.DefaultParams, Log: quiet, Sched: s})
	mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	n := &node{id: id, sched: s, srv: srv, cancel: cancel, done: make(chan struct{})}
	go func() { _ = s.Run(ctx); close(n.done) }()
	e.nodes = append(e.nodes, n)
	return n
}

// stop is a graceful shutdown: leases are released.
func (n *node) stop() {
	if n.cancel == nil {
		return
	}
	n.cancel()
	<-n.done
	n.srv.Close()
	n.cancel = nil
}

// waitOwned waits until the live nodes together own all 64 partitions.
func (e *env) waitOwned(nodes ...*node) {
	e.t.Helper()
	e.eventually(15*time.Second, func() bool {
		total := 0
		for _, n := range nodes {
			p, _ := n.sched.Owned()
			total += len(p)
		}
		return total == 64
	}, "partitions owned by live nodes")
}

func (e *env) eventually(d time.Duration, cond func() bool, what string) {
	e.t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for %s", what)
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.migrator.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("count %q: %v", sql, err)
	}
	return n
}

type tenant struct {
	admin     *kairos.Client
	workerKey string
	id        string
}

// newTenant signs up, creates the named queues (name -> weight) and a worker key.
func (e *env) newTenant(n *node, email string, queues map[string]int32) tenant {
	e.t.Helper()
	ctx := context.Background()
	anon := kairos.NewClient(n.srv.URL, "", nil)
	su, err := anon.Auth.Signup(ctx, &v1.SignupRequest{Email: email, Password: "correct horse battery", TenantName: email})
	if err != nil {
		e.t.Fatalf("signup: %v", err)
	}
	admin := kairos.NewClient(n.srv.URL, su.GetAccessToken(), nil)
	for name, w := range queues {
		if _, err := admin.Queues.CreateQueue(ctx, &v1.CreateQueueRequest{Name: name, Weight: w, BackoffBaseMs: 50, BackoffMaxMs: 200}); err != nil {
			e.t.Fatalf("create queue %s: %v", name, err)
		}
	}
	k, err := admin.Auth.CreateApiKey(ctx, &v1.CreateApiKeyRequest{Name: "worker", Scope: v1.ApiKeyScope_API_KEY_SCOPE_WORKER})
	if err != nil {
		e.t.Fatalf("worker key: %v", err)
	}
	return tenant{admin: admin, workerKey: k.GetSecret(), id: su.GetTenantId()}
}

func (e *env) jobState(c *kairos.Client, id string) v1.JobState {
	e.t.Helper()
	r, err := c.Jobs.GetJob(context.Background(), &v1.GetJobRequest{Id: id})
	if err != nil {
		e.t.Fatalf("get job: %v", err)
	}
	return r.GetJob().GetState()
}

func (e *env) waitState(c *kairos.Client, id string, want v1.JobState, d time.Duration) {
	e.t.Helper()
	e.eventually(d, func() bool { return e.jobState(c, id) == want }, "job "+id+" to reach "+want.String())
}

func codeOf(err error) connect.Code { return connect.CodeOf(err) }
