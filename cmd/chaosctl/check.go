package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/shashwatpandeyoffcog/kairos/internal/cron"
)

type invariantResult struct {
	Name       string   `json:"name"`
	Violations int      `json:"violations"`
	Samples    []string `json:"samples,omitempty"`
	Error      string   `json:"error,omitempty"`
}

type report struct {
	Seed        uint64            `json:"seed"`
	Database    string            `json:"database"`
	Duration    string            `json:"duration"`
	Nodes       int               `json:"nodes"`
	Workers     int               `json:"workers"`
	Rate        float64           `json:"rate_per_sec"`
	Passed      bool              `json:"passed"`
	Quiescent   bool              `json:"quiescent"`
	QuiesceWait string            `json:"quiesce_wait"`
	Invariants  []invariantResult `json:"invariants"`
	Stats       map[string]any    `json:"stats"`
	Timeline    []event           `json:"timeline"`
}

func (e *experiment) check(ctx context.Context, faultsEnd time.Time) (*report, error) {
	rep := &report{Seed: e.cfg.seed, Database: e.dbName, Duration: e.cfg.duration.String(), Nodes: e.cfg.nodes,
		Workers: e.cfg.workers, Rate: e.cfg.rate, Passed: true, Stats: map[string]any{}}

	files, err := filepath.Glob(filepath.Join(e.cfg.invariants, "*.sql"))
	if err != nil || len(files) == 0 {
		return nil, fmt.Errorf("no invariant files in %s", e.cfg.invariants)
	}
	sort.Strings(files)
	for _, f := range files {
		r := invariantResult{Name: strings.TrimSuffix(filepath.Base(f), ".sql")}
		body, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		rows, err := e.conn.Query(ctx, string(body))
		if err != nil {
			r.Error, r.Violations = err.Error(), -1
		} else {
			for rows.Next() {
				r.Violations++
				if len(r.Samples) < 5 {
					vals, _ := rows.Values()
					r.Samples = append(r.Samples, fmt.Sprint(vals...))
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				r.Error, r.Violations = err.Error(), -1
			}
		}
		if r.Violations != 0 {
			rep.Passed = false
		}
		rep.Invariants = append(rep.Invariants, r)
	}

	// Invariant 3, completeness half: every fire time due in the run window
	// (computed by internal/cron, not by the code under test's SQL) is in cron_fires.
	cronRes := invariantResult{Name: "3b_cron_completeness"}
	if err := e.checkCronCompleteness(ctx, faultsEnd, &cronRes); err != nil {
		cronRes.Error, cronRes.Violations = err.Error(), -1
	}
	if cronRes.Violations != 0 {
		rep.Passed = false
	}
	rep.Invariants = append(rep.Invariants, cronRes)

	e.collectStats(ctx, rep)
	e.mu.Lock()
	rep.Timeline = append([]event(nil), e.timeline...)
	e.mu.Unlock()
	return rep, nil
}

func (e *experiment) checkCronCompleteness(ctx context.Context, until time.Time, r *invariantResult) error {
	rows, err := e.conn.Query(ctx, `SELECT id, cron_expr, timezone, created_at FROM cron_schedules`)
	if err != nil {
		return err
	}
	type sched struct {
		id      uuid.UUID
		expr    string
		tz      string
		created time.Time
	}
	var all []sched
	for rows.Next() {
		var s sched
		if err := rows.Scan(&s.id, &s.expr, &s.tz, &s.created); err != nil {
			rows.Close()
			return err
		}
		all = append(all, s)
	}
	rows.Close()
	expected := 0
	for _, s := range all {
		parsed, err := cron.Parse(s.expr)
		if err != nil {
			return err
		}
		loc, err := time.LoadLocation(s.tz)
		if err != nil {
			return err
		}
		have := map[int64]bool{}
		frows, err := e.conn.Query(ctx, `SELECT fire_time FROM cron_fires WHERE schedule_id = $1`, s.id)
		if err != nil {
			return err
		}
		for frows.Next() {
			var t time.Time
			if err := frows.Scan(&t); err != nil {
				frows.Close()
				return err
			}
			have[t.Unix()] = true
		}
		frows.Close()
		after := s.created
		for {
			f, err := parsed.Next(after, loc)
			if err != nil || f.At.After(until) {
				break
			}
			expected++
			if !have[f.At.Unix()] {
				r.Violations++
				if len(r.Samples) < 5 {
					r.Samples = append(r.Samples, fmt.Sprintf("schedule %s missed fire %s", s.id, f.At.UTC().Format(time.RFC3339)))
				}
			}
			after = f.At
		}
	}
	r.Samples = append([]string{fmt.Sprintf("%d fire times expected up to %s", expected, until.UTC().Format(time.RFC3339))}, r.Samples...)
	return nil
}

func (e *experiment) collectStats(ctx context.Context, rep *report) {
	q := func(key, sql string) {
		var v any
		if err := e.conn.QueryRow(ctx, sql).Scan(&v); err == nil {
			rep.Stats[key] = v
		} else {
			rep.Stats[key] = "error: " + err.Error()
		}
	}
	rep.Stats["enqueue_calls_ok"] = e.enqueued.Load()
	rep.Stats["enqueue_calls_failed_during_faults"] = e.enqueueErrors.Load()
	rep.Stats["workflow_runs_started"] = e.runsStarted.Load()
	q("jobs_total", `SELECT count(*) FROM jobs`)
	q("jobs_by_state", `SELECT json_object_agg(state, n) FROM (SELECT state, count(*) n FROM jobs GROUP BY state) s`)
	q("attempts_total", `SELECT count(*) FROM job_attempts`)
	q("attempts_lease_expired", `SELECT count(*) FROM job_attempts WHERE outcome = 'lease_expired'`)
	q("jobs_retried_on_another_worker", `SELECT count(DISTINCT job_id) FROM job_attempts a WHERE EXISTS
		(SELECT 1 FROM job_attempts b WHERE b.job_id = a.job_id AND b.worker_id <> a.worker_id)`)
	q("partition_acquisitions", `SELECT count(*) FROM cluster_events WHERE kind = 'partition_acquired'`)
	q("max_epoch", `SELECT max(epoch) FROM partitions`)
	q("cron_fires", `SELECT count(*) FROM cron_fires`)
	q("workflow_runs_by_state", `SELECT json_object_agg(state, n) FROM (SELECT state, count(*) n FROM workflow_runs GROUP BY state) s`)
	q("schedule_to_start_p50_ms", `SELECT round(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM a.started_at - j.run_at) * 1000))
		FROM jobs j JOIN job_attempts a ON a.job_id = j.id AND a.attempt = 1 WHERE j.node_kind = 'task'`)
	q("schedule_to_start_p95_ms", `SELECT round(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM a.started_at - j.run_at) * 1000))
		FROM jobs j JOIN job_attempts a ON a.job_id = j.id AND a.attempt = 1 WHERE j.node_kind = 'task'`)
	faults := map[string]int{}
	e.mu.Lock()
	for _, ev := range e.timeline {
		if !strings.HasSuffix(ev.Fault, "-end") && ev.Fault != "phase" && ev.Fault != "setup" && !strings.HasPrefix(ev.Fault, "restart") && !strings.HasPrefix(ev.Detail, "skipped") {
			faults[ev.Fault]++
		}
	}
	e.mu.Unlock()
	rep.Stats["faults_injected"] = faults
}

func (e *experiment) writeReport(rep *report) (string, error) {
	base := filepath.Join(e.cfg.out, fmt.Sprintf("seed-%d", e.cfg.seed))
	js, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(base+".json", js, 0o644); err != nil {
		return "", err
	}
	var b strings.Builder
	status := "PASS"
	if !rep.Passed {
		status = "FAIL"
	}
	fmt.Fprintf(&b, "# Chaos run: seed %d (%s)\n\n", rep.Seed, status)
	fmt.Fprintf(&b, "Generated by `chaosctl run -seed %d -duration %s -nodes %d -workers %d -rate %g` on %s.\n\n",
		rep.Seed, rep.Duration, rep.Nodes, rep.Workers, rep.Rate, time.Now().Format("2006-01-02 15:04 MST"))
	fmt.Fprintf(&b, "Quiescent after faults: **%v** (waited %s).\n\n", rep.Quiescent, rep.QuiesceWait)
	b.WriteString("## Invariants\n\n| Invariant | Violations | Notes |\n|---|---|---|\n")
	for _, r := range rep.Invariants {
		v := fmt.Sprint(r.Violations)
		if r.Error != "" {
			v = "ERROR"
		}
		notes := strings.Join(r.Samples, "<br>")
		if r.Error != "" {
			notes = r.Error
		}
		fmt.Fprintf(&b, "| %s | %s | %s |\n", r.Name, v, strings.ReplaceAll(notes, "|", "\\|"))
	}
	b.WriteString("\n## Stats\n\n| Metric | Value |\n|---|---|\n")
	keys := make([]string, 0, len(rep.Stats))
	for k := range rep.Stats {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, _ := json.Marshal(rep.Stats[k])
		fmt.Fprintf(&b, "| %s | `%s` |\n", k, v)
	}
	b.WriteString("\n## Fault timeline\n\n| t | Fault | Target | Detail |\n|---|---|---|---|\n")
	for _, ev := range rep.Timeline {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", ev.At.Round(time.Second), ev.Fault, ev.Target, ev.Detail)
	}
	b.WriteString("\nThis harness runs on one machine without Docker. Postgres faults go through chaosctl's own TCP proxy (standing in for Toxiproxy), and kills are `TerminateProcess`/`SIGKILL`. The callback, TS-worker and LLM-outage legs from architecture §8 are not part of this run.\n")
	if err := os.WriteFile(base+".md", []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	return base + ".md", nil
}

func userOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return ""
	}
	return u.User.Username()
}

func passwordOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return ""
	}
	p, _ := u.User.Password()
	return p
}
