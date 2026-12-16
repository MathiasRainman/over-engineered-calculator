-- +goose Up
-- When each user last removed their game. An event for a calculation made
-- at or before it pays nothing and makes no player, whenever it arrives, as
-- history.clears does for the history (ADR 0003). A row with '-infinity' is
-- a user who never removed: the consumer makes it so it has a row to lock
-- against a concurrent removal.
CREATE TABLE game.removals (
    user_id     text        PRIMARY KEY,
    removed_at  timestamptz NOT NULL DEFAULT '-infinity'
);

-- +goose Down
DROP TABLE game.removals;
