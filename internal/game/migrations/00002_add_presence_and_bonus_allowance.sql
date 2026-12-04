-- +goose Up
-- The last press, purchase or refactor (ADR 0008): the full-rate window and
-- the 8-hour cap on production run from it. Reads and calculation events
-- settle but do not move it. A player from before takes their last settle.
ALTER TABLE game.players ADD COLUMN active_at timestamptz;
UPDATE game.players SET active_at = settled_at;
ALTER TABLE game.players ALTER COLUMN active_at SET NOT NULL;

-- The calculation bonus allowance runs from here, like press_at for presses.
-- The epoch is a full allowance, for new and existing players alike.
ALTER TABLE game.players ADD COLUMN bonus_at timestamptz NOT NULL DEFAULT 'epoch';

-- +goose Down
ALTER TABLE game.players DROP COLUMN bonus_at;
ALTER TABLE game.players DROP COLUMN active_at;
