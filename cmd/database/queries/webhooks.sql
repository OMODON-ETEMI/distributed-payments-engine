-- name: CreateIncomingWebhook :one
INSERT INTO incoming_webhooks (
    provider,
    external_event_id,
    event_type,
    payload,
    headers,
    status
) VALUES (
    @provider,
    @external_event_id,
    @event_type,
    @payload::jsonb,
    @headers::jsonb,
    'pending'
) RETURNING *;

-- name: GetIncomingWebhookByID :one
SELECT * FROM incoming_webhooks WHERE id = @id::uuid LIMIT 1;

-- name: GetIncomingWebhookByExternalID :one
-- Used to prevent duplicate processing of the same event from the same provider
SELECT * FROM incoming_webhooks 
WHERE provider = @provider AND external_event_id = @external_event_id 
LIMIT 1;

-- name: ListPendingIncomingWebhooks :many
WITH selected_webhooks AS (
    SELECT id
    FROM incoming_webhooks
    WHERE status IN ('pending', 'failed')
      AND (next_retry_at IS NULL OR next_retry_at <= now())
    ORDER BY created_at ASC
    LIMIT $1
    FOR UPDATE SKIP LOCKED
)
UPDATE incoming_webhooks
SET
    status = 'processing',
    updated_at = now()
FROM selected_webhooks
WHERE incoming_webhooks.id = selected_webhooks.id
RETURNING incoming_webhooks.*;

-- name: UpdateIncomingWebhookStatus :one
UPDATE incoming_webhooks
SET status = @status,
    processed_at = CASE WHEN @status IN ('success', 'processed') THEN now() ELSE processed_at END,
    error_message = @error_message,
    updated_at = now()
WHERE id = @id::uuid
RETURNING *;

-- name: MarkIncomingWebhookFailed :one
UPDATE incoming_webhooks
SET status        = CASE WHEN retry_count + 1 >= 5 THEN 'dead_letter' ELSE 'failed' END,
    retry_count   = retry_count + 1,
    next_retry_at = CASE WHEN retry_count + 1 >= 5 THEN NULL ELSE now() + (power(2, retry_count) * interval '1 second') END,
    error_message = @error_message,
    updated_at    = now()
WHERE id = @id::uuid
RETURNING *;

-- name: ResetStuckIncomingWebhooks :exec
UPDATE incoming_webhooks
SET status = 'pending',
    retry_count = retry_count + 1,
    updated_at = now()
WHERE status = 'processing' AND updated_at < now() - INTERVAL '5 minutes';
