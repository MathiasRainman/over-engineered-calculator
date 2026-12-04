-- +goose Up
-- Entries from before login have no owner, so they go (ADR 0007).
DELETE FROM history.entries;
ALTER TABLE history.entries ADD COLUMN user_id text NOT NULL;
-- Each user pages through their own entries, newest first.
DROP INDEX history.entries_created_at_id_idx;
CREATE INDEX entries_user_id_created_at_id_idx ON history.entries (user_id, created_at DESC, id DESC);

-- +goose Down
DROP INDEX history.entries_user_id_created_at_id_idx;
ALTER TABLE history.entries DROP COLUMN user_id;
CREATE INDEX entries_created_at_id_idx ON history.entries (created_at DESC, id DESC);
