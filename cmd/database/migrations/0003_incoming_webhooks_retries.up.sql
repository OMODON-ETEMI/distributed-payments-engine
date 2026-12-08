BEGIN;

ALTER TABLE incoming_webhooks
    ADD COLUMN IF NOT EXISTS retry_count integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS next_retry_at timestamptz;

CREATE INDEX IF NOT EXISTS incoming_webhooks_retry_idx
    ON incoming_webhooks (status, next_retry_at, created_at ASC)
    WHERE status IN ('pending', 'failed');

COMMIT;
