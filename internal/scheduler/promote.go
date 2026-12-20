package scheduler

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/shashwatpandeyoffcog/kairos/internal/jobs"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
)

// promoteLoop advances the timing wheel every tick and promotes expired
// timers: scheduled → ready (task/branch), → succeeded (sleep nodes, no
// worker involved), or → cancelled (deadline passed). Fenced per partition.
func (s *Scheduler) promoteLoop(ctx context.Context) {
	t := time.NewTicker(s.cfg.WheelTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if s.paused() {
				continue
			}
			s.wmu.Lock()
			ids := s.wheel.Advance(now)
			byPart := map[int16][]uuid.UUID{}
			for _, id := range ids {
				p := s.wheelPart[id]
				delete(s.wheelPart, id)
				byPart[p] = append(byPart[p], id)
			}
			s.wmu.Unlock()
			for p, ids := range byPart {
				s.promote(ctx, p, ids)
			}
		}
	}
}

func (s *Scheduler) promote(ctx context.Context, p int16, ids []uuid.UUID) {
	var readyQueues map[uuid.UUID]int
	err := s.fencedTx(ctx, p, func(qs *q.Queries, epoch int64) error {
		readyQueues = map[uuid.UUID]int{}
		rows, err := qs.PromoteJobs(ctx, q.PromoteJobsParams{PartitionID: p, Ids: ids})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		ev := q.InsertEventsParams{FromState: q.JobStateScheduled, NodeID: s.cfg.NodeID, Epoch: epoch, Actor: s.actorName()}
		for _, r := range rows {
			ev.TenantIds = append(ev.TenantIds, r.TenantID)
			ev.JobIds = append(ev.JobIds, r.ID)
			ev.ToStates = append(ev.ToStates, string(r.State))
			if r.State == q.JobStateReady {
				readyQueues[r.QueueID]++
			}
		}
		if err := qs.InsertEvents(ctx, ev); err != nil {
			return err
		}
		a := jobs.Actor{Name: s.actorName(), Node: &s.cfg.NodeID, Epoch: &epoch}
		var due []jobs.Due
		for _, r := range rows {
			if r.State == q.JobStateReady {
				continue
			}
			d, err := jobs.AfterTerminal(ctx, qs, q.Job{ID: r.ID, TenantID: r.TenantID, State: r.State,
				NodeKind: r.NodeKind, WorkflowRunID: r.WorkflowRunID}, a)
			if err != nil {
				return err
			}
			due = append(due, d...)
		}
		s.Metrics.Promoted.Add(int64(len(rows)))
		return jobs.Notify(ctx, qs, due)
	})
	if err != nil {
		if err != errFenced {
			s.log.Warn("promote failed", "partition", p, "err", err)
			// put them back so a transient error doesn't strand jobs until the next refill
			s.wmu.Lock()
			for _, id := range ids {
				if s.wheel.Add(id, time.Now().Add(time.Second)) {
					s.wheelPart[id] = p
				}
			}
			s.wmu.Unlock()
		}
		return
	}
	if len(readyQueues) > 0 {
		s.pushReady(ctx, readyQueues)
		s.wake()
	}
}

// refillLoop loads the next horizon of scheduled jobs for owned partitions
// every RefillEvery and right after acquiring partitions. It also reconciles
// the DRR backlog with the ready counts in the database.
func (s *Scheduler) refillLoop(ctx context.Context) {
	t := time.NewTicker(s.cfg.RefillEvery)
	defer t.Stop()
	reconcile := time.NewTicker(time.Second)
	defer reconcile.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.refillNow:
		case <-reconcile.C:
			if !s.paused() {
				s.reconcileReady(ctx)
			}
			continue
		}
		if s.paused() {
			continue
		}
		s.refill(ctx)
		s.reconcileReady(ctx)
	}
}

func (s *Scheduler) refill(ctx context.Context) {
	pids, _ := s.Owned()
	if len(pids) == 0 {
		return
	}
	rows, err := q.New(s.pool).DueJobs(ctx, q.DueJobsParams{
		PartitionIds: pids, Horizon: time.Now().Add(s.cfg.WheelHorizon - s.cfg.WheelTick), MaxRows: s.cfg.MaxDueRefills,
	})
	if err != nil {
		s.log.Warn("refill failed", "err", err)
		return
	}
	s.wmu.Lock()
	for _, r := range rows {
		if s.wheel.Add(r.ID, r.RunAt) {
			s.wheelPart[r.ID] = r.PartitionID
		}
	}
	s.wmu.Unlock()
}

// listenLoop receives NOTIFY kairos_due so newly scheduled jobs reach the
// wheel within one tick instead of waiting for the next refill.
func (s *Scheduler) listenLoop(ctx context.Context) {
	for ctx.Err() == nil {
		conn, err := s.pool.Acquire(ctx)
		if err != nil {
			s.sleepOrDone(ctx, time.Second)
			continue
		}
		if _, err := conn.Exec(ctx, "LISTEN kairos_due"); err != nil {
			conn.Release()
			s.sleepOrDone(ctx, time.Second)
			continue
		}
		for {
			n, err := conn.Conn().WaitForNotification(ctx)
			if err != nil {
				break
			}
			s.onDue(n.Payload)
		}
		// The connection may be mid-LISTEN; destroy it rather than return it to the pool.
		_ = conn.Conn().Close(context.Background())
		conn.Release()
		if !s.sleepOrDone(ctx, 200*time.Millisecond) {
			return
		}
	}
}

func (s *Scheduler) onDue(payload string) {
	parts := strings.SplitN(payload, ":", 3)
	if len(parts) != 3 {
		return
	}
	pi, err1 := strconv.Atoi(parts[0])
	id, err2 := uuid.Parse(parts[1])
	ms, err3 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return
	}
	p := int16(pi)
	if _, ok := s.epochOf(p); !ok {
		return
	}
	s.wmu.Lock()
	if s.wheel.Add(id, time.UnixMilli(ms)) {
		s.wheelPart[id] = p
	}
	s.wmu.Unlock()
}
