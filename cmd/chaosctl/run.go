package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver for goose
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/shashwatpandeyoffcog/kairos/db"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

type config struct {
	seed         uint64
	duration     time.Duration
	nodes        int
	workers      int
	rate         float64
	bin          string
	pg           string
	rolePassword string
	out          string
	invariants   string
	examples     string
	quiesce      time.Duration
	basePort     int
}

// event is one line of the fault timeline in the report.
type event struct {
	At     time.Duration `json:"at"`
	Fault  string        `json:"fault"`
	Target string        `json:"target"`
	Detail string        `json:"detail,omitempty"`
}

type experiment struct {
	cfg     config
	start   time.Time
	nodes   []*node
	workers []*proc
	tenants []*chaosTenant
	conn    *pgx.Conn // migrator connection to the chaos database
	dbName  string

	mu       sync.Mutex
	timeline []event
	restarts sync.WaitGroup

	enqueued, enqueueErrors, runsStarted atomic.Int64
}

type chaosTenant struct {
	name      string
	jwt       string
	workerKey string
	queues    []string
	load      string // queue the load generator targets
	kind      string
}

func runChaos(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	var c config
	fs.Uint64Var(&c.seed, "seed", 1, "fault-schedule seed")
	fs.DurationVar(&c.duration, "duration", 10*time.Minute, "fault phase length")
	fs.IntVar(&c.nodes, "nodes", 3, "kairos-server replicas")
	fs.IntVar(&c.workers, "workers", 10, "worker processes")
	fs.Float64Var(&c.rate, "rate", 20, "enqueues per second")
	fs.StringVar(&c.bin, "bin", "bin", "directory holding kairos-server and chaosctl binaries")
	fs.StringVar(&c.pg, "pg", os.Getenv("DATABASE_URL_MIGRATOR"), "migrator URL (any database; a fresh one is created)")
	fs.StringVar(&c.rolePassword, "role-password", "kairos_dev_only", "password of kairos_api and kairos_scheduler")
	fs.StringVar(&c.out, "out", "chaos/results", "report directory")
	fs.StringVar(&c.invariants, "invariants", "chaos/invariants", "invariant SQL directory")
	fs.StringVar(&c.examples, "examples", "examples/workflows", "workflow definitions to register")
	fs.DurationVar(&c.quiesce, "quiesce", 4*time.Minute, "max wait for all jobs to finish after faults stop")
	fs.IntVar(&c.basePort, "port", 9101, "first node port")
	_ = fs.Parse(args)
	if c.pg == "" {
		return errors.New("-pg (or DATABASE_URL_MIGRATOR) is required")
	}

	e := &experiment{cfg: c}
	runDir := filepath.Join(c.out, fmt.Sprintf("seed-%d-logs", c.seed))
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return err
	}
	if err := e.createDatabase(ctx); err != nil {
		return err
	}
	defer func() { _ = e.conn.Close(context.Background()) }()
	fmt.Printf("chaos seed=%d database=%s duration=%v nodes=%d workers=%d\n", c.seed, e.dbName, c.duration, c.nodes, c.workers)

	apiURL, _ := withUserDB(c.pg, "kairos_api", c.rolePassword, e.dbName)
	schedURL, _ := withUserDB(c.pg, "kairos_scheduler", c.rolePassword, e.dbName)
	jwtKey := randomHex(32)
	for i := 1; i <= c.nodes; i++ {
		px, err := newPGProxy(hostOf(c.pg))
		if err != nil {
			return err
		}
		defer px.close()
		n := newNode(i, c.bin, runDir, apiURL, schedURL, jwtKey, px, c.basePort+i-1)
		e.nodes = append(e.nodes, n)
		if err := n.start(); err != nil {
			return err
		}
	}
	defer e.stopAll()
	for _, n := range e.nodes {
		if err := n.waitReady(ctx, 30*time.Second); err != nil {
			return err
		}
	}
	if err := e.setup(ctx); err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	if err := e.startWorkers(runDir); err != nil {
		return err
	}

	e.start = time.Now()
	loadCtx, stopLoad := context.WithCancel(ctx)
	var loadWG sync.WaitGroup
	loadWG.Add(2)
	go func() { defer loadWG.Done(); e.load(loadCtx) }()
	go func() { defer loadWG.Done(); e.workflows(loadCtx) }()

	e.faults(ctx)

	// Faults over: heal everything, stop load, let cron catch up, then pause it.
	e.restarts.Wait()
	e.heal(ctx)
	stopLoad()
	loadWG.Wait()
	faultsEnd := time.Now()
	e.note("phase", "all", "faults and load stopped; waiting 70s for cron catch-up")
	time.Sleep(70 * time.Second)
	e.pauseCron(ctx)
	quiet, waited := e.waitQuiescent(ctx)
	e.note("phase", "all", fmt.Sprintf("quiescent=%v after %v", quiet, waited.Round(time.Second)))

	rep, err := e.check(ctx, faultsEnd)
	if err != nil {
		return err
	}
	rep.Quiescent, rep.QuiesceWait = quiet, waited.Round(time.Second).String()
	path, err := e.writeReport(rep)
	if err != nil {
		return err
	}
	fmt.Println("report:", path)
	if !rep.Passed {
		return errViolations
	}
	return nil
}

var errViolations = errors.New("invariant violations found")

func (e *experiment) note(fault, target, detail string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ev := event{At: time.Since(e.start).Round(time.Millisecond), Fault: fault, Target: target, Detail: detail}
	if e.start.IsZero() {
		ev.At = 0
	}
	e.timeline = append(e.timeline, ev)
	fmt.Printf("[%8s] %-14s %-9s %s\n", ev.At.Round(time.Second), fault, target, detail)
}

func (e *experiment) createDatabase(ctx context.Context) error {
	admin, err := pgx.Connect(ctx, e.cfg.pg)
	if err != nil {
		return err
	}
	defer func() { _ = admin.Close(ctx) }()
	e.dbName = fmt.Sprintf("kairos_chaos_s%d_%d", e.cfg.seed, time.Now().Unix())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{e.dbName}.Sanitize()); err != nil {
		return err
	}
	u, err := withUserDB(e.cfg.pg, userOf(e.cfg.pg), passwordOf(e.cfg.pg), e.dbName)
	if err != nil {
		return err
	}
	sqlDB, err := sql.Open("pgx", u)
	if err != nil {
		return err
	}
	defer func() { _ = sqlDB.Close() }()
	goose.SetBaseFS(db.Migrations)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	if err := goose.UpContext(ctx, sqlDB, "migrations"); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	e.conn, err = pgx.Connect(ctx, u)
	return err
}

func (e *experiment) client(token string) *kairos.Client {
	// Any running node will do; the JWT signing key is shared.
	for _, n := range e.nodes {
		if n.isRunning() {
			return kairos.NewClient(n.url, token, nil)
		}
	}
	return kairos.NewClient(e.nodes[0].url, token, nil)
}

func (e *experiment) setup(ctx context.Context) error {
	specs := []struct {
		name, load, kind string
		queues           map[string]int32
	}{
		{"acme", "orders", "order.process", map[string]int32{"orders": 3, "settlement": 1, "billing": 1, "keyed": 1}},
		{"globex", "reports", "report.build", map[string]int32{"reports": 1}},
	}
	for _, s := range specs {
		anon := e.client("")
		su, err := anon.Auth.Signup(ctx, &v1.SignupRequest{Email: s.name + "@chaos.example", Password: "correct horse battery", TenantName: s.name})
		if err != nil {
			return err
		}
		admin := e.client(su.GetAccessToken())
		t := &chaosTenant{name: s.name, jwt: su.GetAccessToken(), load: s.load, kind: s.kind}
		for q, w := range s.queues {
			req := &v1.CreateQueueRequest{Name: q, Weight: w, BackoffBaseMs: 200, BackoffMaxMs: 2000, DefaultTimeoutSeconds: 10, DefaultMaxAttempts: 8}
			if q == "keyed" {
				req.MaxConcurrency = 3
			}
			if _, err := admin.Queues.CreateQueue(ctx, req); err != nil {
				return fmt.Errorf("queue %s: %w", q, err)
			}
			t.queues = append(t.queues, q)
		}
		k, err := admin.Auth.CreateApiKey(ctx, &v1.CreateApiKeyRequest{Name: "chaos", Scope: v1.ApiKeyScope_API_KEY_SCOPE_WORKER})
		if err != nil {
			return err
		}
		t.workerKey = k.GetSecret()
		if _, err := admin.Cron.CreateSchedule(ctx, &v1.CreateScheduleRequest{
			Name: "tick", Queue: s.load, CronExpr: "* * * * *", Timezone: "UTC", MisfirePolicy: "fire_all",
			JobTemplate: &v1.JobTemplate{Kind: "cron.tick"},
		}); err != nil {
			return fmt.Errorf("cron: %w", err)
		}
		e.tenants = append(e.tenants, t)
	}
	acme := e.client(e.tenants[0].jwt)
	for _, f := range []string{"settlement.json", "dunning.json"} {
		def, err := os.ReadFile(filepath.Join(e.cfg.examples, f))
		if err != nil {
			return err
		}
		if _, err := acme.Workflows.RegisterWorkflow(ctx, &v1.RegisterWorkflowRequest{DefinitionJson: string(def)}); err != nil {
			return fmt.Errorf("register %s: %w", f, err)
		}
	}
	e.note("setup", "all", "2 tenants, 5 queues, 2 cron schedules, 2 workflows")
	return nil
}

func (e *experiment) startWorkers(dir string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	for i := 0; i < e.cfg.workers; i++ {
		t := e.tenants[0]
		if i%5 >= 3 { // 3 of every 5 workers serve acme, 2 serve globex
			t = e.tenants[1]
		}
		id := fmt.Sprintf("worker-%d", i)
		p := &proc{
			name: id, path: self, log: filepath.Join(dir, id+".log"),
			args: []string{"worker", "-url", e.nodes[i%len(e.nodes)].url, "-token", t.workerKey,
				"-queues", joinQueues(t.queues), "-id", id, "-concurrency", "8"},
		}
		if err := p.start(); err != nil {
			return err
		}
		e.workers = append(e.workers, p)
	}
	return nil
}

func joinQueues(qs []string) string {
	out := ""
	for i, q := range qs {
		if i > 0 {
			out += ","
		}
		out += q
	}
	return out
}

// load enqueues at cfg.rate, alternating tenants. Payload choices come from a
// seeded RNG: 4% transient failures that succeed on a later attempt, 1%
// permanent failures, and every 10th acme job is a concurrency-keyed update.
func (e *experiment) load(ctx context.Context) {
	rng := rand.New(rand.NewPCG(e.cfg.seed, 0x10ad))
	tick := time.NewTicker(time.Duration(float64(time.Second) / e.cfg.rate))
	defer tick.Stop()
	clients := map[string]*kairos.Client{}
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		t := e.tenants[i%len(e.tenants)]
		payload := map[string]any{"n": i}
		switch r := rng.IntN(100); {
		case r < 4:
			payload["fail"], payload["fail_until"] = "retry", 1+rng.IntN(2)
		case r == 4:
			payload["fail"] = "permanent"
		}
		req := &v1.EnqueueRequest{Queue: t.load, Kind: t.kind}
		if t == e.tenants[0] && i%10 == 0 {
			req.Queue, req.Kind, req.ConcurrencyKey = "keyed", "keyed.update", "account-"+strconv.Itoa(rng.IntN(5))
		}
		if i%25 == 0 {
			req.IdempotencyKey = fmt.Sprintf("dup-%d", i/50) // every other one is a duplicate
		}
		req.Payload, _ = structpb.NewStruct(payload)
		c := clients[t.name]
		if c == nil {
			c = e.client(t.jwt)
			clients[t.name] = c
		}
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_, err := c.Jobs.Enqueue(cctx, req)
		cancel()
		if err != nil {
			e.enqueueErrors.Add(1)
			clients[t.name] = e.client(t.jwt) // move to a node that is up
			continue
		}
		e.enqueued.Add(1)
	}
}

// workflows starts a settlement and a dunning run every 10 seconds.
func (e *experiment) workflows(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	in, _ := structpb.NewStruct(map[string]any{"retry_delay": "3s"})
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c := e.client(e.tenants[0].jwt)
		for _, name := range []string{"settlement", "dunning"} {
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if _, err := c.Workflows.StartWorkflow(cctx, &v1.StartWorkflowRequest{Name: name, Input: in, FailurePolicy: "continue"}); err == nil {
				e.runsStarted.Add(1)
			}
			cancel()
		}
	}
}

func (e *experiment) runningNodes() []*node {
	var out []*node
	for _, n := range e.nodes {
		if n.isRunning() {
			out = append(out, n)
		}
	}
	return out
}

// faults runs the seeded fault schedule until cfg.duration has elapsed.
func (e *experiment) faults(ctx context.Context) {
	rng := rand.New(rand.NewPCG(e.cfg.seed, 0xfa17))
	end := e.start.Add(e.cfg.duration)
	for {
		wait := time.Duration(15+rng.IntN(20)) * time.Second
		if time.Now().Add(wait).After(end) {
			time.Sleep(time.Until(end))
			return
		}
		time.Sleep(wait)
		ni := rng.IntN(len(e.nodes))
		n := e.nodes[ni]
		roll := rng.IntN(100)
		restartIn := time.Duration(5+rng.IntN(11)) * time.Second
		switch {
		case roll < 30:
			if !n.isRunning() || len(e.runningNodes()) < 2 {
				e.note("kill-node", n.id, "skipped: would leave no live node")
				continue
			}
			n.kill()
			e.note("kill-node", n.id, fmt.Sprintf("kill -9; restart in %v", restartIn))
			e.restarts.Add(1)
			go func() {
				defer e.restarts.Done()
				time.Sleep(restartIn)
				if err := n.start(); err != nil {
					e.note("restart-node", n.id, "failed: "+err.Error())
					return
				}
				e.note("restart-node", n.id, "")
			}()
		case roll < 50:
			if err := n.pause(15 * time.Second); err != nil {
				e.note("pause-node", n.id, "failed: "+err.Error())
				continue
			}
			e.note("pause-node", n.id, "scheduler frozen 15s")
		case roll < 65:
			n.proxy.setLatency(500 * time.Millisecond)
			e.note("db-latency", n.id, "+500ms per chunk for 20s")
			e.restarts.Add(1)
			go func() {
				defer e.restarts.Done()
				time.Sleep(20 * time.Second)
				n.proxy.setLatency(0)
				e.note("db-latency-end", n.id, "")
			}()
		case roll < 80:
			n.proxy.setCut(true)
			e.note("db-cut", n.id, "Postgres link cut for 10s")
			e.restarts.Add(1)
			go func() {
				defer e.restarts.Done()
				time.Sleep(10 * time.Second)
				n.proxy.setCut(false)
				e.note("db-cut-end", n.id, "")
			}()
		default:
			w := e.workers[rng.IntN(len(e.workers))]
			w.kill()
			back := time.Duration(2+rng.IntN(4)) * time.Second
			e.note("kill-worker", w.name, fmt.Sprintf("kill -9 mid-job; restart in %v", back))
			e.restarts.Add(1)
			go func() {
				defer e.restarts.Done()
				time.Sleep(back)
				if err := w.start(); err != nil {
					e.note("restart-worker", w.name, "failed: "+err.Error())
				}
			}()
		}
	}
}

func (e *experiment) heal(ctx context.Context) {
	for _, n := range e.nodes {
		n.proxy.setLatency(0)
		n.proxy.setCut(false)
		if !n.isRunning() {
			_ = n.start()
		}
		_ = n.waitReady(ctx, 30*time.Second)
	}
	for _, w := range e.workers {
		if !w.isRunning() {
			_ = w.start()
		}
	}
}

func (e *experiment) pauseCron(ctx context.Context) {
	for _, t := range e.tenants {
		if _, err := e.client(t.jwt).Cron.PauseSchedule(ctx, &v1.PauseScheduleRequest{Name: "tick"}); err != nil {
			e.note("pause-cron", t.name, "failed: "+err.Error())
		}
	}
}

func (e *experiment) waitQuiescent(ctx context.Context) (bool, time.Duration) {
	start := time.Now()
	for time.Since(start) < e.cfg.quiesce {
		var open int64
		err := e.conn.QueryRow(ctx, `SELECT count(*) FROM jobs
			WHERE state NOT IN ('succeeded','skipped','dead','cancelled') AND NOT (state = 'scheduled' AND run_at > now())`).Scan(&open)
		if err == nil && open == 0 {
			return true, time.Since(start)
		}
		time.Sleep(2 * time.Second)
	}
	return false, time.Since(start)
}

func (e *experiment) stopAll() {
	for _, w := range e.workers {
		w.kill()
	}
	for _, n := range e.nodes {
		n.stop(5 * time.Second)
	}
}
