-- +goose Up
-- A second copy of a file, kept whole in another of its owner's accounts, so losing one
-- account doesn't lose the file. A file asks for one itself, or a folder above it does.
ALTER TABLE files ADD COLUMN keep_copy boolean NOT NULL DEFAULT false;
ALTER TABLE folders ADD COLUMN keep_copy boolean NOT NULL DEFAULT false;

-- Where the copy is. It's on the file's row, so every listing knows about it for free.
-- Both are set or neither is. Removing an account clears them itself, so the SET NULL is
-- only a backstop.
ALTER TABLE files ADD COLUMN copy_connection_id uuid REFERENCES storage_connections (id) ON DELETE SET NULL;
ALTER TABLE files ADD COLUMN copy_object_id text;
CREATE UNIQUE INDEX files_copy_object_idx ON files (copy_connection_id, copy_object_id);

-- Making a copy is a transfer like a move, so it shares the queue, the space it holds,
-- the progress and the retries. It just doesn't touch the original.
ALTER TABLE file_transfers ADD COLUMN kind text NOT NULL DEFAULT 'move' CHECK (kind IN ('move', 'copy'));

-- +goose Down
ALTER TABLE file_transfers DROP COLUMN kind;
DROP INDEX files_copy_object_idx;
ALTER TABLE files DROP COLUMN copy_object_id;
ALTER TABLE files DROP COLUMN copy_connection_id;
ALTER TABLE folders DROP COLUMN keep_copy;
ALTER TABLE files DROP COLUMN keep_copy;
