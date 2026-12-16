-- +goose Up
-- The string user_id of a payload that is a JSON object in UTF-8, otherwise
-- NULL: a payload that does not parse matches no user and is left alone.
-- +goose StatementBegin
CREATE FUNCTION deadletter.payload_user_id(payload bytea) RETURNS text
LANGUAGE plpgsql IMMUTABLE STRICT AS $$
DECLARE
    doc jsonb;
BEGIN
    doc := convert_from(payload, 'UTF8')::jsonb;
    IF jsonb_typeof(doc) = 'object' AND jsonb_typeof(doc -> 'user_id') = 'string' THEN
        RETURN doc ->> 'user_id';
    END IF;
    RETURN NULL;
EXCEPTION WHEN data_exception THEN -- bad UTF-8, bad JSON, \u0000
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION deadletter.payload_user_id(bytea);
