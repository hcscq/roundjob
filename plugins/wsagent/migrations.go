package wsagent

import "github.com/roundjob/roundjob/pkg/plugin"

// Migrations returns PostgreSQL DDL owned exclusively by plugins/wsagent (p_wsagent_* tables).
func (p *Plugin) Migrations() []plugin.Migration {
	return []plugin.Migration{
		{
			Version: "001_init",
			SQL: `
CREATE TABLE IF NOT EXISTS p_wsagent_nodes (
    node_id           TEXT PRIMARY KEY,
    app_name          TEXT NOT NULL DEFAULT '',
    pod_id            TEXT NOT NULL DEFAULT '',
    hostname          TEXT NOT NULL DEFAULT '',
    os                TEXT NOT NULL DEFAULT '',
    arch              TEXT NOT NULL DEFAULT '',
    version           TEXT NOT NULL DEFAULT '',
    labels_json       JSONB NOT NULL DEFAULT '{}'::jsonb,
    handlers_json     JSONB NOT NULL DEFAULT '[]'::jsonb,
    capabilities_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    status            TEXT NOT NULL DEFAULT 'ONLINE',
    last_seen_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    connected_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS p_wsagent_nodes_app_idx
    ON p_wsagent_nodes (app_name, status);

CREATE TABLE IF NOT EXISTS p_wsagent_log_meta (
    log_id      BIGINT PRIMARY KEY,
    total_bytes BIGINT NOT NULL DEFAULT 0,
    total_lines INT NOT NULL DEFAULT 0,
    truncated   BOOLEAN NOT NULL DEFAULT FALSE,
    ended       BOOLEAN NOT NULL DEFAULT FALSE,
    status      TEXT NOT NULL DEFAULT '',
    ended_at    TIMESTAMPTZ,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS p_wsagent_log_meta_updated_idx
    ON p_wsagent_log_meta (updated_at);

CREATE TABLE IF NOT EXISTS p_wsagent_log_chunks (
    id         BIGSERIAL PRIMARY KEY,
    log_id     BIGINT NOT NULL,
    seq        BIGINT NOT NULL,
    from_line  INT NOT NULL,
    to_line    INT NOT NULL,
    content    TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (log_id, seq)
);

CREATE INDEX IF NOT EXISTS p_wsagent_log_chunks_log_seq_idx
    ON p_wsagent_log_chunks (log_id, seq);
`,
		},
	}
}
