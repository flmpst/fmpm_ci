-- Track the last runner-supplied log sequence number accepted for a job.
--
-- Runner log sequences are independent from server-assigned job_logs.seq.
-- Persisting the high-water mark lets the server retry-ignore duplicate
-- batches without comparing against server-side sequence numbers.
ALTER TABLE jobs ADD COLUMN last_runner_log_seq INTEGER NOT NULL DEFAULT 0;
