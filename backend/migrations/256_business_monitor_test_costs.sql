-- Only daily accounting totals survive expiry of the 24-hour benchmark jobs.
-- Keep no prompts, responses, job IDs, credentials or customer identifiers here.
CREATE TABLE IF NOT EXISTS business_monitor_test_costs (
    day DATE NOT NULL,
    account_id BIGINT NOT NULL CHECK (account_id > 0),
    runs BIGINT NOT NULL CHECK (runs > 0),
    manual_runs BIGINT NOT NULL CHECK (manual_runs BETWEEN 0 AND runs),
    priced_runs BIGINT NOT NULL CHECK (priced_runs BETWEEN 0 AND runs),
    estimated_cost NUMERIC(28,12) NOT NULL CHECK (estimated_cost >= 0),
    PRIMARY KEY (day, account_id)
);

-- Today's pre-upgrade jobs lack a cache split and a contemporaneous rate
-- snapshot. Count them as unpriced. Never reconstruct or rewrite closed days.
INSERT INTO business_monitor_test_costs(day, account_id, runs, manual_runs, priced_runs, estimated_cost)
SELECT (completed_at AT TIME ZONE 'Asia/Shanghai')::date, upstream_account_id,
       count(*), count(*) FILTER (WHERE manual), 0, 0
FROM model_test_jobs
WHERE source='scheduled' AND status='succeeded' AND upstream_account_id > 0
  AND (completed_at AT TIME ZONE 'Asia/Shanghai')::date = (NOW() AT TIME ZONE 'Asia/Shanghai')::date
GROUP BY 1, 2
ON CONFLICT (day, account_id) DO NOTHING;
