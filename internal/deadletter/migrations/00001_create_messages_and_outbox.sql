-- +goose Up
-- postgres.Migrate creates the schema deadletter before goose runs.

-- One row per message Pub/Sub forwarded to a dead-letter topic (ADR 0011).
-- A message id is unique within its topic, and each source subscription has
-- its own topic, so a redelivery stores once. source_topic is the topic that
-- subscription reads, which a replay publishes to, also after the source
-- leaves DEAD_LETTER_SOURCES. event_id and type are the
-- message's attributes, as sent, and NULL when it had none.
-- delivery_attempts is Pub/Sub's count, NULL when it did not forward the
-- message. payload holds the expression and the user id: it is never logged
-- or listed, and leaves the schema only through a replay.
CREATE TABLE deadletter.messages (
    id                   uuid        PRIMARY KEY,
    message_id           text        NOT NULL,
    source_subscription  text        NOT NULL,
    source_topic         text        NOT NULL,
    event_id             text,
    type                 text,
    delivery_attempts    integer,
    published_at         timestamptz NOT NULL,
    received_at          timestamptz NOT NULL DEFAULT now(),
    payload              bytea       NOT NULL,
    status               text        NOT NULL DEFAULT 'dead' CHECK (status IN ('dead', 'replayed')),
    replayed_at          timestamptz,
    replayed_by          text,
    UNIQUE (source_subscription, message_id),
    CHECK ((status = 'replayed') = (replayed_at IS NOT NULL AND replayed_by IS NOT NULL))
);

-- Keyset pagination reads newest first by (received_at, id).
CREATE INDEX messages_received_at_id_idx ON deadletter.messages (received_at DESC, id DESC);

-- Replays waiting for the relay; a row is deleted once Pub/Sub accepts it.
-- topic is the dead letter's source topic; event_id, type and payload are the
-- dead letter's, as it arrived; the id is the row's own.
CREATE TABLE deadletter.outbox (
    id          uuid        PRIMARY KEY,
    topic       text        NOT NULL,
    event_id    text,
    type        text,
    payload     bytea       NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX outbox_created_at_id_idx ON deadletter.outbox (created_at, id);

-- +goose Down
DROP TABLE deadletter.outbox;
DROP TABLE deadletter.messages;
