package rpc

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/ai/fingerprint"
	"github.com/shashwatpandeyoffcog/kairos/internal/fairsched"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/jobs"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

const (
	maxPayloadBytes = 256 << 10
	maxBatch        = 500
	maxReplay       = 10000
)

// JobServer implements kairos.v1.JobService.
type JobServer struct {
	pool *pgxpool.Pool
	log  *slog.Logger

	rlMu       sync.Mutex
	rateLimits map[string]*fairsched.TokenBucket
	ratePerKey float64
}

func (s *JobServer) allowEnqueue(actor string, n int) bool {
	if s.ratePerKey <= 0 {
		return true
	}
	s.rlMu.Lock()
	defer s.rlMu.Unlock()
	b, ok := s.rateLimits[actor]
	if !ok {
		b = fairsched.NewTokenBucket(s.ratePerKey, 2*s.ratePerKey, time.Now())
		s.rateLimits[actor] = b
	}
	now := time.Now()
	for i := 0; i < n; i++ {
		if !b.Allow(now) {
			return false
		}
	}
	return true
}

func actorFor(p tenancy.Principal) jobs.Actor { return jobs.Actor{Name: p.Actor} }

func traceparent(ctx context.Context) *string {
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		if tp := info.RequestHeader().Get("traceparent"); tp != "" && len(tp) <= 128 {
			return &tp
		}
	}
	return nil
}

type enqueueResult struct {
	job          q.Job
	queue        string
	deduplicated bool
}

func (s *JobServer) enqueueOne(ctx context.Context, qs *q.Queries, p tenancy.Principal, req *v1.EnqueueRequest, queues map[string]q.Queue) (enqueueResult, *jobs.Due, error) {
	qu, ok := queues[req.GetQueue()]
	if !ok {
		var err error
		qu, err = qs.GetQueue(ctx, q.GetQueueParams{TenantID: p.TenantID, Name: req.GetQueue()})
		if err != nil {
			return enqueueResult{}, nil, err
		}
		queues[qu.Name] = qu
	}
	if qu.System {
		return enqueueResult{}, nil, errInvalid("system queues are written by Kairos only")
	}
	kind := req.GetKind()
	if kind == "" || len(kind) > 200 || strings.HasPrefix(kind, "_ai.") {
		return enqueueResult{}, nil, errInvalid("kind must be 1-200 characters and not start with _ai.")
	}
	payload, err := structToJSON(req.GetPayload())
	if err != nil {
		return enqueueResult{}, nil, errInvalid("payload is not valid JSON")
	}
	if len(payload) > maxPayloadBytes {
		return enqueueResult{}, nil, errInvalid("payload exceeds 256 KB")
	}
	maxAttempts, timeout := req.GetMaxAttempts(), req.GetTimeoutSeconds()
	if maxAttempts == 0 {
		maxAttempts = qu.DefaultMaxAttempts
	}
	if timeout == 0 {
		timeout = qu.DefaultTimeoutS
	}
	if maxAttempts < 1 || maxAttempts > 100 || timeout < 1 || timeout > 86400 {
		return enqueueResult{}, nil, errInvalid("max_attempts must be 1..100 and timeout_seconds 1..86400")
	}
	if req.GetPriority() < -1000 || req.GetPriority() > 1000 {
		return enqueueResult{}, nil, errInvalid("priority must be -1000..1000")
	}
	runAt := time.Now()
	if req.GetRunAt() != nil {
		runAt = req.GetRunAt().AsTime()
	}
	var deadline *time.Time
	if req.GetDeadline() != nil {
		d := req.GetDeadline().AsTime()
		deadline = &d
	}
	id := uuid.Must(uuid.NewV7())
	params := q.InsertJobParams{
		ID: id, TenantID: p.TenantID, QueueID: qu.ID, PartitionID: jobs.PartitionOf(id), Kind: kind,
		NodeKind: q.NodeKindTask, Payload: payload, PayloadSensitive: req.GetPayloadSensitive(),
		Priority: int16(req.GetPriority()), State: q.JobStateScheduled, RunAt: runAt, MaxAttempts: maxAttempts,
		TimeoutS: timeout, DeadlineAt: deadline, IdempotencyKey: optStr(req.GetIdempotencyKey()),
		ConcurrencyKey: optStr(req.GetConcurrencyKey()), Traceparent: traceparent(ctx),
	}
	job, err := qs.InsertJob(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) { // idempotency key already used: return the original
		job, err = qs.GetJobByIdempotencyKey(ctx, q.GetJobByIdempotencyKeyParams{TenantID: p.TenantID, IdempotencyKey: params.IdempotencyKey})
		if err != nil {
			return enqueueResult{}, nil, err
		}
		return enqueueResult{job: job, queue: qu.Name, deduplicated: true}, nil, nil
	}
	if err != nil {
		return enqueueResult{}, nil, err
	}
	if err := jobs.Event(ctx, qs, p.TenantID, job.ID, nil, q.JobStateScheduled, actorFor(p)); err != nil {
		return enqueueResult{}, nil, err
	}
	return enqueueResult{job: job, queue: qu.Name}, &jobs.Due{ID: job.ID, Partition: job.PartitionID, RunAt: job.RunAt}, nil
}

func (s *JobServer) mapErr(ctx context.Context, err error, what string) error {
	var ie errInvalid
	if errors.As(err, &ie) {
		return newErr(ctx, connect.CodeInvalidArgument, "%s", string(ie))
	}
	return dbErr(ctx, s.log, err, what)
}

func (s *JobServer) Enqueue(ctx context.Context, req *v1.EnqueueRequest) (*v1.EnqueueResponse, error) {
	p := principal(ctx)
	if !s.allowEnqueue(p.Actor, 1) {
		return nil, newErr(ctx, connect.CodeResourceExhausted, "enqueue rate limit exceeded; retry after 1s")
	}
	var res enqueueResult
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		r, due, err := s.enqueueOne(ctx, qs, p, req, map[string]q.Queue{})
		if err != nil {
			return err
		}
		res = r
		if due != nil {
			return jobs.Notify(ctx, qs, []jobs.Due{*due})
		}
		return nil
	})
	if err != nil {
		return nil, s.mapErr(ctx, err, "queue "+req.GetQueue())
	}
	return &v1.EnqueueResponse{Job: jobToProto(res.job, res.queue), Deduplicated: res.deduplicated}, nil
}

func (s *JobServer) EnqueueBatch(ctx context.Context, req *v1.EnqueueBatchRequest) (*v1.EnqueueBatchResponse, error) {
	p := principal(ctx)
	if len(req.GetJobs()) == 0 || len(req.GetJobs()) > maxBatch {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "batch must hold 1..%d jobs", maxBatch)
	}
	if !s.allowEnqueue(p.Actor, len(req.GetJobs())) {
		return nil, newErr(ctx, connect.CodeResourceExhausted, "enqueue rate limit exceeded; retry after 1s")
	}
	resp := &v1.EnqueueBatchResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		queues := map[string]q.Queue{}
		var due []jobs.Due
		for _, r := range req.GetJobs() {
			res, d, err := s.enqueueOne(ctx, qs, p, r, queues)
			if err != nil {
				return err
			}
			if d != nil {
				due = append(due, *d)
			}
			resp.Results = append(resp.Results, &v1.EnqueueResponse{Job: jobToProto(res.job, res.queue), Deduplicated: res.deduplicated})
		}
		return jobs.Notify(ctx, qs, due)
	})
	if err != nil {
		return nil, s.mapErr(ctx, err, "batch")
	}
	return resp, nil
}

// queueNamer resolves queue ids to names within one transaction.
type queueNamer struct {
	qs    *q.Queries
	cache map[uuid.UUID]string
}

func (n *queueNamer) name(ctx context.Context, id uuid.UUID) string {
	if v, ok := n.cache[id]; ok {
		return v
	}
	qu, err := n.qs.GetQueueByID(ctx, id)
	if err != nil {
		return ""
	}
	n.cache[id] = qu.Name
	return qu.Name
}

func parseID(ctx context.Context, s, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, newErr(ctx, connect.CodeInvalidArgument, "invalid %s", what)
	}
	return id, nil
}

func (s *JobServer) GetJob(ctx context.Context, req *v1.GetJobRequest) (*v1.GetJobResponse, error) {
	p := principal(ctx)
	id, err := parseID(ctx, req.GetId(), "id")
	if err != nil {
		return nil, err
	}
	var out *v1.Job
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		j, err := qs.GetJob(ctx, q.GetJobParams{TenantID: p.TenantID, ID: id})
		if err != nil {
			return err
		}
		out = jobToProto(j, (&queueNamer{qs, map[uuid.UUID]string{}}).name(ctx, j.QueueID))
		return nil
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "job")
	}
	return &v1.GetJobResponse{Job: out}, nil
}

func (s *JobServer) ListJobs(ctx context.Context, req *v1.ListJobsRequest) (*v1.ListJobsResponse, error) {
	p := principal(ctx)
	beforeT, beforeID, ok := decodeCursor(req.GetPageToken())
	if !ok {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "bad page_token")
	}
	size := pageSize(req.GetPageSize())
	resp := &v1.ListJobsResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		params := q.ListJobsParams{TenantID: p.TenantID, Kind: optStr(req.GetKind()),
			IdempotencyKey: optStr(req.GetIdempotencyKey()), BeforeCreatedAt: beforeT, BeforeID: beforeID, PageSize: size + 1}
		if st, ok := stateFromProto(req.GetState()); ok {
			params.State = q.NullJobState{JobState: st, Valid: true}
		}
		if req.GetQueue() != "" {
			qu, err := qs.GetQueue(ctx, q.GetQueueParams{TenantID: p.TenantID, Name: req.GetQueue()})
			if err != nil {
				return err
			}
			params.QueueID = &qu.ID
		}
		rows, err := qs.ListJobs(ctx, params)
		if err != nil {
			return err
		}
		if int32(len(rows)) > size {
			rows = rows[:size]
			last := rows[len(rows)-1]
			resp.NextPageToken = encodeCursor(last.CreatedAt, last.ID)
		}
		n := &queueNamer{qs, map[uuid.UUID]string{}}
		for _, j := range rows {
			resp.Jobs = append(resp.Jobs, jobToProto(j, n.name(ctx, j.QueueID)))
		}
		return nil
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "jobs")
	}
	return resp, nil
}

func (s *JobServer) CancelJob(ctx context.Context, req *v1.CancelJobRequest) (*v1.CancelJobResponse, error) {
	p := principal(ctx)
	id, err := parseID(ctx, req.GetId(), "id")
	if err != nil {
		return nil, err
	}
	var out *v1.Job
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		r, err := qs.CancelJob(ctx, q.CancelJobParams{TenantID: p.TenantID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return errInvalid("job not found or not cancellable (only blocked, scheduled or ready jobs can be cancelled)")
		}
		if err != nil {
			return err
		}
		job := q.Job{ID: r.ID, TenantID: r.TenantID, QueueID: r.QueueID, PartitionID: r.PartitionID, Kind: r.Kind,
			NodeKind: r.NodeKind, State: r.State, RunAt: r.RunAt, Attempts: r.Attempts, MaxAttempts: r.MaxAttempts,
			TimeoutS: r.TimeoutS, WorkflowRunID: r.WorkflowRunID, WorkflowNode: r.WorkflowNode, CreatedAt: r.CreatedAt,
			FinishedAt: r.FinishedAt, Payload: r.Payload, PayloadSensitive: r.PayloadSensitive}
		from := r.FromState
		if err := jobs.Event(ctx, qs, p.TenantID, id, &from, q.JobStateCancelled, actorFor(p)); err != nil {
			return err
		}
		due, err := jobs.AfterTerminal(ctx, qs, job, actorFor(p))
		if err != nil {
			return err
		}
		if err := audit(ctx, qs, p, "job.cancel", id.String(), nil); err != nil {
			return err
		}
		out = jobToProto(job, (&queueNamer{qs, map[uuid.UUID]string{}}).name(ctx, job.QueueID))
		return jobs.Notify(ctx, qs, due)
	})
	if err != nil {
		var ie errInvalid
		if errors.As(err, &ie) {
			return nil, newErr(ctx, connect.CodeFailedPrecondition, "%s", string(ie))
		}
		return nil, dbErr(ctx, s.log, err, "job")
	}
	return &v1.CancelJobResponse{Job: out}, nil
}

func (s *JobServer) RetryJob(ctx context.Context, req *v1.RetryJobRequest) (*v1.RetryJobResponse, error) {
	p := principal(ctx)
	id, err := parseID(ctx, req.GetId(), "id")
	if err != nil {
		return nil, err
	}
	var out *v1.Job
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		j, err := qs.RetryJob(ctx, q.RetryJobParams{TenantID: p.TenantID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return errInvalid("only dead jobs can be retried")
		}
		if err != nil {
			return err
		}
		dead := q.JobStateDead
		if err := jobs.Event(ctx, qs, p.TenantID, id, &dead, q.JobStateScheduled, actorFor(p)); err != nil {
			return err
		}
		if err := audit(ctx, qs, p, "job.retry", id.String(), nil); err != nil {
			return err
		}
		out = jobToProto(j, (&queueNamer{qs, map[uuid.UUID]string{}}).name(ctx, j.QueueID))
		return jobs.Notify(ctx, qs, []jobs.Due{{ID: j.ID, Partition: j.PartitionID, RunAt: j.RunAt}})
	})
	if err != nil {
		var ie errInvalid
		if errors.As(err, &ie) {
			return nil, newErr(ctx, connect.CodeFailedPrecondition, "%s", string(ie))
		}
		return nil, dbErr(ctx, s.log, err, "job")
	}
	return &v1.RetryJobResponse{Job: out}, nil
}

func (s *JobServer) ListAttempts(ctx context.Context, req *v1.ListAttemptsRequest) (*v1.ListAttemptsResponse, error) {
	p := principal(ctx)
	id, err := parseID(ctx, req.GetJobId(), "job_id")
	if err != nil {
		return nil, err
	}
	resp := &v1.ListAttemptsResponse{}
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		rows, err := qs.ListAttempts(ctx, q.ListAttemptsParams{TenantID: p.TenantID, JobID: id})
		for _, a := range rows {
			resp.Attempts = append(resp.Attempts, &v1.Attempt{Attempt: a.Attempt, WorkerId: a.WorkerID, NodeId: a.NodeID,
				Epoch: a.Epoch, StartedAt: tsPtr(&a.StartedAt), FinishedAt: tsPtr(a.FinishedAt), Outcome: str(a.Outcome), Error: str(a.Error)})
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "attempts")
	}
	return resp, nil
}

func (s *JobServer) ListJobEvents(ctx context.Context, req *v1.ListJobEventsRequest) (*v1.ListJobEventsResponse, error) {
	p := principal(ctx)
	id, err := parseID(ctx, req.GetJobId(), "job_id")
	if err != nil {
		return nil, err
	}
	resp := &v1.ListJobEventsResponse{}
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		rows, err := qs.ListJobEvents(ctx, q.ListJobEventsParams{TenantID: p.TenantID, JobID: id})
		for _, e := range rows {
			ev := &v1.JobEvent{Id: e.ID, ToState: stateToProto(e.ToState), NodeId: str(e.NodeID), WorkerId: str(e.WorkerID),
				Actor: e.Actor, At: tsPtr(&e.At)}
			if e.FromState.Valid {
				ev.FromState = stateToProto(e.FromState.JobState)
			}
			if e.Epoch != nil {
				ev.Epoch = *e.Epoch
			}
			resp.Events = append(resp.Events, ev)
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "events")
	}
	return resp, nil
}

func (s *JobServer) ListDeadJobs(ctx context.Context, req *v1.ListDeadJobsRequest) (*v1.ListDeadJobsResponse, error) {
	p := principal(ctx)
	beforeT, beforeID, ok := decodeCursor(req.GetPageToken())
	if !ok {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "bad page_token")
	}
	size := pageSize(req.GetPageSize())
	resp := &v1.ListDeadJobsResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		params := q.ListDeadJobsParams{TenantID: p.TenantID, BeforeFinishedAt: beforeT, BeforeID: beforeID, PageSize: size + 1}
		if req.GetQueue() != "" {
			qu, err := qs.GetQueue(ctx, q.GetQueueParams{TenantID: p.TenantID, Name: req.GetQueue()})
			if err != nil {
				return err
			}
			params.QueueID = &qu.ID
		}
		rows, err := qs.ListDeadJobs(ctx, params)
		if err != nil {
			return err
		}
		if int32(len(rows)) > size {
			rows = rows[:size]
			last := rows[len(rows)-1]
			if last.FinishedAt != nil {
				resp.NextPageToken = encodeCursor(*last.FinishedAt, last.ID)
			}
		}
		n := &queueNamer{qs, map[uuid.UUID]string{}}
		for _, j := range rows {
			pj := jobToProto(j, n.name(ctx, j.QueueID))
			pj.ErrorSignature = fingerprint.Normalize(str(j.LastError))
			pj.Fingerprint = fingerprint.Of(j.Kind, pj.ErrorSignature)
			resp.Jobs = append(resp.Jobs, pj)
		}
		return nil
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "dead jobs")
	}
	return resp, nil
}

// ReplayDeadJobs gives matching dead jobs a fresh retry budget (ADR-015) and
// reschedules them in batches of 500, capped at 10,000. It runs synchronously
// (each batch is its own transaction), so the caller sees the final count.
func (s *JobServer) ReplayDeadJobs(ctx context.Context, req *v1.ReplayDeadJobsRequest) (*v1.ReplayDeadJobsResponse, error) {
	p := principal(ctx)
	var ids []uuid.UUID
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		params := q.ReplayCandidatesParams{TenantID: p.TenantID, Kind: optStr(req.GetKind())}
		if req.GetSince() != nil {
			t := req.GetSince().AsTime()
			params.Since = &t
		}
		if req.GetUntil() != nil {
			t := req.GetUntil().AsTime()
			params.Until = &t
		}
		if req.GetQueue() != "" {
			qu, err := qs.GetQueue(ctx, q.GetQueueParams{TenantID: p.TenantID, Name: req.GetQueue()})
			if err != nil {
				return err
			}
			params.QueueID = &qu.ID
		}
		rows, err := qs.ReplayCandidates(ctx, params)
		for _, r := range rows {
			if fp := req.GetFingerprint(); fp != "" && fingerprint.Of(r.Kind, fingerprint.Normalize(str(r.LastError))) != fp {
				continue
			}
			ids = append(ids, r.ID)
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "dead jobs")
	}
	if len(ids) > maxReplay {
		ids = ids[:maxReplay]
	}
	resp := &v1.ReplayDeadJobsResponse{Matched: int32(len(ids))}
	if req.GetDryRun() {
		return resp, nil
	}
	for start := 0; start < len(ids); start += 500 {
		batch := ids[start:min(start+500, len(ids))]
		err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
			rows, err := qs.ReplayJobs(ctx, q.ReplayJobsParams{TenantID: p.TenantID, Ids: batch})
			if err != nil {
				return err
			}
			dead := q.JobStateDead
			due := make([]jobs.Due, 0, len(rows))
			for _, r := range rows {
				if err := jobs.Event(ctx, qs, p.TenantID, r.ID, &dead, q.JobStateScheduled, actorFor(p)); err != nil {
					return err
				}
				due = append(due, jobs.Due{ID: r.ID, Partition: r.PartitionID, RunAt: r.RunAt})
			}
			resp.Replayed += int32(len(rows))
			return jobs.Notify(ctx, qs, due)
		})
		if err != nil {
			return nil, dbErr(ctx, s.log, err, "replay")
		}
	}
	return resp, nil
}
