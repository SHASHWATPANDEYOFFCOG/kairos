package scheduler

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shashwatpandeyoffcog/kairos/internal/partition"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
)

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// membershipLoop heartbeats the node row and manages partition leases every
// RenewEvery (architecture §6.1): renew what we own and still want, release what we
// own but no longer want, acquire what we want and is free or expired.
func (s *Scheduler) membershipLoop(ctx context.Context) {
	for {
		if !s.paused() {
			s.manageOnce(ctx)
		}
		if !s.sleepOrDone(ctx, s.cfg.RenewEvery) {
			return
		}
	}
}

func (s *Scheduler) manageOnce(ctx context.Context) {
	qs := q.New(s.pool)
	ttl := int32(s.cfg.LeaseTTL / time.Second)
	if err := qs.HeartbeatNode(ctx, q.HeartbeatNodeParams{ID: s.cfg.NodeID, RpcAddress: s.cfg.RPCAddr, StartedAt: s.started}); err != nil {
		s.log.Warn("heartbeat failed", "err", err)
		return // without a heartbeat we can't trust the live set; leases will lapse locally
	}
	live, err := qs.LiveNodes(ctx)
	if err != nil {
		s.log.Warn("live nodes failed", "err", err)
		return
	}
	desired := map[int16]bool{}
	for _, p := range partition.Desired(s.cfg.NodeID, live) {
		desired[int16(p)] = true
	}

	s.mu.Lock()
	snapshot := make(map[int16]owned, len(s.parts))
	for p, o := range s.parts {
		snapshot[p] = o
	}
	s.mu.Unlock()

	for p, o := range snapshot {
		if !desired[p] {
			n, err := qs.ReleasePartition(ctx, q.ReleasePartitionParams{ID: p, OwnerNode: &s.cfg.NodeID, Epoch: o.epoch})
			s.dropPartition(p)
			if err == nil && n == 1 {
				s.clusterEvent(ctx, "partition_released", &p, &o.epoch, map[string]any{"reason": "rebalance"})
			}
			continue
		}
		sent := time.Now()
		n, err := qs.RenewPartition(ctx, q.RenewPartitionParams{TtlSeconds: ttl, ID: p, OwnerNode: &s.cfg.NodeID, Epoch: o.epoch})
		if err != nil {
			continue // transient: the local safety deadline decides whether we may still act
		}
		if n == 0 {
			s.Metrics.LeaseLosses.Add(1)
			s.dropPartition(p)
			s.clusterEvent(ctx, "partition_renew_failed", &p, &o.epoch, nil)
			continue
		}
		s.mu.Lock()
		if cur, ok := s.parts[p]; ok && cur.epoch == o.epoch {
			cur.lastRenew = sent
			s.parts[p] = cur
		}
		s.mu.Unlock()
	}

	acquired := false
	for p := range desired {
		if _, ok := snapshot[p]; ok {
			continue
		}
		sent := time.Now()
		epoch, err := qs.AcquirePartition(ctx, q.AcquirePartitionParams{OwnerNode: &s.cfg.NodeID, TtlSeconds: ttl, ID: p})
		if err != nil {
			continue // owned by someone else (no rows) or transient
		}
		s.mu.Lock()
		s.parts[p] = owned{epoch: epoch, lastRenew: sent}
		s.mu.Unlock()
		s.Metrics.LeaseAcquisitions.Add(1)
		s.clusterEvent(ctx, "partition_acquired", &p, &epoch, nil)
		acquired = true
	}
	if acquired {
		select {
		case s.refillNow <- struct{}{}:
		default:
		}
	}
}
