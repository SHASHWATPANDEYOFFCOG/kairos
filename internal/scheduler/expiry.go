package scheduler

import (
	"context"
	"time"

	"github.com/shashwatpandeyoffcog/kairos/internal/jobs"
	"github.com/shashwatpandeyoffcog/kairos/internal/leases"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
)

// expiryLoop returns expired job leases to scheduled with backoff, or marks
// them dead/cancelled (architecture §6.5). Each partition is its own fenced tx.
func (s *Scheduler) expiryLoop(ctx context.Context) {
	for s.sleepOrDone(ctx, s.cfg.ExpiryEvery) {
		if s.paused() {
			continue
		}
		pids, _ := s.Owned()
		for _, p := range pids {
			if err := s.expirePartition(ctx, p); err != nil && err != errFenced {
				s.log.Warn("lease expiry failed", "partition", p, "err", err)
			}
		}
	}
}

func (s *Scheduler) expirePartition(ctx context.Context, p int16) error {
	return s.fencedTx(ctx, p, func(qs *q.Queries, epoch int64) error {
		rows, err := qs.ExpiredLeases(ctx, p)
		if err != nil || len(rows) == 0 {
			return err
		}
		a := jobs.Actor{Name: s.actorName(), Node: &s.cfg.NodeID, Epoch: &epoch}
		var due []jobs.Due
		for _, r := range rows {
			s.rndMu.Lock()
			delay := leases.Backoff(int(r.Attempts), time.Duration(r.BackoffBaseMs)*time.Millisecond,
				time.Duration(r.BackoffMaxMs)*time.Millisecond, s.rnd)
			s.rndMu.Unlock()
			next := time.Now().Add(delay)
			state := q.JobStateScheduled
			switch leases.Decide(int(r.Attempts), int(r.MaxAttempts), true, r.DeadlineAt, next) {
			case leases.Dead:
				state = q.JobStateDead
			case leases.Cancel:
				state = q.JobStateCancelled
			}
			job, err := qs.ExpireLease(ctx, q.ExpireLeaseParams{State: state, RunAt: next, ID: r.ID})
			if err != nil {
				return err
			}
			if err := qs.SchedulerDecrementInflight(ctx, r.QueueID); err != nil {
				return err
			}
			msg := "lease expired"
			if err := qs.SchedulerFinishAttempt(ctx, q.SchedulerFinishAttemptParams{Outcome: jobs.Ptr("lease_expired"),
				Error: &msg, JobID: r.ID, Attempt: r.Attempts}); err != nil {
				return err
			}
			leased := q.JobStateLeased
			if err := jobs.Event(ctx, qs, r.TenantID, r.ID, &leased, state, a); err != nil {
				return err
			}
			if state == q.JobStateScheduled {
				due = append(due, jobs.Due{ID: job.ID, Partition: job.PartitionID, RunAt: job.RunAt})
				continue
			}
			d, err := jobs.AfterTerminal(ctx, qs, job, a)
			if err != nil {
				return err
			}
			due = append(due, d...)
		}
		s.Metrics.LeasesExpired.Add(int64(len(rows)))
		return jobs.Notify(ctx, qs, due)
	})
}
