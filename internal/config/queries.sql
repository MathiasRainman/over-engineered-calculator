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
INSERT INTO config.outbox (id, type, payload) VALUES ($1, $2, $3);

-- name: LockOutboxBatch :many
-- Run inside a transaction; other relays skip the locked rows.
SELECT id, type, payload
FROM config.outbox
ORDER BY created_at, id
LIMIT sqlc.arg(row_limit)
FOR UPDATE SKIP LOCKED;

-- name: DeleteOutbox :exec
DELETE FROM config.outbox WHERE id = $1;
