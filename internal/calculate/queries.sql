-- name: InsertOutbox :exec
INSERT INTO calculate.outbox (id, type, payload, traceparent) VALUES ($1, $2, $3, $4);

-- name: LockOutboxBatch :many
-- Run inside a transaction; other relays skip the locked rows.
SELECT id, type, payload, traceparent, attempts
FROM calculate.outbox
WHERE retry_at <= now()
ORDER BY created_at, id
LIMIT sqlc.arg(row_limit)
FOR UPDATE SKIP LOCKED;

-- name: DeleteOutbox :exec
DELETE FROM calculate.outbox WHERE id = $1;

-- name: DeferOutbox :exec
-- After a failed publish the row waits 2^attempts seconds, at most a minute.
UPDATE calculate.outbox
SET attempts = attempts + 1,
    retry_at = now() + least(interval '1 second' * power(2, least(attempts, 6)), interval '1 minute')
WHERE id = $1;

-- name: OutboxBacklog :one
-- The relay's reading for the outbox gauges; age is 0 when the outbox is empty.
SELECT count(*)::bigint AS rows,
       coalesce(extract(epoch FROM now() - min(created_at)), 0)::float8 AS oldest_seconds
FROM calculate.outbox;
