package rpc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

// MinPasswordLen follows NIST SP 800-63B's guidance of length over complexity rules.
const MinPasswordLen = 12

// AuthServer implements kairos.v1.AuthService.
type AuthServer struct {
	pool   *pgxpool.Pool
	signer *auth.Signer
	params auth.Params
	log    *slog.Logger
}

func (s *AuthServer) Signup(ctx context.Context, req *v1.SignupRequest) (*v1.SignupResponse, error) {
	email := strings.TrimSpace(req.GetEmail())
	if _, err := mail.ParseAddress(email); err != nil || len(email) > 254 {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "invalid email")
	}
	if len(req.GetPassword()) < MinPasswordLen || len(req.GetPassword()) > 256 {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "password must be %d-256 characters", MinPasswordLen)
	}
	name := strings.TrimSpace(req.GetTenantName())
	if name == "" || len(name) > 100 {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "tenant_name must be 1-100 characters")
	}
	hash, err := auth.Hash(req.GetPassword(), s.params)
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "password hash")
	}
	tenantID := uuid.Must(uuid.NewV7())
	var user q.User
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &tenantID}, func(qs *q.Queries) error {
		if _, e := qs.CreateTenant(ctx, q.CreateTenantParams{ID: tenantID, Name: name}); e != nil {
			return e
		}
		var e error
		if user, e = qs.CreateUser(ctx, q.CreateUserParams{Email: email, PasswordHash: hash}); e != nil {
			return e
		}
		if e := qs.CreateMembership(ctx, q.CreateMembershipParams{TenantID: tenantID, UserID: user.ID, Role: auth.RoleAdmin.String()}); e != nil {
			return e
		}
		return audit(ctx, qs, tenancy.Principal{TenantID: tenantID, Actor: "user:" + user.ID.String()}, "tenant.signup", email, nil)
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "account "+email)
	}
	tok, _, err := s.signer.Issue(user.ID.String(), tenantID.String(), auth.RoleAdmin, time.Now())
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "token")
	}
	return &v1.SignupResponse{TenantId: tenantID.String(), UserId: user.ID.String(), AccessToken: tok}, nil
}

func (s *AuthServer) Login(ctx context.Context, req *v1.LoginRequest) (*v1.LoginResponse, error) {
	var user q.User
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{}, func(qs *q.Queries) error {
		var e error
		user, e = qs.GetUserByEmail(ctx, strings.TrimSpace(req.GetEmail()))
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		_ = auth.Verify(req.GetPassword(), dummyHash) // equal work, so timing doesn't reveal registered emails
		return nil, newErr(ctx, connect.CodeUnauthenticated, "invalid email or password")
	}
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "user")
	}
	if auth.Verify(req.GetPassword(), user.PasswordHash) != nil {
		return nil, newErr(ctx, connect.CodeUnauthenticated, "invalid email or password")
	}
	var ms []q.ListMembershipsForUserRow
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{User: &user.ID}, func(qs *q.Queries) error {
		var e error
		ms, e = qs.ListMembershipsForUser(ctx, user.ID)
		return e
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "memberships")
	}
	if len(ms) == 0 {
		return nil, newErr(ctx, connect.CodePermissionDenied, "user belongs to no tenant")
	}
	role, err := auth.ParseRole(ms[0].Role) // tenant switching is future work: first membership wins
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "membership role")
	}
	tok, exp, err := s.signer.Issue(user.ID.String(), ms[0].TenantID.String(), role, time.Now())
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "token")
	}
	return &v1.LoginResponse{AccessToken: tok, ExpiresAt: timestamppb.New(exp)}, nil
}

var scopeFromProto = map[v1.ApiKeyScope]auth.Scope{
	v1.ApiKeyScope_API_KEY_SCOPE_FULL: auth.ScopeFull, v1.ApiKeyScope_API_KEY_SCOPE_WORKER: auth.ScopeWorker,
	v1.ApiKeyScope_API_KEY_SCOPE_INGEST: auth.ScopeIngest,
}
var scopeToProto = map[string]v1.ApiKeyScope{
	"full": v1.ApiKeyScope_API_KEY_SCOPE_FULL, "worker": v1.ApiKeyScope_API_KEY_SCOPE_WORKER, "ingest": v1.ApiKeyScope_API_KEY_SCOPE_INGEST,
}

func ts(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func (s *AuthServer) CreateApiKey(ctx context.Context, req *v1.CreateApiKeyRequest) (*v1.CreateApiKeyResponse, error) {
	p := principal(ctx)
	scope, ok := scopeFromProto[req.GetScope()]
	if !ok {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "scope must be FULL, WORKER or INGEST")
	}
	name := strings.TrimSpace(req.GetName())
	if name == "" || len(name) > 100 {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "name must be 1-100 characters")
	}
	full, prefix, err := auth.NewAPIKey(scope)
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "api key")
	}
	hash, err := auth.Hash(full, s.params)
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "api key hash")
	}
	var row q.CreateAPIKeyRow
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var e error
		row, e = qs.CreateAPIKey(ctx, q.CreateAPIKeyParams{TenantID: p.TenantID, Name: name, Prefix: prefix,
			Hash: hash, Scope: string(scope), CreatedBy: p.UserID})
		if e != nil {
			return e
		}
		return audit(ctx, qs, p, "apikey.create", prefix, map[string]string{"scope": string(scope)})
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "api key")
	}
	return &v1.CreateApiKeyResponse{Secret: full, Key: &v1.ApiKey{
		Id: row.ID.String(), Name: row.Name, Prefix: row.Prefix, Scope: scopeToProto[row.Scope],
		CreatedAt: timestamppb.New(row.CreatedAt),
	}}, nil
}

func (s *AuthServer) ListApiKeys(ctx context.Context, _ *v1.ListApiKeysRequest) (*v1.ListApiKeysResponse, error) {
	p := principal(ctx)
	var rows []q.ListAPIKeysRow
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var e error
		rows, e = qs.ListAPIKeys(ctx, p.TenantID)
		return e
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "api keys")
	}
	resp := &v1.ListApiKeysResponse{}
	for _, r := range rows {
		resp.Keys = append(resp.Keys, &v1.ApiKey{Id: r.ID.String(), Name: r.Name, Prefix: r.Prefix,
			Scope: scopeToProto[r.Scope], CreatedAt: timestamppb.New(r.CreatedAt), LastUsedAt: ts(r.LastUsedAt), RevokedAt: ts(r.RevokedAt)})
	}
	return resp, nil
}

func (s *AuthServer) RevokeApiKey(ctx context.Context, req *v1.RevokeApiKeyRequest) (*v1.RevokeApiKeyResponse, error) {
	p := principal(ctx)
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "invalid id")
	}
	var n int64
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var e error
		if n, e = qs.RevokeAPIKey(ctx, q.RevokeAPIKeyParams{TenantID: p.TenantID, ID: id}); e != nil || n == 0 {
			return e
		}
		return audit(ctx, qs, p, "apikey.revoke", id.String(), nil)
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "api key")
	}
	if n == 0 {
		return nil, newErr(ctx, connect.CodeNotFound, "api key not found or already revoked")
	}
	return &v1.RevokeApiKeyResponse{}, nil
}

// Refresh-token rotation and signing-secret rotation are not built yet; they
// say so explicitly rather than pretending.
func (s *AuthServer) Refresh(ctx context.Context, _ *v1.RefreshRequest) (*v1.RefreshResponse, error) {
	return nil, newErr(ctx, connect.CodeUnimplemented, "refresh tokens are not implemented yet")
}
func (s *AuthServer) Logout(ctx context.Context, _ *v1.LogoutRequest) (*v1.LogoutResponse, error) {
	return nil, newErr(ctx, connect.CodeUnimplemented, "logout is not implemented yet (access tokens expire in 15 minutes)")
}

// RotateSigningSecret creates a new 32-byte callback signing secret. Every
// older secret gets a 24 h overlap window so receivers can accept both while
// they switch over. The new secret is returned once, hex-encoded.
func (s *AuthServer) RotateSigningSecret(ctx context.Context, _ *v1.RotateSigningSecretRequest) (*v1.RotateSigningSecretResponse, error) {
	p := principal(ctx)
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, dbErr(ctx, s.log, err, "rotate signing secret")
	}
	resp := &v1.RotateSigningSecretResponse{Secret: hex.EncodeToString(secret)}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		prev, err := qs.ExpireCurrentSigningSecrets(ctx, p.TenantID)
		if err != nil {
			return err
		}
		for _, t := range prev {
			if t != nil {
				resp.PreviousExpiresAt = timestamppb.New(*t)
			}
		}
		if err := qs.InsertSigningSecret(ctx, q.InsertSigningSecretParams{TenantID: p.TenantID, Secret: secret}); err != nil {
			return err
		}
		return audit(ctx, qs, p, "signing_secret.rotate", "", nil)
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "rotate signing secret")
	}
	return resp, nil
}
