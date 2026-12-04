-- +goose Up
-- The steps of a calculation as the event carries them, a JSON array of
-- {text, value, exact}. NULL for entries from before steps were recorded and
-- for calculations without steps.
ALTER TABLE history.entries ADD COLUMN steps jsonb;

-- +goose Down
ALTER TABLE history.entries DROP COLUMN steps;
