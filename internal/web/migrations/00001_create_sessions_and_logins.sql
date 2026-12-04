-- +goose Up
-- A login in progress, keyed by the hash of the state in its cookie (ADR 0007).
CREATE TABLE gateway.logins (
    state_hash bytea PRIMARY KEY,
    nonce text NOT NULL,
    verifier text NOT NULL,
    expires_at timestamptz NOT NULL
);

-- A web session, keyed by the hash of the id in its cookie. tokens is
-- AES-GCM sealed; the row ends with the refresh token.
CREATE TABLE gateway.sessions (
    id_hash bytea PRIMARY KEY,
    user_id text NOT NULL,
    username text NOT NULL,
    tokens bytea NOT NULL,
    access_expires_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL
);

-- +goose Down
DROP TABLE gateway.sessions;
DROP TABLE gateway.logins;
