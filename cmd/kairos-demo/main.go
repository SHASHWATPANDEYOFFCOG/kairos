// Command kairos-demo fills a running Kairos cluster with a realistic tenant:
// queues, a schedule, two workflows, a few hundred jobs and a worker whose
// handlers fail in the ways production handlers do, so the dashboard, the
// dead-letter queue and AI failure triage all have something to show.
//
//	KAIROS_URL=http://localhost:8080 go run ./cmd/kairos-demo
//
// It signs up demo@kairos.dev (or logs in if the account exists), prints the
// credentials and runs the worker until the backlog drains or -for elapses.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/shashwatpandeyoffcog/kairos/examples/workflows"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

func main() {
	url := flag.String("url", env("KAIROS_URL", "http://localhost:8080"), "any kairos-server node")
	email := flag.String("email", "demo@kairos.dev", "demo account email")
	password := flag.String("password", "kairos-demo-password", "demo account password")
	jobs := flag.Int("jobs", 240, "jobs to enqueue")
	runFor := flag.Duration("for", 90*time.Second, "how long the worker runs")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, log, *url, *email, *password, *jobs, *runFor); err != nil {
		fmt.Fprintln(os.Stderr, "kairos-demo:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger, url, email, password string, n int, runFor time.Duration) error {
	token, fresh, err := signIn(ctx, url, email, password)
	if err != nil {
		return err
	}
	c := kairos.NewClient(url, token, nil)

	if fresh {
		if err := setup(ctx, c); err != nil {
			return err
		}
	}
	key, err := c.Auth.CreateApiKey(ctx, &v1.CreateApiKeyRequest{
		Name: fmt.Sprintf("demo worker %s", time.Now().Format("15:04:05")), Scope: v1.ApiKeyScope_API_KEY_SCOPE_WORKER,
	})
	if err != nil {
		return fmt.Errorf("create worker key: %w", err)
	}

	if err := enqueue(ctx, c, n); err != nil {
		return err
	}
	for _, wf := range []string{"settlement", "dunning"} {
		input := must(map[string]any{"retry_delay": "3s"})
		for range 3 {
			if _, err := c.Workflows.StartWorkflow(ctx, &v1.StartWorkflowRequest{Name: wf, Input: input}); err != nil {
				return fmt.Errorf("start %s: %w", wf, err)
			}
		}
	}

	fmt.Printf("Dashboard login: %s / %s\n", email, password)
	fmt.Printf("Running a worker for %s (Ctrl-C to stop early)...\n", runFor)

	wctx, cancel := context.WithTimeout(ctx, runFor)
	defer cancel()
	w := kairos.NewWorker(kairos.WorkerOptions{
		URL: url, Token: key.GetSecret(), ID: "demo-worker",
		Queues:      []string{"emails", "billing", "reports", "settlement"},
		Concurrency: 8, Logger: log, DrainTimeout: 5 * time.Second,
	})
	registerHandlers(w)
	if err := w.Run(wctx); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		return err
	}
	if fresh {
		addNote(ctx, c)
	}
	fmt.Println("Done. Dead jobs are triaged in the background when AI is enabled.")
	return nil
}

// addNote records what an operator would write after the first bounce
// incident, so later triages of that failure group cite it as evidence.
func addNote(ctx context.Context, c *kairos.Client) {
	for range 10 { // fingerprints appear once triage has run
		groups, err := c.AI.ListFailureGroups(ctx, &v1.ListFailureGroupsRequest{})
		if err != nil {
			return
		}
		for _, g := range groups.GetGroups() {
			if g.GetKind() != "email.send" {
				continue
			}
			_, _ = c.AI.CreateIncidentNote(ctx, &v1.CreateIncidentNoteRequest{
				FingerprintId: g.GetId(),
				Title:         "Receipts bouncing for closed customer mailboxes",
				Body:          "After the CRM migration, customers who closed their accounts kept their old addresses on file. SMTP rejects them with 550 5.1.1 on the first attempt.",
				Resolution:    "Mark the address as bounced in the CRM and drop the job; replaying it only bounces again.",
			})
			return
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return
		}
	}
}

// signIn creates the demo tenant, or logs in when it already exists.
func signIn(ctx context.Context, url, email, password string) (token string, fresh bool, err error) {
	anon := kairos.NewClient(url, "", nil)
	su, err := anon.Auth.Signup(ctx, &v1.SignupRequest{Email: email, Password: password, TenantName: "Acme Payments"})
	if err == nil {
		return su.GetAccessToken(), true, nil
	}
	if connect.CodeOf(err) != connect.CodeAlreadyExists {
		return "", false, fmt.Errorf("signup: %w", err)
	}
	li, err := anon.Auth.Login(ctx, &v1.LoginRequest{Email: email, Password: password})
	if err != nil {
		return "", false, fmt.Errorf("login: %w", err)
	}
	return li.GetAccessToken(), false, nil
}

func setup(ctx context.Context, c *kairos.Client) error {
	queues := []*v1.CreateQueueRequest{
		{Name: "emails", Weight: 3, MaxConcurrency: 16, DefaultMaxAttempts: 3, DefaultTimeoutSeconds: 30, BackoffBaseMs: 200, BackoffMaxMs: 2000},
		{Name: "billing", Weight: 5, MaxConcurrency: 8, DefaultMaxAttempts: 4, DefaultTimeoutSeconds: 60, BackoffBaseMs: 250, BackoffMaxMs: 2000},
		{Name: "reports", Weight: 1, MaxConcurrency: 2, RateLimitPerSec: 5, DefaultMaxAttempts: 2, DefaultTimeoutSeconds: 120, BackoffBaseMs: 500, BackoffMaxMs: 2000},
		{Name: "settlement", Weight: 4, MaxConcurrency: 8, DefaultMaxAttempts: 3, DefaultTimeoutSeconds: 60, BackoffBaseMs: 200, BackoffMaxMs: 2000},
	}
	for _, q := range queues {
		if _, err := c.Queues.CreateQueue(ctx, q); err != nil && connect.CodeOf(err) != connect.CodeAlreadyExists {
			return fmt.Errorf("create queue %s: %w", q.GetName(), err)
		}
	}
	if _, err := c.AI.UpdateAiSettings(ctx, &v1.UpdateAiSettingsRequest{
		Enabled: true, MonthlyTokenBudget: 2_000_000, SendPayloadFields: []string{"customer_id", "template"},
	}); err != nil {
		return fmt.Errorf("enable AI: %w", err)
	}
	for _, def := range []string{workflows.Settlement, workflows.Dunning} {
		if _, err := c.Workflows.RegisterWorkflow(ctx, &v1.RegisterWorkflowRequest{DefinitionJson: def}); err != nil &&
			connect.CodeOf(err) != connect.CodeAlreadyExists {
			return fmt.Errorf("register workflow: %w", err)
		}
	}
	payload, _ := structpb.NewStruct(map[string]any{"template": "weekly-digest"})
	_, err := c.Cron.CreateSchedule(ctx, &v1.CreateScheduleRequest{
		Name: "weekly-digest", Queue: "reports", CronExpr: "0 9 * * 1", Timezone: "Asia/Kolkata",
		MisfirePolicy: "fire_once", JobTemplate: &v1.JobTemplate{Kind: "report.render", Payload: payload},
	})
	if err != nil && connect.CodeOf(err) != connect.CodeAlreadyExists {
		return fmt.Errorf("create schedule: %w", err)
	}
	return nil
}

func enqueue(ctx context.Context, c *kairos.Client, n int) error {
	r := rand.New(rand.NewPCG(7, 11))
	for i := range n {
		var req *v1.EnqueueRequest
		switch i % 4 {
		case 0, 1:
			to := fmt.Sprintf("customer%03d@example.com", i)
			if r.IntN(12) == 0 {
				to = fmt.Sprintf("closed%03d@example.org", i) // mailbox no longer exists
			}
			req = &v1.EnqueueRequest{Queue: "emails", Kind: "email.send", Payload: must(map[string]any{
				"to": to, "template": "receipt", "customer_id": fmt.Sprintf("cus_%04d", i),
			})}
		case 2:
			req = &v1.EnqueueRequest{Queue: "billing", Kind: "invoice.charge", Payload: must(map[string]any{
				"customer_id": fmt.Sprintf("cus_%04d", i), "amount_minor": 1000 + r.IntN(90000), "currency": "INR",
			})}
		default:
			req = &v1.EnqueueRequest{Queue: "reports", Kind: "report.render", Payload: must(map[string]any{
				"template":    []string{"monthly-statement", "tax-summary", "weekly-digest"}[r.IntN(3)],
				"customer_id": fmt.Sprintf("cus_%04d", i),
			})}
		}
		req.IdempotencyKey = fmt.Sprintf("demo-%d-%d", time.Now().Unix(), i)
		if _, err := c.Enqueue(ctx, req); err != nil {
			return fmt.Errorf("enqueue: %w", err)
		}
	}
	return nil
}

func registerHandlers(w *kairos.Worker) {
	pause := func(ctx context.Context, lo, hi int) error {
		select {
		case <-time.After(time.Duration(lo+rand.IntN(hi-lo)) * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	w.Handle("email.send", func(ctx context.Context, t *kairos.Task) (any, error) {
		to, _ := t.Payload["to"].(string)
		if err := pause(ctx, 20, 120); err != nil {
			return nil, err
		}
		if strings.HasPrefix(to, "closed") {
			return nil, kairos.Permanent(fmt.Errorf("smtp: 550 5.1.1 <%s>: recipient address rejected: mailbox unavailable", to))
		}
		return map[string]any{"delivered_to": to, "attempt": t.Attempt}, nil
	})
	w.Handle("invoice.charge", func(ctx context.Context, t *kairos.Task) (any, error) {
		if err := pause(ctx, 40, 200); err != nil {
			return nil, err
		}
		switch rand.IntN(20) {
		case 0:
			return nil, errors.New("payments: POST https://api.payments.example/v1/charges: 429 Too Many Requests (rate_limited); retry after 2s")
		case 1:
			return nil, kairos.Permanent(errors.New("payments: card_declined: insufficient_funds"))
		}
		return map[string]any{"charge_id": fmt.Sprintf("ch_%08x", rand.Uint32()), "status": "succeeded"}, nil
	})
	w.Handle("report.render", func(ctx context.Context, t *kairos.Task) (any, error) {
		tpl, _ := t.Payload["template"].(string)
		if err := pause(ctx, 100, 400); err != nil {
			return nil, err
		}
		if tpl == "tax-summary" && rand.IntN(3) == 0 {
			return nil, errors.New(`template: tax-summary:14:22: executing "tax-summary" at <.Customer.VATID>: map has no entry for key "VATID"`)
		}
		return map[string]any{"pages": 1 + rand.IntN(12), "template": tpl}, nil
	})
	ok := func(ctx context.Context, _ *kairos.Task) (any, error) {
		return map[string]any{"ok": true}, pause(ctx, 30, 150)
	}
	for _, k := range []string{"settle.start", "settle.fetch", "settle.reconcile", "settle.report", "billing.receipt", "billing.email", "billing.escalate"} {
		w.Handle(k, ok)
	}
	w.Handle("billing.charge", func(ctx context.Context, _ *kairos.Task) (any, error) {
		if err := pause(ctx, 30, 150); err != nil {
			return nil, err
		}
		if rand.IntN(2) == 0 {
			return map[string]any{"status": "ok"}, nil
		}
		return map[string]any{"status": "failed"}, nil
	})
}

func must(m map[string]any) *structpb.Struct {
	s, err := structpb.NewStruct(m)
	if err != nil {
		panic(err)
	}
	return s
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
