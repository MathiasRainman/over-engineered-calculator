-- +goose Up
-- postgres.Migrate creates the schema config before goose runs.

-- The change log: one row per version, the keys it changed and who changed
-- them. Versions rise by one for the whole set; 0 is "nothing changed yet".
CREATE TABLE config.changes (
    version     bigint      PRIMARY KEY CHECK (version > 0),
    changed_by  text        NOT NULL,
    changed_at  timestamptz NOT NULL DEFAULT now(),
    settings    jsonb       NOT NULL
);

-- The current values: a key that was never set takes the catalogue's default
-- and has no row. version is the change that last set it.
CREATE TABLE config.settings (
    key      text   PRIMARY KEY,
    value    text   NOT NULL,
    version  bigint NOT NULL REFERENCES config.changes (version)
);

-- Events waiting for the relay; a row is deleted once Pub/Sub accepts it.
CREATE TABLE config.outbox (
    id          uuid        PRIMARY KEY,
    type        text        NOT NULL,
    payload     jsonb       NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX outbox_created_at_id_idx ON config.outbox (created_at, id);

-- +goose Down
DROP TABLE config.outbox;
DROP TABLE config.settings;
DROP TABLE config.changes;
