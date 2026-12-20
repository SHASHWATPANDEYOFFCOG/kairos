package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/shashwatpandeyoffcog/kairos/internal/cron"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/jobs"
	"github.com/shashwatpandeyoffcog/kairos/internal/scheduler"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

// CronServer implements kairos.v1.CronService.
type CronServer struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

// validateCron parses with Kairos's own parser, loads the zone, enforces the
// 1-minute minimum interval and returns the first fire after now.
func validateCron(expr, zone string, now time.Time) (*cron.Schedule, *time.Location, time.Time, error) {
	if zone == "" {
		zone = "UTC"
	}
	s, err := cron.Parse(expr)
	if err != nil {
		return nil, nil, time.Time{}, errInvalid(err.Error())
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, nil, time.Time{}, errInvalid("unknown timezone " + zone)
	}
	f, err := s.Next(now, loc)
	if err != nil {
		return nil, nil, time.Time{}, errInvalid(err.Error())
	}
	return s, loc, f.At, nil
}

func misfire(p string) (q.MisfirePolicy, error) {
	switch p {
	case "":
		return q.MisfirePolicyFireOnce, nil
	case "skip", "fire_once", "fire_all":
		return q.MisfirePolicy(p), nil
	}
	return "", errInvalid("misfire_policy must be skip, fire_once or fire_all")
}

func templateJSON(t *v1.JobTemplate) ([]byte, error) {
	if t == nil || t.GetKind() == "" || strings.HasPrefix(t.GetKind(), "_ai.") {
		return nil, errInvalid("job_template.kind is required and must not start with _ai.")
	}
	payload, err := structToJSON(t.GetPayload())
	if err != nil || len(payload) > maxPayloadBytes {
		return nil, errInvalid("job_template.payload must be JSON under 256 KB")
	}
	return json.Marshal(scheduler.JobTemplate{Kind: t.GetKind(), Payload: payload, Priority: int16(t.GetPriority()),
		MaxAttempts: t.GetMaxAttempts(), TimeoutSeconds: t.GetTimeoutSeconds()})
}

func scheduleToProto(s q.CronSchedule, queue string) *v1.Schedule {
	var tpl scheduler.JobTemplate
	_ = json.Unmarshal(s.JobTemplate, &tpl)
	return &v1.Schedule{Id: s.ID.String(), Name: s.Name, Queue: queue, CronExpr: s.CronExpr, Timezone: s.Timezone,
		MisfirePolicy: string(s.MisfirePolicy), NextFireAt: timestamppb.New(s.NextFireAt), Paused: s.Paused,
		JobTemplate: &v1.JobTemplate{Kind: tpl.Kind, Payload: jsonToStruct(tpl.Payload), Priority: int32(tpl.Priority),
			MaxAttempts: tpl.MaxAttempts, TimeoutSeconds: tpl.TimeoutSeconds}}
}

func (s *CronServer) wrap(ctx context.Context, err error, what string) error {
	var ie errInvalid
	if errors.As(err, &ie) {
		return newErr(ctx, connect.CodeInvalidArgument, "%s", string(ie))
	}
	return dbErr(ctx, s.log, err, what)
}

func (s *CronServer) CreateSchedule(ctx context.Context, req *v1.CreateScheduleRequest) (*v1.CreateScheduleResponse, error) {
	p := principal(ctx)
	if !queueName.MatchString(req.GetName()) {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "name must match %s", queueName)
	}
	var out *v1.Schedule
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		_, _, next, err := validateCron(req.GetCronExpr(), req.GetTimezone(), time.Now())
		if err != nil {
			return err
		}
		pol, err := misfire(req.GetMisfirePolicy())
		if err != nil {
			return err
		}
		tpl, err := templateJSON(req.GetJobTemplate())
		if err != nil {
			return err
		}
		qu, err := qs.GetQueue(ctx, q.GetQueueParams{TenantID: p.TenantID, Name: req.GetQueue()})
		if err != nil {
			return err
		}
		id := uuid.Must(uuid.NewV7())
		zone := orStr(req.GetTimezone(), "UTC")
		row, err := qs.CreateSchedule(ctx, q.CreateScheduleParams{TenantID: p.TenantID, QueueID: qu.ID, PartitionID: jobs.PartitionOf(id),
			Name: req.GetName(), CronExpr: req.GetCronExpr(), Timezone: zone, JobTemplate: tpl, MisfirePolicy: pol, NextFireAt: next})
		if err != nil {
			return err
		}
		out = scheduleToProto(row, qu.Name)
		return audit(ctx, qs, p, "cron.create", row.Name, map[string]string{"expr": row.CronExpr, "tz": zone})
	})
	if err != nil {
		return nil, s.wrap(ctx, err, "schedule "+req.GetName())
	}
	return &v1.CreateScheduleResponse{Schedule: out}, nil
}

func (s *CronServer) UpdateSchedule(ctx context.Context, req *v1.UpdateScheduleRequest) (*v1.UpdateScheduleResponse, error) {
	p := principal(ctx)
	var out *v1.Schedule
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		cur, err := qs.GetSchedule(ctx, q.GetScheduleParams{TenantID: p.TenantID, Name: req.GetName()})
		if err != nil {
			return err
		}
		expr, zone, pol, paused, tpl := cur.CronExpr, cur.Timezone, cur.MisfirePolicy, cur.Paused, cur.JobTemplate
		if req.CronExpr != nil {
			expr = *req.CronExpr
		}
		if req.Timezone != nil {
			zone = *req.Timezone
		}
		if req.MisfirePolicy != nil {
			if pol, err = misfire(*req.MisfirePolicy); err != nil {
				return err
			}
		}
		if req.Paused != nil {
			paused = *req.Paused
		}
		if req.GetJobTemplate() != nil {
			if tpl, err = templateJSON(req.GetJobTemplate()); err != nil {
				return err
			}
		}
		next := cur.NextFireAt
		if req.CronExpr != nil || req.Timezone != nil || (cur.Paused && !paused) {
			// a new expression or a resume starts from now: no catch-up for the paused period
			if _, _, next, err = validateCron(expr, zone, time.Now()); err != nil {
				return err
			}
		}
		row, err := qs.UpdateSchedule(ctx, q.UpdateScheduleParams{CronExpr: expr, Timezone: zone, MisfirePolicy: pol, Paused: paused,
			JobTemplate: tpl, NextFireAt: next, TenantID: p.TenantID, Name: req.GetName()})
		if err != nil {
			return err
		}
		qu, _ := qs.GetQueueByID(ctx, row.QueueID)
		out = scheduleToProto(row, qu.Name)
		return audit(ctx, qs, p, "cron.update", row.Name, req)
	})
	if err != nil {
		return nil, s.wrap(ctx, err, "schedule "+req.GetName())
	}
	return &v1.UpdateScheduleResponse{Schedule: out}, nil
}

func (s *CronServer) PauseSchedule(ctx context.Context, req *v1.PauseScheduleRequest) (*v1.PauseScheduleResponse, error) {
	t := true
	r, err := s.UpdateSchedule(ctx, &v1.UpdateScheduleRequest{Name: req.GetName(), Paused: &t})
	if err != nil {
		return nil, err
	}
	return &v1.PauseScheduleResponse{Schedule: r.GetSchedule()}, nil
}

func (s *CronServer) DeleteSchedule(ctx context.Context, req *v1.DeleteScheduleRequest) (*v1.DeleteScheduleResponse, error) {
	p := principal(ctx)
	var n int64
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var err error
		if n, err = qs.DeleteSchedule(ctx, q.DeleteScheduleParams{TenantID: p.TenantID, Name: req.GetName()}); err != nil || n == 0 {
			return err
		}
		return audit(ctx, qs, p, "cron.delete", req.GetName(), nil)
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "schedule")
	}
	if n == 0 {
		return nil, newErr(ctx, connect.CodeNotFound, "schedule %s not found", req.GetName())
	}
	return &v1.DeleteScheduleResponse{}, nil
}

func (s *CronServer) ListSchedules(ctx context.Context, _ *v1.ListSchedulesRequest) (*v1.ListSchedulesResponse, error) {
	p := principal(ctx)
	resp := &v1.ListSchedulesResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		rows, err := qs.ListSchedules(ctx, p.TenantID)
		for _, r := range rows {
			resp.Schedules = append(resp.Schedules, scheduleToProto(q.CronSchedule{ID: r.ID, TenantID: r.TenantID, QueueID: r.QueueID,
				PartitionID: r.PartitionID, Name: r.Name, CronExpr: r.CronExpr, Timezone: r.Timezone, JobTemplate: r.JobTemplate,
				MisfirePolicy: r.MisfirePolicy, NextFireAt: r.NextFireAt, Paused: r.Paused}, r.QueueName))
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "schedules")
	}
	return resp, nil
}

func (s *CronServer) PreviewSchedule(ctx context.Context, req *v1.PreviewScheduleRequest) (*v1.PreviewScheduleResponse, error) {
	sched, loc, _, err := validateCron(req.GetCronExpr(), req.GetTimezone(), time.Now())
	if err != nil {
		return nil, s.wrap(ctx, err, "preview")
	}
	n := int(req.GetCount())
	if n <= 0 || n > 50 {
		n = 10
	}
	fires, warnings, err := cron.Preview(sched, loc, time.Now(), n)
	if err != nil {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "%s", err.Error())
	}
	resp := &v1.PreviewScheduleResponse{DstWarnings: warnings}
	for _, f := range fires {
		resp.NextFires = append(resp.NextFires, timestamppb.New(f.At))
		resp.WallTimes = append(resp.WallTimes, f.Wall)
	}
	return resp, nil
}
