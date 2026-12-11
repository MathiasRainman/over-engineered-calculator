-- +goose Up
-- When each user last cleared their history. An event for a calculation
-- made at or before it writes no entry, whenever it arrives (ADR 0003).
-- A row with '-infinity' is a user who never cleared: the consumer makes it
-- so it has a row to lock against a concurrent clear.
CREATE TABLE history.clears (
    user_id     text        PRIMARY KEY,
    cleared_at  timestamptz NOT NULL DEFAULT '-infinity'
);

-- +goose Down
DROP TABLE history.clears;
