-- +goose Up
-- postgres.Migrate creates the schema calculate before goose runs.

-- Events waiting for the relay; a row is deleted once Pub/Sub accepts it.
CREATE TABLE calculate.outbox (
    id          uuid        PRIMARY KEY,
    type        text        NOT NULL,
    payload     jsonb       NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX outbox_created_at_id_idx ON calculate.outbox (created_at, id);

-- +goose Down
DROP TABLE calculate.outbox;
