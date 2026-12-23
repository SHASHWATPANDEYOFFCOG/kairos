// Package kairos is the Go SDK for Kairos: a client for enqueueing jobs and a
// worker that polls every node, heartbeats leases and reports results.
//
//	w := kairos.NewWorker(kairos.WorkerOptions{URL: "http://localhost:8080", Token: workerKey,
//	    Queues: []string{"emails"}, Concurrency: 8})
//	w.Handle("send-receipt", func(ctx context.Context, t *kairos.Task) (any, error) { ... })
//	err := w.Run(ctx)
//
// Delivery is at-least-once: a handler may run more than once for one job
// (after a crash or an expired lease), so handlers should be idempotent;
// Task.IdempotencyKey helps. Results from a worker whose lease moved on are
// rejected by the server (ErrLeaseLost).
package kairos

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1/kairosv1connect"
)

// Version is reported to the server on Poll.
const Version = "0.1.0"

// Client wraps the Connect clients for one Kairos base URL.
type Client struct {
	URL       string
	Auth      kairosv1connect.AuthServiceClient
	Jobs      kairosv1connect.JobServiceClient
	Queues    kairosv1connect.QueueServiceClient
	Workers   kairosv1connect.WorkerServiceClient
	Cluster   kairosv1connect.ClusterServiceClient
	Cron      kairosv1connect.CronServiceClient
	Workflows kairosv1connect.WorkflowServiceClient
	AI        kairosv1connect.AiServiceClient
}

// NewClient returns a client authenticating with token (API key or JWT).
// httpClient may be nil.
func NewClient(baseURL, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	baseURL = strings.TrimRight(baseURL, "/")
	auth := func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok && token != "" {
				info.RequestHeader().Set("Authorization", "Bearer "+token)
			}
			return next(ctx, spec)
		}
	}
	cc := connect.NewClient(connecthttp.NewTransport(httpClient, baseURL), auth)
	return &Client{
		URL:       baseURL,
		Auth:      kairosv1connect.NewAuthServiceClient(cc),
		Jobs:      kairosv1connect.NewJobServiceClient(cc),
		Queues:    kairosv1connect.NewQueueServiceClient(cc),
		Workers:   kairosv1connect.NewWorkerServiceClient(cc),
		Cluster:   kairosv1connect.NewClusterServiceClient(cc),
		Cron:      kairosv1connect.NewCronServiceClient(cc),
		Workflows: kairosv1connect.NewWorkflowServiceClient(cc),
		AI:        kairosv1connect.NewAiServiceClient(cc),
	}
}

// Enqueue is a convenience wrapper around JobService.Enqueue.
func (c *Client) Enqueue(ctx context.Context, req *v1.EnqueueRequest) (*v1.EnqueueResponse, error) {
	return c.Jobs.Enqueue(ctx, req)
}

// ErrLeaseLost means the server rejected Complete/Fail because the lease
// token is stale: the job was re-leased elsewhere and this result is discarded.
var ErrLeaseLost = errors.New("kairos: lease lost; result discarded")

type permanent struct{ err error }

func (p permanent) Error() string { return p.err.Error() }
func (p permanent) Unwrap() error { return p.err }

// Permanent marks a handler error as non-retryable: the job goes straight to
// dead instead of being retried with backoff.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanent{err}
}

// IsPermanent reports whether err was wrapped with Permanent.
func IsPermanent(err error) bool {
	var p permanent
	return errors.As(err, &p)
}
