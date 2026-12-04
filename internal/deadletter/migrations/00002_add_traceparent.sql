-- +goose Up
-- The dead letter's traceparent attribute, NULL when it had none; a replay
-- sends it again (ADR 0012).
ALTER TABLE deadletter.messages ADD COLUMN traceparent text;
ALTER TABLE deadletter.outbox ADD COLUMN traceparent text;

-- +goose Down
ALTER TABLE deadletter.outbox DROP COLUMN traceparent;
ALTER TABLE deadletter.messages DROP COLUMN traceparent;
