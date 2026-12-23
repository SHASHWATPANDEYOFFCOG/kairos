package scheduler

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/shashwatpandeyoffcog/kairos/internal/cron"
	"github.com/shashwatpandeyoffcog/kairos/internal/jobs"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
)

// JobTemplate is the stored cron_schedules.job_template.
type JobTemplate struct {
	Kind           string          `json:"kind"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	Priority       int16           `json:"priority,omitempty"`
	MaxAttempts    int32           `json:"max_attempts,omitempty"`
	TimeoutSeconds int32           `json:"timeout_seconds,omitempty"`
}

// cronLoop fires due schedules on owned partitions exactly once per fire
// time: INSERT INTO cron_fires ... ON CONFLICT DO NOTHING decides the race,
// and the job is inserted only when that insert won (architecture §6.6).
func (s *Scheduler) cronLoop(ctx context.Context) {
	for s.sleepOrDone(ctx, s.cfg.CronEvery) {
		if s.paused() {
			continue
		}
		pids, _ := s.Owned()
		for _, p := range pids {
			if err := s.firePartition(ctx, p); err != nil && err != errFenced {
				s.log.Warn("cron firing failed", "partition", p, "err", err)
			}
		}
	}
}

func (s *Scheduler) firePartition(ctx context.Context, p int16) error {
	return s.fencedTx(ctx, p, func(qs *q.Queries, epoch int64) error {
		rows, err := qs.DueSchedules(ctx, p)
		if err != nil || len(rows) == 0 {
			return err
		}
		a := jobs.Actor{Name: s.actorName(), Node: &s.cfg.NodeID, Epoch: &epoch}
		var due []jobs.Due
		now := time.Now()
		for _, r := range rows {
			sched, err := cron.Parse(r.CronExpr)
			if err != nil {
				s.log.Error("stored cron expression no longer parses; pausing is up to the operator", "schedule", r.ID, "err", err)
				continue
			}
			loc, err := time.LoadLocation(r.Timezone)
			if err != nil {
				continue
			}
			plan, err := cron.PlanFires(sched, loc, r.NextFireAt, now, cron.MisfirePolicy(r.MisfirePolicy))
			if err != nil {
				return err
			}
			var tpl JobTemplate
			if err := json.Unmarshal(r.JobTemplate, &tpl); err != nil {
				return err
			}
			payload := []byte(tpl.Payload)
			if len(payload) == 0 {
				payload = []byte("{}")
			}
			maxAttempts, timeout := tpl.MaxAttempts, tpl.TimeoutSeconds
			if maxAttempts == 0 {
				maxAttempts = r.DefaultMaxAttempts
			}
			if timeout == 0 {
				timeout = r.DefaultTimeoutS
			}
			for _, fire := range plan.Fires {
				jobID := uuid.Must(uuid.NewV7())
				won, err := qs.InsertCronFire(ctx, q.InsertCronFireParams{ScheduleID: r.ID, TenantID: r.TenantID, FireTime: fire, JobID: jobID})
				if err != nil {
					return err
				}
				if won == 0 {
					continue // another node (or an earlier attempt) already fired this time
				}
				key := "cron:" + r.ID.String() + ":" + strconv.FormatInt(fire.Unix(), 10)
				if err := qs.InsertCronJob(ctx, q.InsertCronJobParams{ID: jobID, TenantID: r.TenantID, QueueID: r.QueueID,
					PartitionID: p, Kind: tpl.Kind, Payload: payload, Priority: tpl.Priority, MaxAttempts: maxAttempts,
					TimeoutS: timeout, IdempotencyKey: &key, CronScheduleID: &r.ID}); err != nil {
					return err
				}
				if err := jobs.Event(ctx, qs, r.TenantID, jobID, nil, q.JobStateScheduled, a); err != nil {
					return err
				}
				due = append(due, jobs.Due{ID: jobID, Partition: p, RunAt: now})
				s.Metrics.CronFires.Add(1)
			}
			if err := qs.AdvanceSchedule(ctx, q.AdvanceScheduleParams{NextFireAt: plan.NextFireAt, ID: r.ID}); err != nil {
				return err
			}
		}
		return jobs.Notify(ctx, qs, due)
	})
}
