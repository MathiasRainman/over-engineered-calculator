-- name: EnsurePlayer :exec
-- Creates the player, or keeps the username current when one is given.
INSERT INTO game.players (user_id, username, settled_at, press_at, active_at)
VALUES (sqlc.arg(user_id), sqlc.arg(username), sqlc.arg(now), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (user_id) DO UPDATE SET username = EXCLUDED.username
WHERE EXCLUDED.username <> '' AND game.players.username <> EXCLUDED.username;

-- name: LockPlayer :one
SELECT user_id, username,
       balance_mantissa, balance_exponent, produced_mantissa, produced_exponent,
       total_mantissa, total_exponent, multiplier_mantissa, multiplier_exponent,
       refactors, presses, calculations, owned, upgrades, settled_at, press_at,
       active_at, bonus_at
FROM game.players
WHERE user_id = $1
FOR UPDATE;

-- name: UpdatePlayer :exec
UPDATE game.players SET
    balance_mantissa = $2, balance_exponent = $3,
    produced_mantissa = $4, produced_exponent = $5,
    total_mantissa = $6, total_exponent = $7,
    multiplier_mantissa = $8, multiplier_exponent = $9,
    refactors = $10, presses = $11, calculations = $12,
    owned = $13, upgrades = $14, settled_at = $15, press_at = $16,
    active_at = $17, bonus_at = $18,
    updated_at = now()
WHERE user_id = $1;

-- name: InsertProcessedEvent :execrows
-- Returns 0 when the event was processed before.
INSERT INTO game.processed_events (event_id) VALUES ($1)
ON CONFLICT (event_id) DO NOTHING;

-- name: TouchProcessedEvent :exec
-- A redelivery starts the id's retention again.
UPDATE game.processed_events SET processed_at = now() WHERE event_id = $1;

-- name: DeleteProcessedEventsBefore :execrows
DELETE FROM game.processed_events WHERE processed_at < sqlc.arg(before);

-- name: InsertAchievement :exec
INSERT INTO game.achievements (user_id, achievement, event_id, earned_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, achievement) DO NOTHING;

-- name: ListAchievements :many
SELECT achievement, earned_at
FROM game.achievements
WHERE user_id = $1
ORDER BY earned_at, achievement;

-- name: Leaderboard :many
-- Game amounts are never negative: zero last, then by exponent and mantissa.
SELECT username, total_mantissa, total_exponent
FROM game.players
WHERE username <> ''
ORDER BY (total_mantissa > 0) DESC, total_exponent DESC, total_mantissa DESC, user_id
LIMIT sqlc.arg(row_limit);

-- name: DeletePlayer :exec
-- Its achievements go with it (ON DELETE CASCADE).
DELETE FROM game.players WHERE user_id = $1;

-- name: MarkRemoved :exec
-- Moves the user's watermark to now, never back.
INSERT INTO game.removals (user_id, removed_at) VALUES ($1, now())
ON CONFLICT (user_id) DO UPDATE SET removed_at = greatest(removals.removed_at, excluded.removed_at);

-- name: EnsureRemovals :exec
INSERT INTO game.removals (user_id) VALUES ($1)
ON CONFLICT (user_id) DO NOTHING;

-- name: RemovedSince :one
-- Whether the user removed their game at or after created_at. FOR SHARE
-- makes a removal in progress finish first, and a removal wait for this
-- transaction.
SELECT removed_at >= sqlc.arg(created_at)::timestamptz AS removed
FROM game.removals
WHERE user_id = $1
FOR SHARE;
