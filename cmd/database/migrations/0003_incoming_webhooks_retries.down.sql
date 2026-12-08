BEGIN;

DROP INDEX IF EXISTS incoming_webhooks_retry_idx;

ALTER TABLE incoming_webhooks
    DROP COLUMN IF EXISTS next_retry_at,
    DROP COLUMN IF EXISTS retry_count;

COMMIT;
