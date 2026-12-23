package rpc

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	"github.com/shashwatpandeyoffcog/kairos/internal/fairsched"
	"github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1/kairosv1connect"
	"github.com/shashwatpandeyoffcog/kairos/internal/scheduler"
)

// Config wires the request path. Pool must connect as kairos_api (RLS enforced).
type Config struct {
	Pool              *pgxpool.Pool
	Signer            *auth.Signer
	HashParams        auth.Params
	Log               *slog.Logger
	Sched             *scheduler.Scheduler // nil disables WorkerService dispatch
	EnqueueRatePerKey float64              // 0 = unlimited
	// SecureCookies marks the refresh cookie Secure (HTTPS only). Disable
	// only for plain-HTTP local development.
	SecureCookies bool
	// AI enables kairos.v1.AiService and the in-process triage worker.
	AI *AIConfig
}

// NewHandler returns the HTTP handler serving every Connect service plus
// /healthz, /readyz and /metrics. One handler speaks Connect JSON (curl),
// gRPC and gRPC-Web.
func NewHandler(c Config) http.Handler {
	server := connect.NewServer(requestIDInterceptor, recoveryInterceptor(c.Log), authInterceptor(c.Pool, c.Signer, c.Log))
	kairosv1connect.RegisterAuthServiceHandler(server, &AuthServer{pool: c.Pool, signer: c.Signer, params: c.HashParams, log: c.Log, secureCookies: c.SecureCookies})
	queues := &QueueServer{pool: c.Pool, log: c.Log}
	jobsrv := &JobServer{pool: c.Pool, log: c.Log, rateLimits: map[string]*fairsched.TokenBucket{}, ratePerKey: c.EnqueueRatePerKey}
	cluster := &ClusterServer{pool: c.Pool, log: c.Log}
	workflows := &WorkflowServer{pool: c.Pool, log: c.Log}
	kairosv1connect.RegisterQueueServiceHandler(server, queues)
	kairosv1connect.RegisterJobServiceHandler(server, jobsrv)
	kairosv1connect.RegisterClusterServiceHandler(server, cluster)
	kairosv1connect.RegisterCronServiceHandler(server, &CronServer{pool: c.Pool, log: c.Log})
	kairosv1connect.RegisterWorkflowServiceHandler(server, workflows)
	if c.Sched != nil {
		kairosv1connect.RegisterWorkerServiceHandler(server, &WorkerServer{pool: c.Pool, sched: c.Sched, log: c.Log})
	}
	if c.AI != nil {
		kairosv1connect.RegisterAiServiceHandler(server, &AiServer{pool: c.Pool, log: c.Log, ai: c.AI, jobs: jobsrv,
			queues: queues, cluster: cluster, workflows: workflows})
	}

	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := c.Pool.Ping(ctx); err != nil {
			http.Error(w, "postgres unreachable", http.StatusServiceUnavailable)
			return
		}
		if c.Sched != nil {
			if owned, _ := c.Sched.Owned(); len(owned) == 0 {
				// registered but owning nothing is still ready: peers may hold every partition
				_, _ = fmt.Fprintf(w, "ready (node %s owns 0 partitions)\n", c.Sched.NodeID())
				return
			}
		}
		_, _ = w.Write([]byte("ready\n"))
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		if c.Sched == nil {
			return
		}
		m := &c.Sched.Metrics
		owned, _ := c.Sched.Owned()
		node := c.Sched.NodeID()
		_, _ = fmt.Fprintf(w, "kairos_partitions_owned{node=%q} %d\n", node, len(owned))
		_, _ = fmt.Fprintf(w, "kairos_lease_acquisitions_total{node=%q} %d\n", node, m.LeaseAcquisitions.Load())
		_, _ = fmt.Fprintf(w, "kairos_lease_losses_total{node=%q} %d\n", node, m.LeaseLosses.Load())
		_, _ = fmt.Fprintf(w, "kairos_fenced_write_rejections_total{node=%q} %d\n", node, m.FencedRejections.Load())
		_, _ = fmt.Fprintf(w, "kairos_jobs_promoted_total{node=%q} %d\n", node, m.Promoted.Load())
		_, _ = fmt.Fprintf(w, "kairos_jobs_dispatched_total{node=%q} %d\n", node, m.Dispatched.Load())
		_, _ = fmt.Fprintf(w, "kairos_leases_expired_total{node=%q} %d\n", node, m.LeasesExpired.Load())
		_, _ = fmt.Fprintf(w, "kairos_cron_fires_total{node=%q} %d\n", node, m.CronFires.Load())
		_, _ = fmt.Fprintf(w, "kairos_schedule_to_start_seconds_sum{node=%q} %f\n", node, float64(m.ScheduleToStartNanos.Load())/1e9)
		_, _ = fmt.Fprintf(w, "kairos_schedule_to_start_seconds_count{node=%q} %d\n", node, m.ScheduleToStartCount.Load())
	})
	return mux
}
