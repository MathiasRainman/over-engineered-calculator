-- name: InsertEntry :exec
INSERT INTO history.entries (id, user_id, expression, canonical, result, exact, angle_unit, precision, created_at, steps)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (id) DO NOTHING;

-- name: GetEntry :one
SELECT id, expression, canonical, result, exact, angle_unit, precision, created_at, user_id, steps
FROM history.entries
WHERE user_id = $1 AND id = $2;

-- name: ListEntries :many
SELECT id, expression, canonical, result, exact, angle_unit, precision, created_at, user_id, steps
FROM history.entries
WHERE user_id = $1
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListEntriesBefore :many
SELECT id, expression, canonical, result, exact, angle_unit, precision, created_at, user_id, steps
FROM history.entries
WHERE user_id = $1 AND (created_at, id) < (sqlc.arg(created_at)::timestamptz, sqlc.arg(id)::uuid)
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: DeleteUserEntries :execrows
DELETE FROM history.entries WHERE user_id = $1;

-- name: InsertProcessedEvent :execrows
-- Returns 0 when the event was processed before.
INSERT INTO history.processed_events (event_id) VALUES ($1)
ON CONFLICT (event_id) DO NOTHING;
