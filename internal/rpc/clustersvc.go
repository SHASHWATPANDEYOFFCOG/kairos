package rpc

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

// ClusterServer implements kairos.v1.ClusterService. Nodes, partitions and
// cluster events are global (no tenant column); due counts are RLS-scoped.
type ClusterServer struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

func (s *ClusterServer) ListNodes(ctx context.Context, _ *v1.ListNodesRequest) (*v1.ListNodesResponse, error) {
	p := principal(ctx)
	resp := &v1.ListNodesResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		rows, err := qs.ListNodes(ctx)
		for _, n := range rows {
			resp.Nodes = append(resp.Nodes, &v1.Node{Id: n.ID, RpcAddress: n.RpcAddress, StartedAt: timestamppb.New(n.StartedAt),
				HeartbeatAt: timestamppb.New(n.HeartbeatAt), Live: n.Live, PartitionsOwned: n.Owned})
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "nodes")
	}
	return resp, nil
}

func (s *ClusterServer) ListPartitions(ctx context.Context, _ *v1.ListPartitionsRequest) (*v1.ListPartitionsResponse, error) {
	p := principal(ctx)
	resp := &v1.ListPartitionsResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		rows, err := qs.ListPartitions(ctx)
		for _, r := range rows {
			resp.Partitions = append(resp.Partitions, &v1.Partition{Id: int32(r.ID), OwnerNode: str(r.OwnerNode), Epoch: r.Epoch,
				LeaseExpiresAt: tsPtr(r.LeaseExpiresAt), DueCount: r.Due})
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "partitions")
	}
	return resp, nil
}

func (s *ClusterServer) ListClusterEvents(ctx context.Context, req *v1.ListClusterEventsRequest) (*v1.ListClusterEventsResponse, error) {
	p := principal(ctx)
	since := time.Now().Add(-time.Hour)
	if req.GetSince() != nil {
		since = req.GetSince().AsTime()
	}
	limit := req.GetLimit()
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	resp := &v1.ListClusterEventsResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		rows, err := qs.ListClusterEvents(ctx, q.ListClusterEventsParams{Since: since, MaxRows: limit})
		for _, e := range rows {
			ev := &v1.ClusterEvent{Id: e.ID, Kind: e.Kind, NodeId: str(e.NodeID), Detail: string(e.Detail), At: timestamppb.New(e.At)}
			if e.PartitionID != nil {
				ev.PartitionId = int32(*e.PartitionID)
			}
			if e.Epoch != nil {
				ev.Epoch = *e.Epoch
			}
			resp.Events = append(resp.Events, ev)
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "cluster events")
	}
	return resp, nil
}

func (s *ClusterServer) ListWorkers(ctx context.Context, _ *v1.ListWorkersRequest) (*v1.ListWorkersResponse, error) {
	p := principal(ctx)
	resp := &v1.ListWorkersResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		rows, err := qs.ListWorkers(ctx, p.TenantID)
		for _, w := range rows {
			resp.Workers = append(resp.Workers, &v1.Worker{Id: w.ID, Queues: w.Queues, Sdk: w.Sdk, SdkVersion: w.SdkVersion,
				LastSeenAt: timestamppb.New(w.LastSeenAt), Live: w.Live, Inflight: w.Inflight})
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "workers")
	}
	return resp, nil
}
