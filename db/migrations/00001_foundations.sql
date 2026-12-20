-- Phase 1 foundations: runtime roles, tenancy/auth tables, queues, row-level security.
-- Forward-only: never edit this file once applied; add a new migration instead.

-- +goose Up

-- Roles. Production creates them (with real secrets) before migrating; here we
-- only make sure they exist so grants below succeed. kairos_api is subject to
-- RLS; kairos_scheduler bypasses it and is used only by partition-owned loops
-- whose writes are fenced.
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'kairos_api') THEN
    CREATE ROLE kairos_api NOLOGIN;
  END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'kairos_scheduler') THEN
    CREATE ROLE kairos_scheduler NOLOGIN BYPASSRLS;
  END IF;
END
$$;
-- +goose StatementEnd

-- The tenant for the current transaction, set by the request path with
-- set_config('app.tenant_id', $1, true) (= SET LOCAL). Missing -> NULL ->
-- every policy is false -> zero rows, never an error-prone default.
-- +goose StatementBegin
CREATE FUNCTION app_tenant() RETURNS uuid LANGUAGE sql STABLE AS $$
  SELECT nullif(current_setting('app.tenant_id', true), '')::uuid
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION app_user() RETURNS uuid LANGUAGE sql STABLE AS $$
  SELECT nullif(current_setting('app.user_id', true), '')::uuid
$$;
-- +goose StatementEnd

CREATE TABLE tenants (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  name text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  created_at timestamptz NOT NULL DEFAULT now());

-- Users are global identities (one person may belong to several tenants);
-- they hold no tenant data, so no RLS. Login looks them up by email.
CREATE TABLE users (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  email text NOT NULL,
  password_hash text NOT NULL,            -- argon2id PHC string
  created_at timestamptz NOT NULL DEFAULT now());
CREATE UNIQUE INDEX users_email ON users (lower(email));

CREATE TABLE memberships (
  tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  role text NOT NULL CHECK (role IN ('viewer','developer','operator','admin')),
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, user_id));
CREATE INDEX memberships_user ON memberships (user_id);

CREATE TABLE api_keys (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  name text NOT NULL,
  prefix text NOT NULL UNIQUE,            -- visible, e.g. kr_live_9d2e1a7c
  hash text NOT NULL,                     -- argon2id of the full key
  scope text NOT NULL CHECK (scope IN ('full','worker','ingest')),
  created_by uuid REFERENCES users,
  created_at timestamptz NOT NULL DEFAULT now(),
  last_used_at timestamptz,
  revoked_at timestamptz);
CREATE INDEX api_keys_tenant ON api_keys (tenant_id, created_at DESC);

CREATE TABLE refresh_tokens (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  token_hash text NOT NULL UNIQUE,        -- sha256 of a 32-byte random token
  expires_at timestamptz NOT NULL,
  revoked_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now());

CREATE TABLE signing_secrets (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  secret bytea NOT NULL,                  -- needed in clear to sign callbacks; at-rest encryption is future work
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz);                -- set to now()+24h on rotation (overlap window)
CREATE INDEX signing_secrets_tenant ON signing_secrets (tenant_id, created_at DESC);

CREATE TABLE audit_log (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  tenant_id uuid NOT NULL,
  actor text NOT NULL,                    -- 'user:<id>' | 'apikey:<prefix>'
  action text NOT NULL,
  target text,
  detail jsonb NOT NULL DEFAULT '{}',
  at timestamptz NOT NULL DEFAULT now());
CREATE INDEX audit_log_tenant ON audit_log (tenant_id, at DESC);

CREATE TABLE queues (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  tenant_id uuid NOT NULL REFERENCES tenants ON DELETE CASCADE,
  name text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9._-]{0,62}$' OR name LIKE '\_ai.%'),
  system boolean NOT NULL DEFAULT false,
  weight int NOT NULL DEFAULT 1 CHECK (weight BETWEEN 1 AND 100),
  max_concurrency int NOT NULL DEFAULT 100 CHECK (max_concurrency > 0),
  inflight int NOT NULL DEFAULT 0 CHECK (inflight >= 0),
  rate_limit_per_sec int CHECK (rate_limit_per_sec IS NULL OR rate_limit_per_sec > 0),
  default_max_attempts int NOT NULL DEFAULT 5 CHECK (default_max_attempts BETWEEN 1 AND 100),
  default_timeout_s int NOT NULL DEFAULT 300 CHECK (default_timeout_s BETWEEN 1 AND 86400),
  backoff_base_ms int NOT NULL DEFAULT 1000 CHECK (backoff_base_ms > 0),
  backoff_max_ms int NOT NULL DEFAULT 600000 CHECK (backoff_max_ms >= backoff_base_ms),
  paused boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, name));
CREATE INDEX queues_list ON queues (tenant_id, created_at, id);

-- Row-level security. Policies apply to kairos_api only; the scheduler role
-- has BYPASSRLS and the migrator owns the tables.
ALTER TABLE tenants         ENABLE ROW LEVEL SECURITY;
ALTER TABLE memberships     ENABLE ROW LEVEL SECURITY;
ALTER TABLE api_keys        ENABLE ROW LEVEL SECURITY;
ALTER TABLE refresh_tokens  ENABLE ROW LEVEL SECURITY;
ALTER TABLE signing_secrets ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_log       ENABLE ROW LEVEL SECURITY;
ALTER TABLE queues          ENABLE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON tenants TO kairos_api
  USING (id = app_tenant()) WITH CHECK (id = app_tenant());
-- A user can see their own memberships across tenants (to pick one at login).
CREATE POLICY tenant_isolation ON memberships TO kairos_api
  USING (tenant_id = app_tenant() OR user_id = app_user())
  WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON api_keys TO kairos_api
  USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON refresh_tokens TO kairos_api
  USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON signing_secrets TO kairos_api
  USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON audit_log TO kairos_api
  USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());
CREATE POLICY tenant_isolation ON queues TO kairos_api
  USING (tenant_id = app_tenant()) WITH CHECK (tenant_id = app_tenant());

-- Authentication runs before the tenant is known. Instead of loosening RLS,
-- these SECURITY DEFINER functions (running as the table owner) return exactly
-- the one row needed to authenticate, and nothing else.
-- +goose StatementBegin
CREATE FUNCTION auth_lookup_api_key(p_prefix text)
RETURNS TABLE (id uuid, tenant_id uuid, hash text, scope text, revoked_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public AS $$
  SELECT id, tenant_id, hash, scope, revoked_at FROM api_keys WHERE prefix = p_prefix
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION auth_lookup_refresh_token(p_hash text)
RETURNS TABLE (id uuid, tenant_id uuid, user_id uuid, expires_at timestamptz, revoked_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public AS $$
  SELECT id, tenant_id, user_id, expires_at, revoked_at FROM refresh_tokens WHERE token_hash = p_hash
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION auth_lookup_api_key(text), auth_lookup_refresh_token(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION auth_lookup_api_key(text), auth_lookup_refresh_token(text) TO kairos_api;

GRANT USAGE ON SCHEMA public TO kairos_api, kairos_scheduler;
GRANT SELECT, INSERT, UPDATE ON tenants, users, memberships, api_keys, refresh_tokens, signing_secrets, queues TO kairos_api;
GRANT DELETE ON memberships, signing_secrets TO kairos_api;
GRANT SELECT, INSERT ON audit_log TO kairos_api;     -- append-only for the API
GRANT SELECT, UPDATE ON queues TO kairos_scheduler;   -- inflight counter (Phase 2)

-- +goose Down
DROP FUNCTION IF EXISTS auth_lookup_refresh_token(text);
DROP FUNCTION IF EXISTS auth_lookup_api_key(text);
DROP TABLE IF EXISTS queues, audit_log, signing_secrets, refresh_tokens, api_keys, memberships, users, tenants;
DROP FUNCTION IF EXISTS app_user();
DROP FUNCTION IF EXISTS app_tenant();
