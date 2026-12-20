package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/shashwatpandeyoffcog/kairos/internal/fairsched"
	"github.com/shashwatpandeyoffcog/kairos/internal/partition"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
)

type bucketState struct {
	rate   int32
	owned  int
	bucket *fairsched.TokenBucket
}

// pushReady adds promoted ready jobs to their DRR flows (flow = queue id; a
// queue belongs to exactly one tenant, so this is the (tenant, queue) flow).
func (s *Scheduler) pushReady(ctx context.Context, counts map[uuid.UUID]int) {
	ids := make([]uuid.UUID, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	limits, err := q.New(s.pool).QueueLimits(ctx, ids)
	if err != nil {
		s.log.Warn("queue limits failed", "err", err)
	}
	s.dmu.Lock()
	defer s.dmu.Unlock()
	for _, l := range limits {
		_ = s.drr.SetWeight(l.ID.String(), int(l.Weight))
		s.updateBucket(l.ID, l.RateLimitPerSec)
	}
	for id, n := range counts {
		s.drr.Push(id.String(), n)
	}
}

// reconcileReady raises DRR backlogs to the real ready counts. Backlogs only
// grow here; a flow found empty at dispatch time is dropped instead.
func (s *Scheduler) reconcileReady(ctx context.Context) {
	pids, _ := s.Owned()
	if len(pids) == 0 {
		return
	}
	qs := q.New(s.pool)
	rows, err := qs.ReadyCounts(ctx, pids)
	if err != nil || len(rows) == 0 {
		return
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.QueueID)
	}
	limits, _ := qs.QueueLimits(ctx, ids)
	woke := false
	s.dmu.Lock()
	for _, l := range limits {
		s.updateBucket(l.ID, l.RateLimitPerSec)
	}
	for _, r := range rows {
		name := r.QueueID.String()
		_ = s.drr.SetWeight(name, int(r.Weight))
		if have := s.drr.Backlog(name); int(r.N) > have {
			s.drr.Push(name, int(r.N)-have)
			woke = true
		}
	}
	s.dmu.Unlock()
	if woke {
		s.wake()
	}
}

// updateBucket sizes a queue's token bucket to rate × owned/64: each node
// enforces its share of the global limit. Error bound: the true global rate
// can exceed the limit by up to one burst per node while ownership moves.
func (s *Scheduler) updateBucket(id uuid.UUID, rate *int32) {
	if rate == nil || *rate <= 0 {
		delete(s.buckets, id)
		return
	}
	pids, _ := s.Owned()
	share := float64(*rate) * float64(len(pids)) / partition.NumPartitions
	if share <= 0 {
		share = 0.001
	}
	burst := share
	if burst < 1 {
		burst = 1
	}
	b, ok := s.buckets[id]
	if !ok {
		s.buckets[id] = &bucketState{rate: *rate, owned: len(pids), bucket: fairsched.NewTokenBucket(share, burst, time.Now())}
		return
	}
	if b.rate != *rate || b.owned != len(pids) {
		b.rate, b.owned = *rate, len(pids)
		b.bucket.SetRate(share, burst)
	}
}

var (
	errNoJob     = errors.New("no ready job")
	errQueueFull = errors.New("queue at max_concurrency or paused")
)

// Dispatch leases up to max jobs for a worker of tenant polling queues,
// choosing flows by weighted DRR. Each lease is its own fenced transaction.
func (s *Scheduler) Dispatch(ctx context.Context, tenant uuid.UUID, queues map[uuid.UUID]bool, workerID string, max int) ([]q.Job, error) {
	if s.draining.Load() || s.paused() {
		return nil, nil
	}
	var out []q.Job
	blocked := map[string]bool{} // full or rate-limited this round
	for len(out) < max {
		s.dmu.Lock()
		name, ok := s.drr.Next(func(n string) bool {
			id, err := uuid.Parse(n)
			if err != nil || !queues[id] || blocked[n] {
				return false
			}
			if b, ok := s.buckets[id]; ok && !b.bucket.Allow(time.Now()) {
				blocked[n] = true
				return false
			}
			return true
		})
		s.dmu.Unlock()
		if !ok {
			break
		}
		qid, _ := uuid.Parse(name)
		job, err := s.leaseOne(ctx, tenant, qid, workerID)
		switch {
		case err == nil:
			out = append(out, job)
		case errors.Is(err, errNoJob):
			s.dmu.Lock()
			s.drr.Drop(name)
			s.dmu.Unlock()
		case errors.Is(err, errQueueFull):
			blocked[name] = true
			s.dmu.Lock()
			s.drr.Cancel(name) // give back the unit Next consumed
			s.dmu.Unlock()
		default:
			s.dmu.Lock()
			s.drr.Cancel(name)
			s.dmu.Unlock()
			if errors.Is(err, errFenced) {
				continue
			}
			return out, err
		}
	}
	return out, nil
}

func (s *Scheduler) leaseOne(ctx context.Context, tenant, queue uuid.UUID, workerID string) (q.Job, error) {
	pids, _ := s.Owned()
	if len(pids) == 0 {
		return q.Job{}, errNoJob
	}
	var exclude []uuid.UUID
	for tries := 0; tries < 5; tries++ {
		cand, err := q.New(s.pool).LeaseCandidate(ctx, q.LeaseCandidateParams{
			TenantID: tenant, QueueID: queue, PartitionIds: pids, Exclude: exclude,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return q.Job{}, errNoJob
		}
		if err != nil {
			return q.Job{}, err
		}
		var job q.Job
		err = s.fencedTx(ctx, cand.PartitionID, func(qs *q.Queries, epoch int64) error {
			if _, err := qs.TakeQueueSlot(ctx, queue); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return errQueueFull
				}
				return err
			}
			var err error
			job, err = qs.LeaseJob(ctx, q.LeaseJobParams{WorkerID: &workerID, Epoch: &epoch, ID: cand.ID})
			if errors.Is(err, pgx.ErrNoRows) {
				return errRaced
			}
			if err != nil {
				return err
			}
			if err := qs.InsertAttempt(ctx, q.InsertAttemptParams{JobID: job.ID, Attempt: job.Attempts, TenantID: job.TenantID,
				WorkerID: workerID, NodeID: s.cfg.NodeID, Epoch: epoch}); err != nil {
				return err
			}
			ready := q.JobStateReady
			return qs.InsertJobEvent(ctx, q.InsertJobEventParams{TenantID: job.TenantID, JobID: job.ID,
				FromState: q.NullJobState{JobState: ready, Valid: true}, ToState: q.JobStateLeased,
				NodeID: &s.cfg.NodeID, Epoch: &epoch, WorkerID: &workerID, Actor: s.actorName()})
		})
		var pgErr *pgconn.PgError
		switch {
		case err == nil:
			s.Metrics.Dispatched.Add(1)
			s.Metrics.ScheduleToStartNanos.Add(int64(time.Since(job.RunAt)))
			s.Metrics.ScheduleToStartCount.Add(1)
			return job, nil
		case errors.Is(err, errRaced):
			exclude = append(exclude, cand.ID)
		case errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "jobs_one_per_key":
			// jobs_one_per_key: another job with this concurrency key is leased
			// (possibly on another node). Skip it and try the next candidate.
			exclude = append(exclude, cand.ID)
		default:
			return q.Job{}, err
		}
	}
	return q.Job{}, errNoJob
}

var errRaced = errors.New("candidate changed state")
