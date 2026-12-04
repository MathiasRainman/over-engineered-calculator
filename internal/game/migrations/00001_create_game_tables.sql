-- +goose Up
-- postgres.Migrate creates the schema: CREATE SCHEMA needs a right the service role lacks.
-- Every amount is a magnitude value in two columns, mantissa and exponent
-- (ADR 0008), normalized: the mantissa is in [1, 10) or the zero (0, 0).
-- Game amounts are never negative, so (nonzero, exponent, mantissa) orders them.
CREATE TABLE game.players (
    user_id              text             PRIMARY KEY,
    -- The token's preferred_username, for the leaderboard; '' until the
    -- player opens their game. Never the e-mail.
    username             text             NOT NULL DEFAULT '',
    balance_mantissa     double precision NOT NULL DEFAULT 0 CHECK (balance_mantissa >= 0),
    balance_exponent     integer          NOT NULL DEFAULT 0,
    -- Digits produced in this run; a refactor resets it.
    produced_mantissa    double precision NOT NULL DEFAULT 0 CHECK (produced_mantissa >= 0),
    produced_exponent    integer          NOT NULL DEFAULT 0,
    -- Digits produced over all runs; the leaderboard ranks it.
    total_mantissa       double precision NOT NULL DEFAULT 0 CHECK (total_mantissa >= 0),
    total_exponent       integer          NOT NULL DEFAULT 0,
    multiplier_mantissa  double precision NOT NULL DEFAULT 1 CHECK (multiplier_mantissa > 0),
    multiplier_exponent  integer          NOT NULL DEFAULT 0,
    refactors            bigint           NOT NULL DEFAULT 0 CHECK (refactors >= 0),
    presses              bigint           NOT NULL DEFAULT 0 CHECK (presses >= 0),
    calculations         bigint           NOT NULL DEFAULT 0 CHECK (calculations >= 0),
    -- Operators owned, {"add": 3, ...}; a missing id is none.
    owned                jsonb            NOT NULL DEFAULT '{}',
    upgrades             text[]           NOT NULL DEFAULT '{}',
    settled_at           timestamptz      NOT NULL,
    -- The press allowance runs from here; see the presses rule.
    press_at             timestamptz      NOT NULL,
    created_at           timestamptz      NOT NULL DEFAULT now(),
    updated_at           timestamptz      NOT NULL DEFAULT now()
);

CREATE INDEX players_leaderboard_idx ON game.players
    ((total_mantissa > 0) DESC, total_exponent DESC, total_mantissa DESC, user_id)
    WHERE username <> '';

-- Ids of consumed events, so a redelivered event pays nothing twice.
CREATE TABLE game.processed_events (
    event_id      uuid        PRIMARY KEY,
    processed_at  timestamptz NOT NULL DEFAULT now()
);

-- Each achievement once per player; event_id is the event that earned it.
CREATE TABLE game.achievements (
    user_id      text        NOT NULL REFERENCES game.players (user_id) ON DELETE CASCADE,
    achievement  text        NOT NULL,
    event_id     uuid        NOT NULL,
    earned_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, achievement)
);

-- +goose Down
DROP TABLE game.achievements;
DROP TABLE game.processed_events;
DROP TABLE game.players;
