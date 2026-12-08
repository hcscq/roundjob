-- List-by-app uses (app_name, id DESC). MarkTimeouts only closes rows that
-- still have handle_code = 0, so the open-trigger index matches that predicate.
-- Databases that already created the older trigger_code-only index get it replaced.

CREATE INDEX IF NOT EXISTS job_logs_app_id_idx ON job_logs (app_name, id DESC);

DROP INDEX IF EXISTS job_logs_trigger_open_idx;

CREATE INDEX job_logs_trigger_open_idx
    ON job_logs (trigger_time)
    WHERE trigger_code = 0 AND handle_code = 0;
