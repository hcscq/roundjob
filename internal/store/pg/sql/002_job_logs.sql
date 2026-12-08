-- Open-log indexes for the 15s MarkTimeouts sweep, and the same definitions
-- as 001_init.sql so databases that already applied 001 pick them up.
-- Completed rows leave these partial indexes when their code changes.
-- The key is trigger_time, not trigger_time + timeout, because timestamptz
-- plus interval is not immutable and cannot be indexed.

CREATE INDEX IF NOT EXISTS job_logs_handle_open_idx
    ON job_logs (trigger_time)
    WHERE handle_code = 0 AND trigger_code = 200 AND executor_timeout > 0;

CREATE INDEX IF NOT EXISTS job_logs_trigger_open_idx
    ON job_logs (trigger_time)
    WHERE trigger_code = 0 AND handle_code = 0;
