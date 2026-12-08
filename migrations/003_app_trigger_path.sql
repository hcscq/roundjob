-- Per-app executor trigger path. Empty inherits ROUNDJOB_EXECUTOR_TRIGGER_PATH.
-- Fresh installs already have the column from 001_init.sql. This adds it
-- for databases that applied 001 before the column existed.

ALTER TABLE apps ADD COLUMN IF NOT EXISTS trigger_path TEXT NOT NULL DEFAULT '';

ALTER TABLE apps DROP CONSTRAINT IF EXISTS apps_trigger_path_chk;

ALTER TABLE apps ADD CONSTRAINT apps_trigger_path_chk CHECK (
    trigger_path = ''
    OR (
        trigger_path ~ '^/[^[:space:]?#]{0,127}$'
        AND position('..' in trigger_path) = 0
    )
);
