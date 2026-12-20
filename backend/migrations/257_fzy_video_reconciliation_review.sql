-- Only a confirmed completion without token usage starts this clock. Existing
-- reservations keep their status, tariff, and hold until individually verified.
ALTER TABLE fzy_video_billing_jobs
    ADD COLUMN IF NOT EXISTS missing_usage_since TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS missing_usage_checks INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS next_reconcile_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS review_requested_at TIMESTAMPTZ;

ALTER TABLE fzy_video_billing_jobs
    DROP CONSTRAINT IF EXISTS fzy_video_billing_jobs_status_check,
    ADD CONSTRAINT fzy_video_billing_jobs_status_check CHECK (
        status IN ('reserved', 'pending', 'settled', 'released') OR
        (status = 'manual_review' AND billing_mode = 'token' AND task_id IS NOT NULL
         AND missing_usage_since IS NOT NULL AND review_requested_at IS NOT NULL
         AND next_reconcile_at IS NULL AND settled_at IS NULL AND actual_amount IS NULL
         AND COALESCE(output_tokens, 0) = 0)
    );
