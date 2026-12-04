-- name: InsertOutbox :exec
INSERT INTO calculate.outbox (id, type, payload) VALUES ($1, $2, $3);

-- name: LockOutboxBatch :many
-- Run inside a transaction; other relays skip the locked rows.
SELECT id, type, payload
FROM calculate.outbox
ORDER BY created_at, id
LIMIT sqlc.arg(row_limit)
FOR UPDATE SKIP LOCKED;

-- name: DeleteOutbox :exec
DELETE FROM calculate.outbox WHERE id = $1;
