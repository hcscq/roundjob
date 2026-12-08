-- RoundJob authoritative schema.
-- Registry heartbeats, trigger locks, and route cursors live in Redis.
-- Kubernetes credentials are never stored here: only file paths and in-cluster flags.

CREATE TABLE IF NOT EXISTS users (
    id BIGSERIAL PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'ADMIN',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT users_role_chk CHECK (role IN ('ADMIN', 'OPERATOR', 'VIEWER'))
);

CREATE TABLE IF NOT EXISTS role_permissions (
    role TEXT NOT NULL,
    permission TEXT NOT NULL,
    PRIMARY KEY (role, permission)
);

INSERT INTO role_permissions (role, permission) VALUES
    ('ADMIN', '*'),
    ('OPERATOR', 'job:read'),
    ('OPERATOR', 'job:write'),
    ('OPERATOR', 'job:trigger'),
    ('OPERATOR', 'k8s:read'),
    ('OPERATOR', 'k8s:write'),
    ('VIEWER', 'job:read'),
    ('VIEWER', 'k8s:read')
ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS apps (
    id BIGSERIAL PRIMARY KEY,
    app_name TEXT NOT NULL UNIQUE,
    title TEXT NOT NULL,
    address_type SMALLINT NOT NULL DEFAULT 0,
    address_list TEXT NOT NULL DEFAULT '',
    trigger_path TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT apps_address_type_chk CHECK (address_type IN (0, 1)),
    CONSTRAINT apps_name_chk CHECK (app_name ~ '^[A-Za-z][A-Za-z0-9_-]{0,63}$'),
    CONSTRAINT apps_title_chk CHECK (length(btrim(title)) > 0),
    CONSTRAINT apps_trigger_path_chk CHECK (
        trigger_path = ''
        OR (
            trigger_path ~ '^/[^[:space:]?#]{0,127}$'
            AND position('..' in trigger_path) = 0
        )
    )
);

CREATE TABLE IF NOT EXISTS jobs (
    id BIGSERIAL PRIMARY KEY,
    app_name TEXT NOT NULL REFERENCES apps (app_name) ON UPDATE CASCADE ON DELETE RESTRICT,
    job_desc TEXT NOT NULL,
    cron TEXT NOT NULL,
    route_strategy TEXT NOT NULL,
    block_strategy TEXT NOT NULL DEFAULT 'SERIAL_EXECUTION',
    executor_handler TEXT NOT NULL,
    executor_param TEXT NOT NULL DEFAULT '',
    executor_timeout INTEGER NOT NULL DEFAULT 0,
    fail_retry_count INTEGER NOT NULL DEFAULT 0,
    glue_type TEXT NOT NULL DEFAULT 'BEAN',
    misfire_strategy TEXT NOT NULL DEFAULT 'DO_NOTHING',
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    author TEXT NOT NULL DEFAULT '',
    alarm_email TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT jobs_desc_chk CHECK (length(btrim(job_desc)) > 0),
    CONSTRAINT jobs_timeout_chk CHECK (executor_timeout >= 0),
    CONSTRAINT jobs_retry_chk CHECK (fail_retry_count >= 0 AND fail_retry_count <= 10)
);

CREATE INDEX IF NOT EXISTS jobs_app_name_idx ON jobs (app_name);
CREATE INDEX IF NOT EXISTS jobs_enabled_idx ON jobs (enabled);

CREATE TABLE IF NOT EXISTS job_logs (
    id BIGSERIAL PRIMARY KEY,
    job_id BIGINT NOT NULL,
    app_name TEXT NOT NULL,
    executor_address TEXT NOT NULL DEFAULT '',
    executor_handler TEXT NOT NULL DEFAULT '',
    executor_param TEXT NOT NULL DEFAULT '',
    executor_timeout INTEGER NOT NULL DEFAULT 0,
    trigger_time TIMESTAMPTZ NOT NULL,
    trigger_time_ms BIGINT NOT NULL,
    trigger_code INTEGER NOT NULL DEFAULT 0,
    trigger_msg TEXT NOT NULL DEFAULT '',
    handle_time TIMESTAMPTZ,
    handle_code INTEGER NOT NULL DEFAULT 0,
    handle_msg TEXT NOT NULL DEFAULT '',
    route_strategy TEXT NOT NULL DEFAULT '',
    attempt INTEGER NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Second line of defense against double-fire. The first line is the Redis NX lock.
CREATE UNIQUE INDEX IF NOT EXISTS job_logs_job_trigger_uidx ON job_logs (job_id, trigger_time_ms);
CREATE INDEX IF NOT EXISTS job_logs_trigger_time_idx ON job_logs (trigger_time DESC);
CREATE INDEX IF NOT EXISTS job_logs_job_idx ON job_logs (job_id, id DESC);

-- MarkTimeouts runs every 15s. These partial indexes cover the two open-row
-- predicates so the sweep does not scan completed logs.
-- timestamptz + interval is not immutable, so the timeout predicate cannot be
-- the index key. trigger_time < now is necessary when executor_timeout > 0,
-- and the UPDATE includes that comparison so the planner can use this index.
CREATE INDEX IF NOT EXISTS job_logs_handle_open_idx
    ON job_logs (trigger_time)
    WHERE handle_code = 0 AND trigger_code = 200 AND executor_timeout > 0;
CREATE INDEX IF NOT EXISTS job_logs_trigger_open_idx
    ON job_logs (trigger_time)
    WHERE trigger_code = 0 AND handle_code = 0;
CREATE INDEX IF NOT EXISTS job_logs_app_id_idx ON job_logs (app_name, id DESC);

CREATE TABLE IF NOT EXISTS k8s_clusters (
    id BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    api_server TEXT NOT NULL DEFAULT '',
    kubeconfig_path TEXT NOT NULL DEFAULT '',
    in_cluster BOOLEAN NOT NULL DEFAULT FALSE,
    namespace_allowlist TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT k8s_clusters_name_chk CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}$')
);
