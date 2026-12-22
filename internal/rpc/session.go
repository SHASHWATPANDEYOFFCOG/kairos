package rpc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

// Browser sessions: a 15-minute access token held in memory plus a rotating
// refresh token in an HttpOnly cookie scoped to the AuthService path, so page
// scripts can never read it and no other RPC ever receives it.
const (
	RefreshCookie = "kairos_refresh"
	RefreshTTL    = 30 * 24 * time.Hour
	refreshPath   = "/kairos.v1.AuthService/"
)

func hashRefresh(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// issueRefresh stores a new refresh token and sets it as the response cookie.
func (s *AuthServer) issueRefresh(ctx context.Context, qs *q.Queries, tenantID, userID uuid.UUID, now time.Time) error {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	exp := now.Add(RefreshTTL)
	if err := qs.InsertRefreshToken(ctx, q.InsertRefreshTokenParams{TenantID: tenantID, UserID: userID,
		TokenHash: hashRefresh(token), ExpiresAt: exp}); err != nil {
		return err
	}
	s.setCookie(ctx, &http.Cookie{Name: RefreshCookie, Value: token, Path: refreshPath, Expires: exp,
		MaxAge: int(RefreshTTL.Seconds()), HttpOnly: true, Secure: s.secureCookies, SameSite: http.SameSiteStrictMode})
	return nil
}

func (s *AuthServer) clearCookie(ctx context.Context) {
	s.setCookie(ctx, &http.Cookie{Name: RefreshCookie, Value: "", Path: refreshPath, MaxAge: -1,
		HttpOnly: true, Secure: s.secureCookies, SameSite: http.SameSiteStrictMode})
}

func (s *AuthServer) setCookie(ctx context.Context, c *http.Cookie) {
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		info.ResponseHeader().Add("Set-Cookie", c.String())
	}
}

// presentedRefresh reads the refresh cookie from the request headers.
func presentedRefresh(ctx context.Context) string {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return ""
	}
	r := http.Request{Header: http.Header{"Cookie": info.RequestHeader().Values("Cookie")}}
	c, err := r.Cookie(RefreshCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

var errSessionInvalid = errors.New("session invalid")

// Refresh rotates the refresh token and returns a new access token. Every
// token is single-use: presenting one that was already rotated means it was
// copied, so all of that user's sessions in the tenant are revoked.
func (s *AuthServer) Refresh(ctx context.Context, _ *v1.RefreshRequest) (*v1.RefreshResponse, error) {
	token := presentedRefresh(ctx)
	if token == "" {
		return nil, newErr(ctx, connect.CodeUnauthenticated, "no session")
	}
	now := time.Now()
	var row q.RefreshToken
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{}, func(qs *q.Queries) error {
		var e error
		row, e = qs.LookupRefreshToken(ctx, hashRefresh(token))
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		s.clearCookie(ctx)
		return nil, newErr(ctx, connect.CodeUnauthenticated, "session expired")
	}
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "session")
	}

	var role auth.Role
	reuse := row.RevokedAt != nil
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &row.TenantID}, func(qs *q.Queries) error {
		p := tenancy.Principal{TenantID: row.TenantID, UserID: &row.UserID, Actor: "user:" + row.UserID.String()}
		if reuse {
			if _, e := qs.RevokeUserRefreshTokens(ctx, q.RevokeUserRefreshTokensParams{TenantID: row.TenantID, UserID: row.UserID}); e != nil {
				return e
			}
			return audit(ctx, qs, p, "session.refresh_reuse", row.ID.String(), nil)
		}
		if !row.ExpiresAt.After(now) {
			return errSessionInvalid
		}
		n, e := qs.RevokeRefreshToken(ctx, q.RevokeRefreshTokenParams{TenantID: row.TenantID, ID: row.ID})
		if e != nil {
			return e
		}
		if n == 0 { // a concurrent refresh won the race with the same token
			return errSessionInvalid
		}
		r, e := qs.GetMembershipRole(ctx, q.GetMembershipRoleParams{TenantID: row.TenantID, UserID: row.UserID})
		if e != nil {
			return e
		}
		if role, e = auth.ParseRole(r); e != nil {
			return e
		}
		return s.issueRefresh(ctx, qs, row.TenantID, row.UserID, now)
	})
	if err != nil && !errors.Is(err, errSessionInvalid) && !errors.Is(err, pgx.ErrNoRows) {
		return nil, dbErr(ctx, s.log, err, "session")
	}
	if reuse || err != nil { // reused, expired, raced, or the membership is gone
		s.clearCookie(ctx)
		return nil, newErr(ctx, connect.CodeUnauthenticated, "session expired")
	}
	tok, exp, err := s.signer.Issue(row.UserID.String(), row.TenantID.String(), role, now)
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "token")
	}
	return &v1.RefreshResponse{AccessToken: tok, ExpiresAt: timestamppb.New(exp)}, nil
}

// Logout revokes the presented refresh token and clears the cookie. The
// current access token stays valid until it expires (at most 15 minutes);
// the browser discards it immediately.
func (s *AuthServer) Logout(ctx context.Context, _ *v1.LogoutRequest) (*v1.LogoutResponse, error) {
	p := principal(ctx)
	if token := presentedRefresh(ctx); token != "" {
		var row q.RefreshToken
		err := tenancy.Tx(ctx, s.pool, tenancy.Scope{}, func(qs *q.Queries) error {
			var e error
			row, e = qs.LookupRefreshToken(ctx, hashRefresh(token))
			return e
		})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return nil, dbErr(ctx, s.log, err, "session")
		case row.TenantID == p.TenantID:
			err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
				if _, e := qs.RevokeRefreshToken(ctx, q.RevokeRefreshTokenParams{TenantID: p.TenantID, ID: row.ID}); e != nil {
					return e
				}
				return audit(ctx, qs, p, "session.logout", row.ID.String(), nil)
			})
			if err != nil {
				return nil, dbErr(ctx, s.log, err, "session")
			}
		}
	}
	s.clearCookie(ctx)
	return &v1.LogoutResponse{}, nil
}
