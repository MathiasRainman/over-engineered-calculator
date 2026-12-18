-- name: InsertMessage :execrows
-- Returns 0 when the message is stored already: a redelivery.
INSERT INTO deadletter.messages (id, message_id, source_subscription, source_topic, event_id, type, delivery_attempts, published_at, payload, traceparent)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (source_subscription, message_id) DO NOTHING;

-- name: ListMessages :many
-- Metadata only: the payload is never listed. Without a cursor it starts at
-- the newest; with one, after the row the cursor names.
SELECT id, message_id, source_subscription, source_topic, event_id, type, delivery_attempts, published_at, received_at, status, replayed_at, replayed_by
FROM deadletter.messages
WHERE sqlc.narg(after_received_at)::timestamptz IS NULL
   OR (received_at, id) < (sqlc.narg(after_received_at)::timestamptz, sqlc.narg(after_id)::uuid)
ORDER BY received_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: MarkReplayed :one
-- No row when the message does not exist or was replayed before.
UPDATE deadletter.messages
SET status = 'replayed', replayed_at = now(), replayed_by = sqlc.arg(replayed_by)::text
WHERE id = sqlc.arg(id) AND status = 'dead'
RETURNING id, message_id, source_subscription, source_topic, event_id, type, delivery_attempts, published_at, received_at, status, replayed_at, replayed_by;

-- name: MessageExists :one
SELECT EXISTS (SELECT 1 FROM deadletter.messages WHERE id = $1);

-- name: InsertReplay :exec
-- The payload goes from the message to the outbox without leaving Postgres.
INSERT INTO deadletter.outbox (id, topic, event_id, type, payload, traceparent)
SELECT sqlc.arg(outbox_id)::uuid, m.source_topic, m.event_id, m.type, m.payload, m.traceparent
FROM deadletter.messages m
WHERE m.id = sqlc.arg(dead_letter_id)::uuid;

-- name: LockOutboxBatch :many
-- Run inside a transaction; other relays skip the locked rows.
SELECT id, topic, event_id, type, payload, traceparent, attempts
FROM deadletter.outbox
WHERE retry_at <= now()
ORDER BY created_at, id
LIMIT sqlc.arg(row_limit)
FOR UPDATE SKIP LOCKED;

-- name: DeleteOutbox :exec
DELETE FROM deadletter.outbox WHERE id = $1;

-- name: DeferOutbox :exec
-- After a failed publish the row waits 2^attempts seconds, at most a minute.
UPDATE deadletter.outbox
SET attempts = attempts + 1,
    retry_at = now() + least(interval '1 second' * power(2, least(attempts, 6)), interval '1 minute')
WHERE id = $1;

-- name: DeleteExpired :execrows
-- Retention (ADR 0011): 30 days after a replay, 90 days after arrival when
-- never replayed.
DELETE FROM deadletter.messages
WHERE (status = 'replayed' AND replayed_at < now() - interval '30 days')
   OR (status = 'dead' AND received_at < now() - interval '90 days');

-- name: DeleteUserMessages :execrows
-- Every dead letter, dead or replayed, whose payload carries the user id.
DELETE FROM deadletter.messages
WHERE deadletter.payload_user_id(payload) = sqlc.arg(user_id)::text;

-- name: DeleteUserReplays :execrows
-- Replays of the user's dead letters still waiting in the outbox.
DELETE FROM deadletter.outbox
WHERE deadletter.payload_user_id(payload) = sqlc.arg(user_id)::text;

-- name: OutboxBacklog :one
-- The relay's reading for the outbox gauges: replays waiting; age is 0 when
-- the outbox is empty.
SELECT count(*)::bigint AS rows,
       coalesce(extract(epoch FROM now() - min(created_at)), 0)::float8 AS oldest_seconds
FROM deadletter.outbox;

-- name: DeadBacklog :one
-- The relay's reading for the dead-letter gauges: messages still dead; age is
-- 0 when there are none.
SELECT count(*)::bigint AS rows,
       coalesce(extract(epoch FROM now() - min(received_at)), 0)::float8 AS oldest_seconds
FROM deadletter.messages
WHERE status = 'dead';
