-- +goose Up
-- Second copies of split files are made part by part, each in an account other than its
-- part's own, so losing any one account still leaves every part readable.
ALTER TABLE file_parts ADD COLUMN copy_connection_id uuid REFERENCES storage_connections (id) ON DELETE SET NULL;
ALTER TABLE file_parts ADD COLUMN copy_object_id text;
CREATE UNIQUE INDEX file_parts_copy_object_idx ON file_parts (copy_connection_id, copy_object_id);

-- How many of a split file's parts have a copy, for listings to show. A trigger keeps it,
-- so nothing that changes a part's copy can forget to.
ALTER TABLE files ADD COLUMN copied_parts integer NOT NULL DEFAULT 0;

-- +goose StatementBegin
CREATE FUNCTION count_part_copies() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    changed uuid;
BEGIN
    IF TG_OP = 'DELETE' THEN
        changed := OLD.file_id;
    ELSE
        changed := NEW.file_id;
    END IF;
    UPDATE files
    SET copied_parts = (
        SELECT count(*) FROM file_parts p
        WHERE p.file_id = changed AND p.copy_connection_id IS NOT NULL AND p.copy_object_id IS NOT NULL
    )
    WHERE id = changed;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER file_parts_count_copies
AFTER INSERT OR UPDATE OR DELETE ON file_parts
FOR EACH ROW EXECUTE FUNCTION count_part_copies();

-- +goose Down
DROP TRIGGER file_parts_count_copies ON file_parts;
DROP FUNCTION count_part_copies();
ALTER TABLE files DROP COLUMN copied_parts;
DROP INDEX file_parts_copy_object_idx;
ALTER TABLE file_parts DROP COLUMN copy_object_id;
ALTER TABLE file_parts DROP COLUMN copy_connection_id;
