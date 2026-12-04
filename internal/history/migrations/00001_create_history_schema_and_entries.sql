-- +goose Up
-- postgres.Migrate creates the schema: CREATE SCHEMA needs a right the service role lacks.
-- result is text, so nothing reformats the decimal string.
CREATE TABLE history.entries (
    id          uuid        PRIMARY KEY,
    expression  text        NOT NULL,
    canonical   text        NOT NULL,
    result      text        NOT NULL,
    exact       boolean     NOT NULL,
    angle_unit  text        NOT NULL CHECK (angle_unit IN ('radians', 'degrees')),
    precision   integer     NOT NULL CHECK (precision BETWEEN 1 AND 100),
    created_at  timestamptz NOT NULL
);

-- Keyset pagination reads newest first by (created_at, id).
CREATE INDEX entries_created_at_id_idx ON history.entries (created_at DESC, id DESC);

-- +goose Down
DROP TABLE history.entries;
