-- +goose Up
-- The W3C traceparent of the span that wrote the row, empty when there was
-- none; the relay sends it as the message attribute traceparent (ADR 0012).
ALTER TABLE calculate.outbox ADD COLUMN traceparent text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE calculate.outbox DROP COLUMN traceparent;
