-- RoundJob incremental schema 002:
-- Pluggable executor types, task parameter schemas, job policies,
-- external identity support, fine-grained dynamic grants, and audit logs.
-- All timestamps use TIMESTAMPTZ (UTC).

ALTER TABLE apps
    ADD COLUMN IF NOT EXISTS executor_type TEXT NOT NULL DEFAULT 'xxl';

ALTER TABLE jobs
    ADD COLUMN IF NOT EXISTS executor_type TEXT NOT NULL DEFAULT 'xxl',
    ADD COLUMN IF NOT EXISTS params_schema JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS policy_json JSONB NOT NULL DEFAULT '{}'::jsonb;

CREATE INDEX IF NOT EXISTS jobs_executor_type_idx ON jobs (executor_type);

ALTER TABLE job_logs
    ADD COLUMN IF NOT EXISTS executor_type TEXT NOT NULL DEFAULT 'xxl',
    ADD COLUMN IF NOT EXISTS triggered_by TEXT NOT NULL DEFAULT 'scheduler';

CREATE INDEX IF NOT EXISTS job_logs_active_idx
    ON job_logs (job_id)
    WHERE handle_code = 0 AND trigger_code IN (0, 200);

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS provider TEXT NOT NULL DEFAULT 'local',
    ADD COLUMN IF NOT EXISTS external_subject TEXT,
    ADD COLUMN IF NOT EXISTS display_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS is_active BOOLEAN NOT NULL DEFAULT TRUE;

CREATE UNIQUE INDEX IF NOT EXISTS users_provider_ext_sub_uidx
    ON users (provider, external_subject)
    WHERE external_subject IS NOT NULL AND external_subject <> '';

ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_chk;
ALTER TABLE users ADD CONSTRAINT users_role_chk
    CHECK (role IN ('ADMIN', 'OPERATOR', 'VIEWER', 'PENDING'));

CREATE TABLE IF NOT EXISTS user_grants (
    id BIGSERIAL PRIMARY KEY,
    provider TEXT NOT NULL DEFAULT 'local',
    subject TEXT NOT NULL,
    plugin_id TEXT NOT NULL DEFAULT '*',
    app_pattern TEXT NOT NULL DEFAULT '*',
    job_pattern TEXT NOT NULL DEFAULT '*',
    actions JSONB NOT NULL DEFAULT '[]'::jsonb,
    param_bounds_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    expires_at TIMESTAMPTZ,
    note TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT user_grants_provider_chk CHECK (length(btrim(provider)) > 0),
    CONSTRAINT user_grants_subject_chk CHECK (length(btrim(subject)) > 0),
    CONSTRAINT user_grants_actions_chk CHECK (jsonb_typeof(actions) = 'array'),
    CONSTRAINT user_grants_bounds_chk CHECK (jsonb_typeof(param_bounds_json) = 'object')
);

CREATE INDEX IF NOT EXISTS user_grants_principal_enabled_idx
    ON user_grants (provider, subject, enabled)
    WHERE enabled = TRUE;

CREATE INDEX IF NOT EXISTS user_grants_expires_idx
    ON user_grants (expires_at)
    WHERE expires_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS audit_logs (
    id BIGSERIAL PRIMARY KEY,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor_subject TEXT NOT NULL,
    actor_role TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    resource_type TEXT NOT NULL,
    resource_id TEXT NOT NULL DEFAULT '',
    plugin_id TEXT NOT NULL DEFAULT '',
    app_name TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT 'SUCCESS',
    before_json JSONB,
    after_json JSONB,
    detail TEXT NOT NULL DEFAULT '',
    client_ip TEXT NOT NULL DEFAULT '',
    request_id TEXT NOT NULL DEFAULT '',
    instance_id TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS audit_logs_occurred_idx ON audit_logs (occurred_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS audit_logs_actor_idx ON audit_logs (actor_subject, occurred_at DESC);
CREATE INDEX IF NOT EXISTS audit_logs_resource_idx ON audit_logs (resource_type, resource_id, occurred_at DESC);

INSERT INTO role_permissions (role, permission) VALUES
    ('ADMIN', 'grant:read'),
    ('ADMIN', 'grant:write'),
    ('ADMIN', 'audit:read'),
    ('ADMIN', 'user:read'),
    ('ADMIN', 'user:write')
ON CONFLICT DO NOTHING;
