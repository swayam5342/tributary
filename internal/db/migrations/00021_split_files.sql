-- +goose Up
-- A file too big for any one account can be stored in parts, each whole in one account,
-- when the admin allows it. A file stored whole has no parts, and is as it always was.
-- For a split file, connection_id and object_id on its row are part 0, so everything that
-- asks which account a file is in still gets an answer. split_id is what its parts are
-- tagged with in Drive, which is how a sync puts them back together.
ALTER TABLE files ADD COLUMN parts integer NOT NULL DEFAULT 0;
ALTER TABLE files ADD COLUMN split_id uuid;

-- Offsets and sizes are of the stored bytes, which for an encrypted file are its frames.
CREATE TABLE file_parts (
    file_id       uuid    NOT NULL REFERENCES files (id) ON DELETE CASCADE,
    part_index    integer NOT NULL CHECK (part_index >= 0),
    user_id       uuid    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    connection_id uuid    NOT NULL REFERENCES storage_connections (id) ON DELETE CASCADE,
    object_id     text    NOT NULL,
    start_offset  bigint  NOT NULL CHECK (start_offset >= 0),
    size          bigint  NOT NULL CHECK (size > 0),
    checksum      text    NOT NULL DEFAULT '',
    PRIMARY KEY (file_id, part_index),
    UNIQUE (connection_id, object_id)
);
CREATE INDEX file_parts_user_id_idx ON file_parts (user_id);

-- The parts of an upload. Each has its own Drive session, sealed like the session's own,
-- and gets its object once that part has finished.
ALTER TABLE upload_sessions ADD COLUMN parts integer NOT NULL DEFAULT 0;
CREATE TABLE upload_parts (
    id                uuid    PRIMARY KEY,
    upload_id         uuid    NOT NULL REFERENCES upload_sessions (id) ON DELETE CASCADE,
    part_index        integer NOT NULL CHECK (part_index >= 0),
    user_id           uuid    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    connection_id     uuid    NOT NULL REFERENCES storage_connections (id) ON DELETE CASCADE,
    start_offset      bigint  NOT NULL CHECK (start_offset >= 0),
    size              bigint  NOT NULL CHECK (size > 0),
    secret_key_id     text,
    secret_ciphertext bytea,
    object_id         text,
    checksum          text    NOT NULL DEFAULT '',
    UNIQUE (upload_id, part_index)
);

-- Parts a sync found with no record, waiting for the rest of their file. A file comes
-- back once every part has been found, whichever accounts they're in.
CREATE TABLE stray_parts (
    user_id       uuid    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    connection_id uuid    NOT NULL REFERENCES storage_connections (id) ON DELETE CASCADE,
    object_id     text    NOT NULL,
    split_id      uuid    NOT NULL,
    part_index    integer NOT NULL,
    part_count    integer NOT NULL,
    start_offset  bigint  NOT NULL,
    size          bigint  NOT NULL,
    total_size    bigint  NOT NULL,
    name          text    NOT NULL,
    content_type  text    NOT NULL,
    checksum      text    NOT NULL DEFAULT '',
    folder_id     uuid    REFERENCES folders (id) ON DELETE SET NULL,
    PRIMARY KEY (connection_id, object_id)
);
CREATE INDEX stray_parts_split_idx ON stray_parts (user_id, split_id);

-- A part moves on its own, so a file can have one move per part. -1 is the whole file.
ALTER TABLE file_transfers ADD COLUMN part_index integer NOT NULL DEFAULT -1;
ALTER TABLE file_transfers DROP CONSTRAINT file_transfers_file_id_key;
ALTER TABLE file_transfers ADD CONSTRAINT file_transfers_file_part_key UNIQUE (file_id, part_index);

-- +goose Down
ALTER TABLE file_transfers DROP CONSTRAINT file_transfers_file_part_key;
DELETE FROM file_transfers WHERE part_index >= 0;
ALTER TABLE file_transfers ADD CONSTRAINT file_transfers_file_id_key UNIQUE (file_id);
ALTER TABLE file_transfers DROP COLUMN part_index;
DROP TABLE stray_parts;
DROP TABLE upload_parts;
ALTER TABLE upload_sessions DROP COLUMN parts;
DROP TABLE file_parts;
ALTER TABLE files DROP COLUMN split_id;
ALTER TABLE files DROP COLUMN parts;
