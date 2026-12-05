-- +goose Up
-- Second copies a sync found with no record, after a lost database. Each copy is tagged
-- in Drive with the object it's a copy of, so once that file is found again the copy
-- goes back with it rather than showing as a duplicate. found_at survives later syncs,
-- because a copy whose file is in none of the linked accounts only becomes a file of
-- its own after a day, which leaves time to link the rest of the accounts.
CREATE TABLE stray_copies (
    user_id            uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    connection_id      uuid        NOT NULL REFERENCES storage_connections (id) ON DELETE CASCADE,
    object_id          text        NOT NULL,
    original_object_id text        NOT NULL,
    found_at           timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (connection_id, object_id)
);
CREATE INDEX stray_copies_user_id_idx ON stray_copies (user_id);

-- +goose Down
DROP TABLE stray_copies;
