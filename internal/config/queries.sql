-- name: LockChanges :exec
-- Run first in a change's transaction: one change at a time, so versions
-- rise by one without gaps.
LOCK TABLE config.changes IN EXCLUSIVE MODE;

-- name: CurrentVersion :one
SELECT coalesce(max(version), 0)::bigint AS version FROM config.changes;

-- name: InsertChange :exec
INSERT INTO config.changes (version, changed_by, settings) VALUES ($1, $2, $3);

-- name: UpsertSetting :exec
INSERT INTO config.settings (key, value, version) VALUES ($1, $2, $3)
ON CONFLICT (key) DO UPDATE SET value = excluded.value, version = excluded.version;

-- name: DeleteSetting :exec
-- Unsets a key: without a row it takes the catalogue's default.
DELETE FROM config.settings WHERE key = $1;

-- name: ListSettings :many
SELECT key, value FROM config.settings ORDER BY key;

-- name: InsertOutbox :exec
INSERT INTO config.outbox (id, type, payload, traceparent) VALUES ($1, $2, $3, $4);

-- name: LockOutboxBatch :many
-- Run inside a transaction; other relays skip the locked rows.
SELECT id, type, payload, traceparent, attempts
FROM config.outbox
WHERE retry_at <= now()
ORDER BY created_at, id
LIMIT sqlc.arg(row_limit)
FOR UPDATE SKIP LOCKED;

-- name: DeleteOutbox :exec
DELETE FROM config.outbox WHERE id = $1;

-- name: DeferOutbox :exec
-- After a failed publish the row waits 2^attempts seconds, at most a minute.
UPDATE config.outbox
SET attempts = attempts + 1,
    retry_at = now() + least(interval '1 second' * power(2, least(attempts, 6)), interval '1 minute')
WHERE id = $1;

-- name: OutboxBacklog :one
-- The relay's reading for the outbox gauges; age is 0 when the outbox is empty.
SELECT count(*)::bigint AS rows,
       coalesce(extract(epoch FROM now() - min(created_at)), 0)::float8 AS oldest_seconds
FROM config.outbox;
