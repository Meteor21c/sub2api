-- Reuse the durable video hold and settlement ledger for per-task tariffs.
ALTER TABLE fzy_video_billing_jobs
    DROP CONSTRAINT fzy_video_billing_tariff_units_check,
    ADD CONSTRAINT fzy_video_billing_tariff_units_check CHECK (
        (billing_mode = 'token' AND official_per_million > 0 AND sale_per_million > 0)
        OR (billing_mode = 'second' AND official_per_second > 0
            AND sale_per_second > 0 AND duration_seconds BETWEEN 3 AND 30)
        OR (billing_mode = 'task' AND currency = 'CNY' AND duration_seconds BETWEEN 0 AND 30
            AND COALESCE((price_snapshot->>'sale_per_task')::NUMERIC, 0) > 0
            AND COALESCE((price_snapshot->>'upstream_per_task')::NUMERIC, 0) > 0)
    ) NOT VALID;

ALTER TABLE fzy_video_billing_jobs VALIDATE CONSTRAINT fzy_video_billing_tariff_units_check;
