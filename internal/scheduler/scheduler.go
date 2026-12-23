// Package scheduler runs the partition-owned loops of one kairos-server node
// (architecture §3 "Inside one node"): membership heartbeats, partition leases,
// the timing wheel that promotes due jobs, weighted-fair dispatch to polling
// workers, lease expiry, and the cron firer.
//
// All of it uses the kairos_scheduler pool (BYPASSRLS). Every write that
// depends on owning a partition runs in a transaction that first takes
// FencePartition (a FOR SHARE lock that only matches this node's current
// epoch), so a node that has lost a partition writes nothing to it.
package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/fairsched"
	"github.com/shashwatpandeyoffcog/kairos/internal/partition"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/timingwheel"
)

// Config holds the tunables from architecture §11.
type Config struct {
	NodeID        string
	RPCAddr       string
	LeaseTTL      time.Duration // PARTITION_LEASE_SECONDS (10 s)
	RenewEvery    time.Duration // PARTITION_RENEW_SECONDS (2 s)
	SafetyMargin  time.Duration // 2 s
	WheelTick     time.Duration // WHEEL_TICK_MS (100 ms)
	WheelHorizon  time.Duration // WHEEL_HORIZON_SECONDS (60 s)
	RefillEvery   time.Duration // 5 s
	ExpiryEvery   time.Duration // 1 s
	CronEvery     time.Duration // 1 s
	DRRQuantum    int
	MaxDueRefills int32
}

// Defaults fills unset fields with the documented values.
func (c Config) Defaults() Config {
	set := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	set(&c.LeaseTTL, 10*time.Second)
	set(&c.RenewEvery, 2*time.Second)
	set(&c.SafetyMargin, 2*time.Second)
	set(&c.WheelTick, 100*time.Millisecond)
	set(&c.WheelHorizon, 60*time.Second)
	set(&c.RefillEvery, 5*time.Second)
	set(&c.ExpiryEvery, time.Second)
	set(&c.CronEvery, time.Second)
	if c.DRRQuantum == 0 {
		c.DRRQuantum = 1
	}
	if c.MaxDueRefills == 0 {
		c.MaxDueRefills = 10000
	}
	return c
}

type owned struct {
	epoch     int64
	lastRenew time.Time // monotonic reading taken *before* the renew was sent
}

// Metrics are plain counters exported on /metrics.
type Metrics struct {
	LeaseAcquisitions    atomic.Int64
	LeaseLosses          atomic.Int64
	FencedRejections     atomic.Int64
	Promoted             atomic.Int64
	Dispatched           atomic.Int64
	LeasesExpired        atomic.Int64
	CronFires            atomic.Int64
	ScheduleToStartNanos atomic.Int64 // sum, with ScheduleToStartCount
	ScheduleToStartCount atomic.Int64
}

// Scheduler is one node's scheduling engine.
type Scheduler struct {
	cfg     Config
	pool    *pgxpool.Pool
	log     *slog.Logger
	started time.Time
	Metrics Metrics

	mu    sync.Mutex
	parts map[int16]owned

	wmu       sync.Mutex
	wheel     *timingwheel.Wheel[uuid.UUID]
	wheelPart map[uuid.UUID]int16

	dmu     sync.Mutex
	drr     *fairsched.Scheduler
	buckets map[uuid.UUID]*bucketState

	sigmu  sync.Mutex
	signal chan struct{}

	draining atomic.Bool
	rnd      *rand.Rand
	rndMu    sync.Mutex

	// pause, when set, makes every loop sleep: chaosctl uses it to simulate a
	// stop-the-world pause (GC, VM freeze) inside a live process.
	pausedUntil atomic.Int64

	refillNow chan struct{}
}

// New builds a scheduler; call Run to start it.
func New(cfg Config, pool *pgxpool.Pool, log *slog.Logger) *Scheduler {
	cfg = cfg.Defaults()
	now := time.Now()
	return &Scheduler{
		cfg: cfg, pool: pool, log: log.With("component", "scheduler"), started: now,
		parts:     map[int16]owned{},
		wheel:     timingwheel.New[uuid.UUID](cfg.WheelTick, int(cfg.WheelHorizon/cfg.WheelTick), now),
		wheelPart: map[uuid.UUID]int16{},
		drr:       fairsched.New(cfg.DRRQuantum),
		buckets:   map[uuid.UUID]*bucketState{},
		signal:    make(chan struct{}),
		rnd:       rand.New(rand.NewPCG(uint64(now.UnixNano()), 0x6b616972)),
		refillNow: make(chan struct{}, 1),
	}
}

// NodeID returns this node's id.
func (s *Scheduler) NodeID() string { return s.cfg.NodeID }

// Run starts every loop and blocks until ctx ends, then releases partitions.
func (s *Scheduler) Run(ctx context.Context) error {
	s.clusterEvent(ctx, "node_joined", nil, nil, nil)
	var wg sync.WaitGroup
	loops := []func(context.Context){s.membershipLoop, s.promoteLoop, s.refillLoop, s.listenLoop, s.expiryLoop, s.cronLoop}
	for _, l := range loops {
		wg.Add(1)
		go func() { defer wg.Done(); l(ctx) }()
	}
	<-ctx.Done()
	wg.Wait()
	s.shutdown()
	return nil
}

// Drain stops dispatching new work (SIGTERM, architecture §8 "Deploy").
func (s *Scheduler) Drain() { s.draining.Store(true) }

// Pause simulates a stop-the-world pause of d (chaos only).
func (s *Scheduler) Pause(d time.Duration) { s.pausedUntil.Store(time.Now().Add(d).UnixNano()) }

func (s *Scheduler) paused() bool { return time.Now().UnixNano() < s.pausedUntil.Load() }

func (s *Scheduler) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	qs := q.New(s.pool)
	s.mu.Lock()
	parts := s.parts
	s.parts = map[int16]owned{}
	s.mu.Unlock()
	for p, o := range parts {
		if n, err := qs.ReleasePartition(ctx, q.ReleasePartitionParams{ID: p, OwnerNode: &s.cfg.NodeID, Epoch: o.epoch}); err == nil && n == 1 {
			s.clusterEvent(ctx, "partition_released", &p, &o.epoch, map[string]any{"reason": "shutdown"})
		}
	}
	_ = qs.RemoveNode(ctx, s.cfg.NodeID)
	s.clusterEvent(ctx, "node_left", nil, nil, nil)
}

// Owned returns the partitions this node may act on right now: those whose
// local safety deadline (last renew + TTL − margin, monotonic) has not passed.
func (s *Scheduler) Owned() ([]int16, map[int16]int64) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]int16, 0, len(s.parts))
	epochs := make(map[int16]int64, len(s.parts))
	for p, o := range s.parts {
		if partition.StillValid(now, o.lastRenew, s.cfg.LeaseTTL, s.cfg.SafetyMargin) {
			ids = append(ids, p)
			epochs[p] = o.epoch
		}
	}
	return ids, epochs
}

func (s *Scheduler) epochOf(p int16) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.parts[p]
	if !ok || !partition.StillValid(time.Now(), o.lastRenew, s.cfg.LeaseTTL, s.cfg.SafetyMargin) {
		return 0, false
	}
	return o.epoch, true
}

// dropPartition forgets a partition (lost lease or fenced rejection) and its timers.
func (s *Scheduler) dropPartition(p int16) {
	s.mu.Lock()
	delete(s.parts, p)
	s.mu.Unlock()
	s.wmu.Lock()
	for id, wp := range s.wheelPart {
		if wp == p {
			s.wheel.Remove(id)
			delete(s.wheelPart, id)
		}
	}
	s.wmu.Unlock()
}

var errFenced = errors.New("scheduler: fenced write rejected (partition epoch moved on)")

// fencedTx runs fn in a transaction guarded by FencePartition.
func (s *Scheduler) fencedTx(ctx context.Context, p int16, fn func(qs *q.Queries, epoch int64) error) error {
	epoch, ok := s.epochOf(p)
	if !ok {
		return errFenced
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qs := q.New(tx)
	if _, err := qs.FencePartition(ctx, q.FencePartitionParams{ID: p, OwnerNode: &s.cfg.NodeID, Epoch: epoch}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			s.Metrics.FencedRejections.Add(1)
			s.log.Warn("fenced write rejected; dropping partition", "partition", p, "epoch", epoch)
			s.dropPartition(p)
			return errFenced
		}
		return err
	}
	if err := fn(qs, epoch); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Scheduler) actorName() string { return "scheduler:" + s.cfg.NodeID }

// WorkSignal returns a channel closed the next time jobs become ready here.
func (s *Scheduler) WorkSignal() <-chan struct{} {
	s.sigmu.Lock()
	defer s.sigmu.Unlock()
	return s.signal
}

func (s *Scheduler) wake() {
	s.sigmu.Lock()
	close(s.signal)
	s.signal = make(chan struct{})
	s.sigmu.Unlock()
}

func (s *Scheduler) clusterEvent(ctx context.Context, kind string, p *int16, epoch *int64, detail map[string]any) {
	var b []byte
	if detail != nil {
		b, _ = jsonMarshal(detail)
	}
	if err := q.New(s.pool).InsertClusterEvent(ctx, q.InsertClusterEventParams{
		Kind: kind, PartitionID: p, NodeID: &s.cfg.NodeID, Epoch: epoch, Detail: b,
	}); err != nil {
		s.log.Warn("cluster event write failed", "kind", kind, "err", err)
	}
}

func (s *Scheduler) sleepOrDone(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
