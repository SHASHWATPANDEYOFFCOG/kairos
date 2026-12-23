package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/ai/triage"
	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

// RunAIWorker processes _ai.triage jobs in-process until ctx ends. It leases
// them through the scheduler like any worker (so fairness, leases, retries
// and fencing all apply) and reports results through the same Complete/Fail
// paths. schedPool (kairos_scheduler) is used only to find which tenants have
// triage queues; all triage work runs as kairos_api under RLS.
func RunAIWorker(ctx context.Context, c Config, schedPool *pgxpool.Pool, nodeID string) {
	if c.AI == nil || c.Sched == nil {
		return
	}
	ws := &WorkerServer{pool: c.Pool, sched: c.Sched, log: c.Log}
	deps := triage.Deps{Pool: c.Pool, Gateway: c.AI.Gateway, Embedder: c.AI.Embedder, Log: c.Log}
	workerID := "kairos-ai@" + nodeID
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		signal := c.Sched.WorkSignal()
		var queues []q.ActiveTriageQueuesRow
		err := tenancy.Tx(ctx, schedPool, tenancy.Scope{}, func(qs *q.Queries) error {
			var err error
			queues, err = qs.ActiveTriageQueues(ctx)
			return err
		})
		if err != nil && ctx.Err() == nil {
			c.Log.Warn("ai worker: listing triage queues failed", "err", err)
		}
		byTenant := map[uuid.UUID]map[uuid.UUID]bool{}
		for _, r := range queues {
			if byTenant[r.TenantID] == nil {
				byTenant[r.TenantID] = map[uuid.UUID]bool{}
			}
			byTenant[r.TenantID][r.ID] = true
		}
		for tenant, set := range byTenant {
			free := cap(sem) - len(sem)
			if free == 0 {
				break
			}
			leased, err := c.Sched.Dispatch(ctx, tenant, set, workerID, free)
			if err != nil {
				c.Log.Warn("ai worker: dispatch failed", "err", err)
				continue
			}
			for _, j := range leased {
				sem <- struct{}{}
				wg.Add(1)
				go func(j q.Job) {
					defer func() { <-sem; wg.Done() }()
					runTriageJob(ctx, ws, deps, workerID, j)
				}(j)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-signal:
		case <-time.After(2 * time.Second):
		}
	}
}

func runTriageJob(ctx context.Context, ws *WorkerServer, deps triage.Deps, workerID string, j q.Job) {
	actor := "system:ai"
	pctx := tenancy.With(ctx, tenancy.Principal{TenantID: j.TenantID, Role: auth.RoleDeveloper, Scope: auth.ScopeFull, Actor: actor})
	var payload struct {
		JobID string `json:"job_id"`
	}
	err := json.Unmarshal(j.Payload, &payload)
	target, perr := uuid.Parse(payload.JobID)
	if err == nil && perr != nil {
		err = perr
	}
	if err == nil {
		rctx, cancel := context.WithTimeout(pctx, time.Duration(j.TimeoutS)*time.Second)
		err = triage.Run(rctx, deps, j.TenantID, target)
		cancel()
	} else {
		err = triage.Permanent{Err: errors.New("malformed triage payload")}
	}
	if err == nil {
		if _, cerr := ws.Complete(pctx, &v1.CompleteRequest{JobId: j.ID.String(), LeaseToken: int64(j.Attempts), WorkerId: workerID}); cerr != nil {
			deps.Log.Warn("ai worker: complete failed", "job_id", j.ID, "err", cerr)
		}
		return
	}
	var perm triage.Permanent
	retryable := !errors.As(err, &perm)
	deps.Log.Info("triage failed", "job_id", j.ID, "target", payload.JobID, "retryable", retryable, "err", err)
	if _, ferr := ws.Fail(pctx, &v1.FailRequest{JobId: j.ID.String(), LeaseToken: int64(j.Attempts), WorkerId: workerID,
		Error: err.Error(), Retryable: retryable}); ferr != nil {
		deps.Log.Warn("ai worker: fail failed", "job_id", j.ID, "err", ferr)
	}
}
