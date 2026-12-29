-- RoundJob incremental schema 003:
-- Composite index for per-job time-range trend queries and log time filtering.

CREATE INDEX IF NOT EXISTS job_logs_job_trigger_time_idx
    ON job_logs (job_id, trigger_time DESC);
