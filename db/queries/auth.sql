-- Every tenant-scoped query also filters by tenant_id explicitly. RLS is the
-- backstop; the WHERE clause is the first line (defence in depth, architecture §4).

-- name: CreateTenant :one
INSERT INTO tenants (id, name) VALUES (@id, @name) RETURNING *;

-- name: CreateUser :one
INSERT INTO users (email, password_hash) VALUES (@email, @password_hash) RETURNING *;

-- name: GetUserByEmail :one
SELECT * FROM users WHERE lower(email) = lower(@email);

-- name: CreateMembership :exec
INSERT INTO memberships (tenant_id, user_id, role) VALUES (@tenant_id, @user_id, @role);

-- name: ListMembershipsForUser :many
SELECT tenant_id, role FROM memberships WHERE user_id = @user_id ORDER BY created_at;

-- name: CreateAPIKey :one
INSERT INTO api_keys (tenant_id, name, prefix, hash, scope, created_by)
VALUES (@tenant_id, @name, @prefix, @hash, @scope, sqlc.narg(created_by))
RETURNING id, name, prefix, scope, created_at, last_used_at, revoked_at;

-- name: ListAPIKeys :many
SELECT id, name, prefix, scope, created_at, last_used_at, revoked_at
FROM api_keys WHERE tenant_id = @tenant_id ORDER BY created_at DESC;

-- name: RevokeAPIKey :execrows
UPDATE api_keys SET revoked_at = now()
WHERE tenant_id = @tenant_id AND id = @id AND revoked_at IS NULL;

-- name: LookupAPIKey :one
-- Runs before the tenant is known, through the SECURITY DEFINER function.
SELECT * FROM auth_lookup_api_key(@prefix::text);

-- name: InsertAudit :exec
INSERT INTO audit_log (tenant_id, actor, action, target, detail)
VALUES (@tenant_id, @actor, @action, @target, @detail);

-- name: ExpireCurrentSigningSecrets :many
-- Starts the 24 h overlap window for every secret that has none yet.
UPDATE signing_secrets SET expires_at = now() + interval '24 hours'
WHERE tenant_id = @tenant_id AND expires_at IS NULL
RETURNING expires_at;

-- name: InsertSigningSecret :exec
INSERT INTO signing_secrets (tenant_id, secret) VALUES (@tenant_id, @secret);

-- name: CurrentSigningSecret :one
SELECT secret FROM signing_secrets
WHERE tenant_id = @tenant_id AND (expires_at IS NULL OR expires_at > now())
ORDER BY created_at DESC LIMIT 1;

-- name: InsertRefreshToken :exec
INSERT INTO refresh_tokens (tenant_id, user_id, token_hash, expires_at)
VALUES (@tenant_id, @user_id, @token_hash, @expires_at);

-- name: LookupRefreshToken :one
-- Runs before the tenant is known, through the SECURITY DEFINER function.
SELECT * FROM auth_lookup_refresh_token(@token_hash::text);

-- name: RevokeRefreshToken :execrows
UPDATE refresh_tokens SET revoked_at = now()
WHERE tenant_id = @tenant_id AND id = @id AND revoked_at IS NULL;

-- name: RevokeUserRefreshTokens :execrows
-- Reuse of a rotated token means it leaked: end every session of that user.
UPDATE refresh_tokens SET revoked_at = now()
WHERE tenant_id = @tenant_id AND user_id = @user_id AND revoked_at IS NULL;

-- name: GetMembershipRole :one
SELECT role FROM memberships WHERE tenant_id = @tenant_id AND user_id = @user_id;
