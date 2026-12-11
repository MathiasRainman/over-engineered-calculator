-- +goose Up
-- A row whose publish failed waits until retry_at while later rows go
-- (ADR 0003); attempts counts its failed publishes.
ALTER TABLE deadletter.outbox
    ADD COLUMN attempts integer     NOT NULL DEFAULT 0,
    ADD COLUMN retry_at timestamptz NOT NULL DEFAULT '-infinity';

-- +goose Down
ALTER TABLE deadletter.outbox DROP COLUMN retry_at, DROP COLUMN attempts;
