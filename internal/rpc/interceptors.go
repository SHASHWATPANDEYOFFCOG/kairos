package rpc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

const (
	procSignup = "/kairos.v1.AuthService/Signup"
	procLogin  = "/kairos.v1.AuthService/Login"
)

// required lists the minimum role per procedure. Procedures not listed are
// refused (fail closed), so a new RPC can't ship unprotected by omission.
var required = map[string]auth.Role{
	"/kairos.v1.AuthService/Logout":              auth.RoleViewer,
	"/kairos.v1.AuthService/CreateApiKey":        auth.RoleAdmin,
	"/kairos.v1.AuthService/ListApiKeys":         auth.RoleAdmin,
	"/kairos.v1.AuthService/RevokeApiKey":        auth.RoleAdmin,
	"/kairos.v1.AuthService/RotateSigningSecret": auth.RoleAdmin,
	"/kairos.v1.QueueService/CreateQueue":        auth.RoleAdmin,
	"/kairos.v1.QueueService/UpdateQueue":        auth.RoleAdmin,
	"/kairos.v1.QueueService/PauseQueue":         auth.RoleAdmin,
	"/kairos.v1.QueueService/ResumeQueue":        auth.RoleAdmin,
	"/kairos.v1.QueueService/ListQueues":         auth.RoleViewer,
	"/kairos.v1.QueueService/GetQueueStats":      auth.RoleViewer,

	"/kairos.v1.JobService/Enqueue":        auth.RoleDeveloper,
	"/kairos.v1.JobService/EnqueueBatch":   auth.RoleDeveloper,
	"/kairos.v1.JobService/GetJob":         auth.RoleViewer,
	"/kairos.v1.JobService/ListJobs":       auth.RoleViewer,
	"/kairos.v1.JobService/ListAttempts":   auth.RoleViewer,
	"/kairos.v1.JobService/ListJobEvents":  auth.RoleViewer,
	"/kairos.v1.JobService/ListDeadJobs":   auth.RoleViewer,
	"/kairos.v1.JobService/CancelJob":      auth.RoleOperator,
	"/kairos.v1.JobService/RetryJob":       auth.RoleOperator,
	"/kairos.v1.JobService/ReplayDeadJobs": auth.RoleOperator,

	"/kairos.v1.WorkerService/Poll":             auth.RoleDeveloper,
	"/kairos.v1.WorkerService/Heartbeat":        auth.RoleDeveloper,
	"/kairos.v1.WorkerService/Complete":         auth.RoleDeveloper,
	"/kairos.v1.WorkerService/Fail":             auth.RoleDeveloper,
	"/kairos.v1.WorkerService/GetSigningSecret": auth.RoleDeveloper, // further restricted in the handler

	"/kairos.v1.ClusterService/ListNodes":         auth.RoleViewer,
	"/kairos.v1.ClusterService/ListPartitions":    auth.RoleViewer,
	"/kairos.v1.ClusterService/ListClusterEvents": auth.RoleViewer,
	"/kairos.v1.ClusterService/ListWorkers":       auth.RoleViewer,

	"/kairos.v1.CronService/CreateSchedule":  auth.RoleDeveloper,
	"/kairos.v1.CronService/UpdateSchedule":  auth.RoleDeveloper,
	"/kairos.v1.CronService/PauseSchedule":   auth.RoleDeveloper,
	"/kairos.v1.CronService/DeleteSchedule":  auth.RoleDeveloper,
	"/kairos.v1.CronService/ListSchedules":   auth.RoleViewer,
	"/kairos.v1.CronService/PreviewSchedule": auth.RoleViewer,

	"/kairos.v1.WorkflowService/RegisterWorkflow":  auth.RoleDeveloper,
	"/kairos.v1.WorkflowService/StartWorkflow":     auth.RoleDeveloper,
	"/kairos.v1.WorkflowService/CancelWorkflowRun": auth.RoleDeveloper,
	"/kairos.v1.WorkflowService/GetWorkflowRun":    auth.RoleViewer,
	"/kairos.v1.WorkflowService/ListWorkflows":     auth.RoleViewer,
	"/kairos.v1.WorkflowService/ListRuns":          auth.RoleViewer,

	"/kairos.v1.AiService/GetAiSettings":        auth.RoleViewer,
	"/kairos.v1.AiService/UpdateAiSettings":     auth.RoleAdmin,
	"/kairos.v1.AiService/GetAiUsage":           auth.RoleViewer,
	"/kairos.v1.AiService/GetTriage":            auth.RoleViewer,
	"/kairos.v1.AiService/SubmitTriageFeedback": auth.RoleDeveloper,
	"/kairos.v1.AiService/ListFailureGroups":    auth.RoleViewer,
	"/kairos.v1.AiService/GetFailureGroup":      auth.RoleViewer,
	"/kairos.v1.AiService/CreateIncidentNote":   auth.RoleDeveloper,
	"/kairos.v1.AiService/SearchKnowledge":      auth.RoleViewer,
	"/kairos.v1.AiService/ListDocuments":        auth.RoleViewer,
	"/kairos.v1.AiService/UpsertDocument":       auth.RoleDeveloper,
	"/kairos.v1.AiService/DraftSchedule":        auth.RoleViewer,
	"/kairos.v1.AiService/AskCopilot":           auth.RoleViewer,
	"/kairos.v1.AiService/ListCopilotSessions":  auth.RoleViewer,
	"/kairos.v1.AiService/GetCopilotSession":    auth.RoleViewer,
}

var public = map[string]bool{procSignup: true, procLogin: true, "/kairos.v1.AuthService/Refresh": true}

// requestIDInterceptor tags every call with an id, echoed in the
// Kairos-Request-Id response header and in every error message.
func requestIDInterceptor(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		id := hex.EncodeToString(b)
		if info, ok := connect.CallInfoForServerContext(ctx); ok {
			info.ResponseHeader().Set("Kairos-Request-Id", id)
		}
		return next(context.WithValue(ctx, requestIDKey{}, id), spec, stream)
	}
}

func recoveryInterceptor(log *slog.Logger) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) (err error) {
			defer func() {
				if r := recover(); r != nil {
					log.ErrorContext(ctx, "panic in handler", "procedure", spec.Procedure, "panic", r, "request_id", requestID(ctx))
					err = newErr(ctx, connect.CodeInternal, "internal error")
				}
			}()
			return next(ctx, spec, stream)
		}
	}
}

// authInterceptor authenticates "Authorization: Bearer <JWT | kr_… API key>",
// checks scope and role, and attaches the principal to the context.
func authInterceptor(pool *pgxpool.Pool, signer *auth.Signer, log *slog.Logger) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			if public[spec.Procedure] {
				return next(ctx, spec, stream)
			}
			need, known := required[spec.Procedure]
			if !known {
				return newErr(ctx, connect.CodePermissionDenied, "procedure not permitted")
			}
			info, _ := connect.CallInfoForServerContext(ctx)
			token, ok := strings.CutPrefix(info.RequestHeader().Get("Authorization"), "Bearer ")
			if !ok || token == "" {
				return newErr(ctx, connect.CodeUnauthenticated, "missing bearer credentials")
			}
			var p tenancy.Principal
			var err error
			if strings.HasPrefix(token, "kr_") {
				p, err = authenticateAPIKey(ctx, pool, token, spec.Procedure)
			} else {
				p, err = authenticateJWT(signer, token)
			}
			if errors.Is(err, errScope) {
				return newErr(ctx, connect.CodePermissionDenied, "API key scope does not allow %s", spec.Procedure)
			}
			if err != nil {
				log.InfoContext(ctx, "authentication failed", "procedure", spec.Procedure, "reason", err.Error(), "request_id", requestID(ctx))
				return newErr(ctx, connect.CodeUnauthenticated, "invalid credentials")
			}
			// A leaked key must not be able to mint or revoke keys: credential
			// management needs a human session.
			if p.UserID == nil && strings.HasPrefix(spec.Procedure, "/kairos.v1.AuthService/") {
				return newErr(ctx, connect.CodePermissionDenied, "API keys cannot manage credentials; sign in as a user")
			}
			if !p.Role.AtLeast(need) {
				return newErr(ctx, connect.CodePermissionDenied, "requires role %s", need)
			}
			return next(tenancy.With(ctx, p), spec, stream)
		}
	}
}

var errScope = errors.New("key scope does not allow this procedure")

func authenticateAPIKey(ctx context.Context, pool *pgxpool.Pool, key, procedure string) (tenancy.Principal, error) {
	prefix, scope, err := auth.ParseAPIKey(key)
	if err != nil {
		return tenancy.Principal{}, err
	}
	if !auth.ScopeAllows(scope, procedure) {
		return tenancy.Principal{}, errScope
	}
	var row q.ApiKey
	err = tenancy.Tx(ctx, pool, tenancy.Scope{}, func(qs *q.Queries) error {
		var e error
		row, e = qs.LookupAPIKey(ctx, prefix)
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		_ = auth.Verify(key, dummyHash) // same work as a real miss, so timing doesn't reveal valid prefixes
		return tenancy.Principal{}, errors.New("unknown key")
	}
	if err != nil {
		return tenancy.Principal{}, err
	}
	if row.RevokedAt != nil {
		return tenancy.Principal{}, errors.New("key revoked")
	}
	if err := auth.Verify(key, row.Hash); err != nil {
		return tenancy.Principal{}, err
	}
	// A full-scope key acts as a tenant admin (only admins can create keys);
	// worker/ingest keys are confined by ScopeAllows above.
	role := auth.RoleAdmin
	if scope != auth.ScopeFull {
		role = auth.RoleDeveloper
	}
	return tenancy.Principal{TenantID: row.TenantID, Role: role, Scope: scope, Actor: "apikey:" + prefix}, nil
}

func authenticateJWT(signer *auth.Signer, token string) (tenancy.Principal, error) {
	c, err := signer.Parse(token, time.Now())
	if err != nil {
		return tenancy.Principal{}, err
	}
	tid, err := uuid.Parse(c.TenantID)
	if err != nil {
		return tenancy.Principal{}, err
	}
	uid, err := uuid.Parse(c.Subject)
	if err != nil {
		return tenancy.Principal{}, err
	}
	role, err := auth.ParseRole(c.Role)
	if err != nil {
		return tenancy.Principal{}, err
	}
	return tenancy.Principal{TenantID: tid, UserID: &uid, Role: role, Actor: "user:" + uid.String()}, nil
}

// dummyHash is verified on lookup misses (unknown key, unknown email) so a
// miss costs the same argon2id work as a hit.
var dummyHash = func() string {
	h, err := auth.Hash("kairos-timing-equaliser", auth.DefaultParams)
	if err != nil {
		panic(err)
	}
	return h
}()
