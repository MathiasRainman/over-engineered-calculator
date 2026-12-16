-- name: InsertLogin :exec
INSERT INTO gateway.logins (state_hash, nonce, verifier, expires_at) VALUES ($1, $2, $3, $4);

-- name: TakeLogin :one
DELETE FROM gateway.logins WHERE state_hash = $1 AND expires_at > now()
RETURNING nonce, verifier;

-- name: DeleteExpired :exec
WITH l AS (DELETE FROM gateway.logins WHERE logins.expires_at <= now())
DELETE FROM gateway.sessions WHERE sessions.expires_at <= now();

-- name: InsertSession :exec
INSERT INTO gateway.sessions (id_hash, user_id, username, tokens, access_expires_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetSession :one
SELECT * FROM gateway.sessions WHERE id_hash = $1 AND expires_at > now();

-- name: LockSession :one
SELECT * FROM gateway.sessions WHERE id_hash = $1 AND expires_at > now() FOR UPDATE;

-- name: UpdateSession :exec
UPDATE gateway.sessions SET tokens = $2, access_expires_at = $3, expires_at = $4 WHERE id_hash = $1;

-- name: DeleteSession :one
DELETE FROM gateway.sessions WHERE id_hash = $1 RETURNING *;

-- name: DeleteUserSessions :exec
DELETE FROM gateway.sessions WHERE user_id = $1;
