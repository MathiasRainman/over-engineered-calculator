-- +goose Up
-- Ids of consumed events. A clear leaves them, so a redelivery cannot bring an entry back.
CREATE TABLE history.processed_events (
    event_id      uuid        PRIMARY KEY,
    processed_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE history.processed_events;
