// Package jobs holds the state-transition logic shared by the request path
// (Complete, Fail, Cancel run as kairos_api under RLS) and the scheduler loops
// (promotion, lease expiry, run as kairos_scheduler and fenced). Everything
// here runs inside the caller's transaction, so a transition, its job_events
// row and its DAG consequences commit or roll back together.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/shashwatpandeyoffcog/kairos/internal/dag"
	"github.com/shashwatpandeyoffcog/kairos/internal/partition"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
)

// PartitionOf maps an ID (job, workflow run or cron schedule) to a partition.
// Workflow nodes use their run's ID, so a whole run lives in one partition.
func PartitionOf(id uuid.UUID) int16 {
	h := fnv.New32a()
	_, _ = h.Write(id[:])
	return int16(h.Sum32() % partition.NumPartitions)
}

// Actor identifies who made a transition; it is written to job_events.actor.
type Actor struct {
	Name   string  // "scheduler:<node>", "worker:<id>", "user:<id>", "apikey:<prefix>"
	Node   *string // scheduler transitions
	Epoch  *int64  // the fencing epoch the scheduler held
	Worker *string
}

// Due is a job that became scheduled and should be announced to its owner.
type Due struct {
	ID        uuid.UUID
	Partition int16
	RunAt     time.Time
}

// Event writes one job_events row.
func Event(ctx context.Context, qs *q.Queries, tenant, job uuid.UUID, from *q.JobState, to q.JobState, a Actor) error {
	p := q.InsertJobEventParams{TenantID: tenant, JobID: job, ToState: to, NodeID: a.Node, Epoch: a.Epoch,
		WorkerID: a.Worker, Actor: a.Name}
	if from != nil {
		p.FromState = q.NullJobState{JobState: *from, Valid: true}
	}
	return qs.InsertJobEvent(ctx, p)
}

// Notify tells the owning node that jobs are due (LISTEN kairos_due). The
// payload is "<partition>:<job id>:<run_at unix ms>". NOTIFY is delivered at
// commit, so owners never see a job that rolled back.
func Notify(ctx context.Context, qs *q.Queries, due []Due) error {
	for _, d := range due {
		payload := strconv.Itoa(int(d.Partition)) + ":" + d.ID.String() + ":" + strconv.FormatInt(d.RunAt.UnixMilli(), 10)
		if err := qs.NotifyDue(ctx, payload); err != nil {
			return err
		}
	}
	return nil
}

// DeadHook runs in the same transaction as a job moving to dead. The AI layer
// sets it to enqueue _ai.triage (architecture §7.6: a transactional outbox for free).
var DeadHook func(ctx context.Context, qs *q.Queries, job q.Job) error

// AfterTerminal applies the consequences of a job reaching a terminal state:
// DAG advancement on succeeded/skipped, the failure policy on dead, run
// completion, and the dead hook. It returns jobs that became scheduled.
func AfterTerminal(ctx context.Context, qs *q.Queries, job q.Job, a Actor) ([]Due, error) {
	var due []Due
	if job.State == q.JobStateDead && DeadHook != nil {
		if err := DeadHook(ctx, qs, job); err != nil {
			return nil, fmt.Errorf("dead hook: %w", err)
		}
	}
	if job.WorkflowRunID == nil {
		return nil, nil
	}
	run := *job.WorkflowRunID
	switch job.State {
	case q.JobStateSucceeded, q.JobStateSkipped:
		d, err := advance(ctx, qs, job, a)
		if err != nil {
			return nil, err
		}
		due = append(due, d...)
	case q.JobStateDead, q.JobStateCancelled:
		if err := applyFailurePolicy(ctx, qs, job, a); err != nil {
			return nil, err
		}
	}
	return due, finishRunIfDone(ctx, qs, run)
}

// advance is Kahn's algorithm run incrementally by the database (architecture §6.7).
// It uses an explicit stack rather than recursion so a long skipped chain
// cannot blow the Go stack.
func advance(ctx context.Context, qs *q.Queries, parent q.Job, a Actor) ([]Due, error) {
	type item struct {
		id        uuid.UUID
		succeeded bool
		isBranch  bool
	}
	var results map[string]any // loaded lazily, only for branch parents
	var due []Due
	stack := []item{{parent.ID, parent.State == q.JobStateSucceeded, parent.NodeKind == q.NodeKindBranch}}
	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		edges, err := qs.ChildEdges(ctx, it.id)
		if err != nil {
			return nil, err
		}
		for _, e := range edges {
			taken := it.succeeded
			if taken && it.isBranch && e.BranchCondition != nil && *e.BranchCondition != "" {
				if results == nil {
					if results, err = runResults(ctx, qs, *parent.WorkflowRunID); err != nil {
						return nil, err
					}
				}
				expr, perr := dag.ParseExpr(*e.BranchCondition)
				if perr != nil { // validated at registration; treat a bad stored expression as not taken
					taken = false
				} else {
					taken = dag.Eval(expr, results)
				}
			}
			c, err := qs.DecrementChild(ctx, q.DecrementChildParams{EdgeTaken: taken, ID: e.ID})
			if errors.Is(err, pgx.ErrNoRows) {
				// The child already left 'blocked' (a failure policy cancelled it while this
				// sibling was still running); there is nothing left to unblock.
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("decrement child %s: %w", e.ID, err)
			}
			if c.PendingDeps > 0 {
				continue
			}
			blocked := q.JobStateBlocked
			if c.SucceededParents > 0 {
				s, err := qs.ScheduleChild(ctx, c.ID)
				if err != nil {
					return nil, err
				}
				if err := Event(ctx, qs, c.TenantID, c.ID, &blocked, q.JobStateScheduled, a); err != nil {
					return nil, err
				}
				due = append(due, Due{ID: s.ID, Partition: s.PartitionID, RunAt: s.RunAt})
				continue
			}
			if _, err := qs.SkipChild(ctx, c.ID); err != nil {
				return nil, err
			}
			if err := Event(ctx, qs, c.TenantID, c.ID, &blocked, q.JobStateSkipped, a); err != nil {
				return nil, err
			}
			stack = append(stack, item{c.ID, false, c.NodeKind == q.NodeKindBranch})
		}
	}
	return due, nil
}

func runResults(ctx context.Context, qs *q.Queries, run uuid.UUID) (map[string]any, error) {
	rows, err := qs.RunResults(ctx, &run)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(rows))
	for _, r := range rows {
		if r.WorkflowNode == nil {
			continue
		}
		var v any
		if len(r.Result) > 0 {
			if err := json.Unmarshal(r.Result, &v); err != nil {
				return nil, err
			}
		}
		out[*r.WorkflowNode] = v
	}
	return out, nil
}

func applyFailurePolicy(ctx context.Context, qs *q.Queries, job q.Job, a Actor) error {
	pol, err := qs.RunPolicy(ctx, *job.WorkflowRunID)
	if err != nil {
		return err
	}
	type cancelled struct {
		id, tenant uuid.UUID
		from       q.JobState
	}
	var cs []cancelled
	if pol.FailurePolicy == string(dag.FailFast) {
		rows, err := qs.CancelRunJobs(ctx, job.WorkflowRunID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			cs = append(cs, cancelled{r.ID, r.TenantID, r.FromState})
		}
	} else {
		rows, err := qs.CancelDescendants(ctx, job.ID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			cs = append(cs, cancelled{r.ID, r.TenantID, r.FromState})
		}
	}
	for _, c := range cs {
		from := c.from
		if err := Event(ctx, qs, c.tenant, c.id, &from, q.JobStateCancelled, a); err != nil {
			return err
		}
	}
	return nil
}

func finishRunIfDone(ctx context.Context, qs *q.Queries, run uuid.UUID) error {
	s, err := qs.RunTerminalSummary(ctx, &run)
	if err != nil {
		return err
	}
	if s.Open > 0 {
		return nil
	}
	state := "succeeded"
	switch {
	case s.Dead > 0:
		state = "failed"
	case s.Cancelled > 0:
		state = "cancelled"
	}
	return qs.FinishRun(ctx, q.FinishRunParams{State: state, ID: run})
}

// Ptr returns a pointer to v.
func Ptr[T any](v T) *T { return &v }
