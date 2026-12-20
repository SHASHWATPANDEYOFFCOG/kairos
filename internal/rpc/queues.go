package rpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"regexp"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

// Users may not create '_'-prefixed names; _ai.* system queues are made by Kairos.
var queueName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// QueueServer implements kairos.v1.QueueService.
type QueueServer struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

func principal(ctx context.Context) tenancy.Principal {
	p, ok := tenancy.From(ctx)
	if !ok {
		panic("rpc: handler reached without a principal") // auth interceptor bug; recovered as Internal
	}
	return p
}

func toProtoQueue(x q.Queue) *v1.Queue {
	out := &v1.Queue{
		Id: x.ID.String(), Name: x.Name, System: x.System, Weight: x.Weight,
		MaxConcurrency: x.MaxConcurrency, DefaultMaxAttempts: x.DefaultMaxAttempts,
		DefaultTimeoutSeconds: x.DefaultTimeoutS, BackoffBaseMs: x.BackoffBaseMs,
		BackoffMaxMs: x.BackoffMaxMs, Paused: x.Paused,
	}
	if x.RateLimitPerSec != nil {
		out.RateLimitPerSec = *x.RateLimitPerSec
	}
	return out
}

func orDefault(v, def int32) int32 {
	if v == 0 {
		return def
	}
	return v
}

func (s *QueueServer) CreateQueue(ctx context.Context, req *v1.CreateQueueRequest) (*v1.CreateQueueResponse, error) {
	p := principal(ctx)
	if !queueName.MatchString(req.GetName()) {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "name must match %s", queueName)
	}
	params := q.CreateQueueParams{
		TenantID:           p.TenantID,
		Name:               req.GetName(),
		Weight:             orDefault(req.GetWeight(), 1),
		MaxConcurrency:     orDefault(req.GetMaxConcurrency(), 100),
		DefaultMaxAttempts: orDefault(req.GetDefaultMaxAttempts(), 5),
		DefaultTimeoutS:    orDefault(req.GetDefaultTimeoutSeconds(), 300),
		BackoffBaseMs:      orDefault(req.GetBackoffBaseMs(), 1000),
		BackoffMaxMs:       orDefault(req.GetBackoffMaxMs(), 600000),
	}
	if r := req.GetRateLimitPerSec(); r != 0 {
		params.RateLimitPerSec = &r
	}
	if err := validateQueue(params.Weight, params.MaxConcurrency, params.RateLimitPerSec, params.DefaultMaxAttempts,
		params.DefaultTimeoutS, params.BackoffBaseMs, params.BackoffMaxMs); err != "" {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "%s", err)
	}
	var out q.Queue
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var e error
		if out, e = qs.CreateQueue(ctx, params); e != nil {
			return e
		}
		return audit(ctx, qs, p, "queue.create", out.Name, params)
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "queue "+req.GetName())
	}
	return &v1.CreateQueueResponse{Queue: toProtoQueue(out)}, nil
}

func validateQueue(weight, maxConc int32, rate *int32, attempts, timeout, base, maxB int32) string {
	switch {
	case weight < 1 || weight > 100:
		return "weight must be 1..100"
	case maxConc < 1:
		return "max_concurrency must be positive"
	case rate != nil && *rate < 0:
		return "rate_limit_per_sec must be >= 0"
	case attempts < 1 || attempts > 100:
		return "default_max_attempts must be 1..100"
	case timeout < 1 || timeout > 86400:
		return "default_timeout_seconds must be 1..86400"
	case base < 1 || maxB < base:
		return "need 0 < backoff_base_ms <= backoff_max_ms"
	}
	return ""
}

func (s *QueueServer) UpdateQueue(ctx context.Context, req *v1.UpdateQueueRequest) (*v1.UpdateQueueResponse, error) {
	p := principal(ctx)
	params := q.UpdateQueueParams{
		TenantID: p.TenantID, Name: req.GetName(),
		Weight: req.Weight, MaxConcurrency: req.MaxConcurrency, RateLimitPerSec: req.RateLimitPerSec,
		DefaultMaxAttempts: req.DefaultMaxAttempts, DefaultTimeoutS: req.DefaultTimeoutSeconds,
		BackoffBaseMs: req.BackoffBaseMs, BackoffMaxMs: req.BackoffMaxMs,
	}
	var out q.Queue
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var e error
		if out, e = qs.UpdateQueue(ctx, params); e != nil {
			return e
		}
		if msg := validateQueue(out.Weight, out.MaxConcurrency, out.RateLimitPerSec, out.DefaultMaxAttempts,
			out.DefaultTimeoutS, out.BackoffBaseMs, out.BackoffMaxMs); msg != "" {
			return errInvalid(msg) // rolls back
		}
		return audit(ctx, qs, p, "queue.update", out.Name, req)
	})
	if ie, ok := err.(errInvalid); ok {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "%s", string(ie))
	}
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "queue "+req.GetName())
	}
	return &v1.UpdateQueueResponse{Queue: toProtoQueue(out)}, nil
}

type errInvalid string

func (e errInvalid) Error() string { return string(e) }

func (s *QueueServer) setPaused(ctx context.Context, name string, paused bool) (*v1.Queue, error) {
	p := principal(ctx)
	var out q.Queue
	action := "queue.resume"
	if paused {
		action = "queue.pause"
	}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var e error
		if out, e = qs.SetQueuePaused(ctx, q.SetQueuePausedParams{Paused: paused, TenantID: p.TenantID, Name: name}); e != nil {
			return e
		}
		return audit(ctx, qs, p, action, name, nil)
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "queue "+name)
	}
	return toProtoQueue(out), nil
}

func (s *QueueServer) PauseQueue(ctx context.Context, req *v1.PauseQueueRequest) (*v1.PauseQueueResponse, error) {
	qu, err := s.setPaused(ctx, req.GetName(), true)
	if err != nil {
		return nil, err
	}
	return &v1.PauseQueueResponse{Queue: qu}, nil
}

func (s *QueueServer) ResumeQueue(ctx context.Context, req *v1.ResumeQueueRequest) (*v1.ResumeQueueResponse, error) {
	qu, err := s.setPaused(ctx, req.GetName(), false)
	if err != nil {
		return nil, err
	}
	return &v1.ResumeQueueResponse{Queue: qu}, nil
}

type cursor struct {
	CreatedAt time.Time `json:"c"`
	ID        uuid.UUID `json:"i"`
}

func (s *QueueServer) ListQueues(ctx context.Context, req *v1.ListQueuesRequest) (*v1.ListQueuesResponse, error) {
	p := principal(ctx)
	size := req.GetPageSize()
	if size <= 0 || size > 200 {
		size = 50
	}
	params := q.ListQueuesParams{TenantID: p.TenantID, PageSize: size + 1} // one extra to detect a next page
	if tok := req.GetPageToken(); tok != "" {
		raw, err := base64.RawURLEncoding.DecodeString(tok)
		var c cursor
		if err != nil || json.Unmarshal(raw, &c) != nil {
			return nil, newErr(ctx, connect.CodeInvalidArgument, "bad page_token")
		}
		params.AfterCreatedAt, params.AfterID = &c.CreatedAt, &c.ID
	}
	var rows []q.Queue
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var e error
		rows, e = qs.ListQueues(ctx, params)
		return e
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "queues")
	}
	resp := &v1.ListQueuesResponse{}
	if int32(len(rows)) > size {
		rows = rows[:size]
		last := rows[len(rows)-1]
		b, _ := json.Marshal(cursor{CreatedAt: last.CreatedAt, ID: last.ID})
		resp.NextPageToken = base64.RawURLEncoding.EncodeToString(b)
	}
	for _, r := range rows {
		resp.Queues = append(resp.Queues, toProtoQueue(r))
	}
	return resp, nil
}

// GetQueueStats reports depth by state, in-flight count, lag, the 5-minute
// dispatch rate, and the measured share of the tenant's dispatches against
// the configured weight share (the DRR fairness check).
func (s *QueueServer) GetQueueStats(ctx context.Context, req *v1.GetQueueStatsRequest) (*v1.GetQueueStatsResponse, error) {
	p := principal(ctx)
	resp := &v1.GetQueueStatsResponse{DepthByState: map[string]int64{}}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		qu, err := qs.GetQueue(ctx, q.GetQueueParams{TenantID: p.TenantID, Name: req.GetName()})
		if err != nil {
			return err
		}
		resp.Inflight = qu.Inflight
		rows, err := qs.QueueStats(ctx, q.QueueStatsParams{TenantID: p.TenantID, QueueID: qu.ID})
		if err != nil {
			return err
		}
		for _, r := range rows {
			resp.DepthByState[string(r.State)] = r.N
		}
		lag, err := qs.OldestReadyAge(ctx, q.OldestReadyAgeParams{TenantID: p.TenantID, QueueID: qu.ID})
		if err != nil {
			return err
		}
		resp.OldestReadyLag = durationpb.New(time.Duration(lag * float64(time.Second)))
		all, err := qs.ListQueues(ctx, q.ListQueuesParams{TenantID: p.TenantID, PageSize: 1000})
		if err != nil {
			return err
		}
		var mine, total int64
		var weightActive, weightAll int32
		for _, other := range all {
			t, err := qs.QueueThroughput(ctx, q.QueueThroughputParams{TenantID: p.TenantID, QueueID: other.ID})
			if err != nil {
				return err
			}
			total += t.Dispatched5m
			if t.Dispatched5m > 0 || other.ID == qu.ID {
				weightActive += other.Weight
			}
			weightAll += other.Weight
			if other.ID == qu.ID {
				mine = t.Dispatched5m
			}
		}
		resp.DispatchedPerSec = float64(mine) / 300
		if total > 0 {
			resp.FairnessShare = float64(mine) / float64(total)
		}
		if weightActive > 0 {
			resp.WeightShare = float64(qu.Weight) / float64(weightActive)
		} else if weightAll > 0 {
			resp.WeightShare = float64(qu.Weight) / float64(weightAll)
		}
		return nil
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "queue "+req.GetName())
	}
	return resp, nil
}

func audit(ctx context.Context, qs *q.Queries, p tenancy.Principal, action, target string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil || detail == nil {
		b = []byte("{}")
	}
	params := q.InsertAuditParams{TenantID: p.TenantID, Actor: p.Actor, Action: action, Detail: b}
	if target != "" {
		params.Target = &target
	}
	return qs.InsertAudit(ctx, params)
}
