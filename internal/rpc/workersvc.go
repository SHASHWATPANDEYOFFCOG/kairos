package rpc

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1/kairosv1connect"
	"github.com/shashwatpandeyoffcog/kairos/internal/jobs"
	"github.com/shashwatpandeyoffcog/kairos/internal/leases"
	"github.com/shashwatpandeyoffcog/kairos/internal/scheduler"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

// MaxPollDuration bounds one Poll stream (architecture §5: the SDK reconnects).
var MaxPollDuration = 60 * time.Second

// WorkerServer implements kairos.v1.WorkerService.
type WorkerServer struct {
	pool  *pgxpool.Pool
	sched *scheduler.Scheduler
	log   *slog.Logger
}

func workerActor(id string) jobs.Actor {
	return jobs.Actor{Name: "worker:" + id, Worker: &id}
}

func (s *WorkerServer) Poll(ctx context.Context, req *v1.PollRequest, stream kairosv1connect.WorkerServicePollServerStream) error {
	p := principal(ctx)
	if req.GetWorkerId() == "" || len(req.GetWorkerId()) > 200 || len(req.GetQueues()) == 0 {
		return newErr(ctx, connect.CodeInvalidArgument, "worker_id and at least one queue are required")
	}
	capacity := int(req.GetCapacity())
	if capacity <= 0 || capacity > 1000 {
		capacity = 1
	}
	var queues []q.Queue
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var err error
		if queues, err = qs.QueuesByNames(ctx, q.QueuesByNamesParams{TenantID: p.TenantID, Names: req.GetQueues()}); err != nil {
			return err
		}
		return qs.UpsertWorker(ctx, q.UpsertWorkerParams{ID: req.GetWorkerId(), TenantID: p.TenantID, Queues: req.GetQueues(),
			Sdk: orStr(req.GetSdk(), "unknown"), SdkVersion: orStr(req.GetSdkVersion(), "0")})
	})
	if err != nil {
		return dbErr(ctx, s.log, err, "poll")
	}
	if len(queues) == 0 {
		return newErr(ctx, connect.CodeNotFound, "none of the requested queues exist")
	}
	set := make(map[uuid.UUID]bool, len(queues))
	names := make(map[uuid.UUID]string, len(queues))
	for _, qu := range queues {
		set[qu.ID] = true
		names[qu.ID] = qu.Name
	}
	if err := stream.SendHeaders(); err != nil {
		return err
	}
	deadline := time.NewTimer(MaxPollDuration)
	defer deadline.Stop()
	sent := 0
	for sent < capacity {
		signal := s.sched.WorkSignal()
		leased, err := s.sched.Dispatch(ctx, p.TenantID, set, req.GetWorkerId(), capacity-sent)
		if err != nil {
			s.log.Warn("dispatch failed", "err", err, "request_id", requestID(ctx))
		}
		for _, j := range leased {
			t := &v1.Task{JobId: j.ID.String(), Kind: j.Kind, Payload: jsonToStruct(j.Payload), Attempt: j.Attempts,
				LeaseExpiresAt: tsPtr(j.LeaseExpiresAt), IdempotencyKey: str(j.IdempotencyKey), LeaseToken: int64(j.Attempts),
				Traceparent: str(j.Traceparent), Queue: names[j.QueueID], TimeoutSeconds: j.TimeoutS, TenantId: j.TenantID.String()}
			if err := stream.Send(&v1.PollResponse{Task: t}); err != nil {
				return nil // client went away; the lease expires and the job retries (at-least-once)
			}
			sent++
		}
		if sent >= capacity {
			break
		}
		select {
		case <-ctx.Done():
			return nil
		case <-deadline.C:
			return nil
		case <-signal:
		case <-time.After(time.Second):
		}
	}
	return nil
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func (s *WorkerServer) Heartbeat(ctx context.Context, req *v1.HeartbeatRequest) (*v1.HeartbeatResponse, error) {
	p := principal(ctx)
	resp := &v1.HeartbeatResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		for _, l := range req.GetLeases() {
			id, err := uuid.Parse(l.GetJobId())
			if err != nil {
				resp.LostJobIds = append(resp.LostJobIds, l.GetJobId())
				continue
			}
			_, err = qs.ExtendLease(ctx, q.ExtendLeaseParams{TenantID: p.TenantID, ID: id, LeaseToken: int32(l.GetLeaseToken())})
			if errors.Is(err, pgx.ErrNoRows) {
				resp.LostJobIds = append(resp.LostJobIds, l.GetJobId())
				continue
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "heartbeat")
	}
	return resp, nil
}

var errStaleLease = errors.New("stale lease token")

func (s *WorkerServer) Complete(ctx context.Context, req *v1.CompleteRequest) (*v1.CompleteResponse, error) {
	p := principal(ctx)
	id, err := parseID(ctx, req.GetJobId(), "job_id")
	if err != nil {
		return nil, err
	}
	result, err := structToJSON(req.GetResult())
	if err != nil || len(result) > maxPayloadBytes {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "result must be JSON under 256 KB")
	}
	worker := orStr(req.GetWorkerId(), "unknown")
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		job, err := qs.CompleteJob(ctx, q.CompleteJobParams{Result: result, TenantID: p.TenantID, ID: id, LeaseToken: int32(req.GetLeaseToken())})
		if errors.Is(err, pgx.ErrNoRows) {
			return errStaleLease
		}
		if err != nil {
			return err
		}
		if err := qs.DecrementInflight(ctx, job.QueueID); err != nil {
			return err
		}
		if err := qs.FinishAttempt(ctx, q.FinishAttemptParams{Outcome: jobs.Ptr("succeeded"), JobID: id, Attempt: job.Attempts}); err != nil {
			return err
		}
		leased := q.JobStateLeased
		a := workerActor(worker)
		if err := jobs.Event(ctx, qs, p.TenantID, id, &leased, q.JobStateSucceeded, a); err != nil {
			return err
		}
		due, err := jobs.AfterTerminal(ctx, qs, job, a)
		if err != nil {
			return err
		}
		return jobs.Notify(ctx, qs, due)
	})
	if errors.Is(err, errStaleLease) {
		return nil, newErr(ctx, connect.CodeFailedPrecondition, "stale lease token: the job was re-leased or finished; result discarded")
	}
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "complete")
	}
	return &v1.CompleteResponse{}, nil
}

func (s *WorkerServer) Fail(ctx context.Context, req *v1.FailRequest) (*v1.FailResponse, error) {
	p := principal(ctx)
	id, err := parseID(ctx, req.GetJobId(), "job_id")
	if err != nil {
		return nil, err
	}
	msg := req.GetError()
	if len(msg) > 4096 {
		msg = msg[:4096]
	}
	worker := orStr(req.GetWorkerId(), "unknown")
	outcome := "retry"
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		j, err := qs.LockLeasedJob(ctx, q.LockLeasedJobParams{TenantID: p.TenantID, ID: id, LeaseToken: int32(req.GetLeaseToken())})
		if errors.Is(err, pgx.ErrNoRows) {
			return errStaleLease
		}
		if err != nil {
			return err
		}
		delay := leases.Backoff(int(j.Attempts), time.Duration(j.BackoffBaseMs)*time.Millisecond, time.Duration(j.BackoffMaxMs)*time.Millisecond, nil)
		next := time.Now().Add(delay)
		state := q.JobStateScheduled
		switch leases.Decide(int(j.Attempts), int(j.MaxAttempts), req.GetRetryable(), j.DeadlineAt, next) {
		case leases.Dead:
			state, outcome = q.JobStateDead, "dead"
		case leases.Cancel:
			state, outcome = q.JobStateCancelled, "cancelled"
		}
		job, err := qs.SetJobAfterFailure(ctx, q.SetJobAfterFailureParams{State: state, RunAt: next, LastError: &msg, ID: id})
		if err != nil {
			return err
		}
		if err := qs.DecrementInflight(ctx, job.QueueID); err != nil {
			return err
		}
		if err := qs.FinishAttempt(ctx, q.FinishAttemptParams{Outcome: jobs.Ptr("failed"), Error: &msg, JobID: id, Attempt: job.Attempts}); err != nil {
			return err
		}
		leased := q.JobStateLeased
		a := workerActor(worker)
		if err := jobs.Event(ctx, qs, p.TenantID, id, &leased, state, a); err != nil {
			return err
		}
		if state == q.JobStateScheduled {
			return jobs.Notify(ctx, qs, []jobs.Due{{ID: job.ID, Partition: job.PartitionID, RunAt: job.RunAt}})
		}
		due, err := jobs.AfterTerminal(ctx, qs, job, a)
		if err != nil {
			return err
		}
		return jobs.Notify(ctx, qs, due)
	})
	if errors.Is(err, errStaleLease) {
		return nil, newErr(ctx, connect.CodeFailedPrecondition, "stale lease token: the job was re-leased or finished")
	}
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "fail")
	}
	return &v1.FailResponse{Outcome: outcome}, nil
}

var _ = timestamppb.Now

// GetSigningSecret hands kairos-worker the tenant's newest signing secret.
// Developer-role users cannot read it: only worker-scoped keys (which already
// receive tenant payloads) and admins can.
func (s *WorkerServer) GetSigningSecret(ctx context.Context, _ *v1.GetSigningSecretRequest) (*v1.GetSigningSecretResponse, error) {
	p := principal(ctx)
	if p.Scope != auth.ScopeWorker && !p.Role.AtLeast(auth.RoleAdmin) {
		return nil, newErr(ctx, connect.CodePermissionDenied, "signing secrets are readable by worker keys and admins only")
	}
	var secret []byte
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var err error
		secret, err = qs.CurrentSigningSecret(ctx, p.TenantID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "get signing secret")
	}
	return &v1.GetSigningSecretResponse{Secret: hex.EncodeToString(secret)}, nil
}
