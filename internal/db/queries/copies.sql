-- name: SetFileKeepCopyForOwner :one
UPDATE files SET keep_copy = $3 WHERE user_id = $1 AND id = $2
RETURNING *;

-- name: SetFolderKeepCopyForOwner :one
UPDATE folders SET keep_copy = $3 WHERE user_id = $1 AND id = $2
RETURNING *;

-- Files that want a copy and have no good one: none yet, one in the file's own account,
-- or one in an account being emptied. One already queued, or failed, waits for that.
-- Instance-wide on purpose: only the background job calls this.
-- name: ListFilesWantingCopies :many
WITH RECURSIVE kept AS (
    SELECT id FROM folders WHERE keep_copy
    UNION
    SELECT c.id FROM folders c JOIN kept ON c.parent_id = kept.id
)
SELECT f.id, f.user_id, f.connection_id, f.size
FROM files f
LEFT JOIN storage_connections cc ON cc.id = f.copy_connection_id
WHERE NOT f.external
  AND f.parts = 0
  AND (f.keep_copy OR EXISTS (SELECT 1 FROM kept WHERE kept.id = f.folder_id))
  AND (f.copy_connection_id IS NULL OR f.copy_connection_id = f.connection_id OR cc.draining)
  AND NOT EXISTS (SELECT 1 FROM file_transfers t WHERE t.file_id = f.id)
ORDER BY f.user_id, f.created_at, f.id
LIMIT 2000;

-- name: CountFilesWantingCopiesForOwner :one
WITH RECURSIVE kept AS (
    SELECT id FROM folders WHERE user_id = $1 AND keep_copy
    UNION
    SELECT c.id FROM folders c JOIN kept ON c.parent_id = kept.id
)
SELECT count(*)
FROM files f
WHERE f.user_id = $1
  AND NOT f.external
  AND f.parts = 0
  AND (f.keep_copy OR EXISTS (SELECT 1 FROM kept WHERE kept.id = f.folder_id))
  AND f.copy_connection_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM file_transfers t WHERE t.file_id = f.id);

-- Copies nothing asks for any more are noted for deletion, in one step with forgetting
-- them, so none is ever lost track of. Instance-wide on purpose: background job only.
-- name: ReleaseUnwantedCopies :execrows
WITH RECURSIVE kept AS (
    SELECT id FROM folders WHERE keep_copy
    UNION
    SELECT c.id FROM folders c JOIN kept ON c.parent_id = kept.id
),
unwanted AS (
    SELECT f.id, f.user_id, f.copy_connection_id, f.copy_object_id
    FROM files f
    WHERE f.copy_connection_id IS NOT NULL
      AND f.copy_object_id IS NOT NULL
      AND (f.external OR NOT (f.keep_copy OR EXISTS (SELECT 1 FROM kept WHERE kept.id = f.folder_id)))
),
noted AS (
    INSERT INTO pending_removals (user_id, connection_id, object_id)
    SELECT user_id, copy_connection_id, copy_object_id FROM unwanted
    ON CONFLICT (connection_id, object_id) DO NOTHING
)
UPDATE files
SET copy_connection_id = NULL, copy_object_id = NULL
FROM unwanted
WHERE files.id = unwanted.id;

-- Lets a file's copy go, noting it for deletion in the same step. With connection_id set,
-- only a copy in that account goes.
-- name: ReleaseFileCopyForOwner :exec
WITH released AS (
    SELECT f.id, f.user_id, f.copy_connection_id, f.copy_object_id
    FROM files f
    WHERE f.user_id = $1 AND f.id = $2
      AND f.copy_connection_id IS NOT NULL
      AND f.copy_object_id IS NOT NULL
      AND (sqlc.narg('connection_id')::uuid IS NULL OR f.copy_connection_id = sqlc.narg('connection_id')::uuid)
),
noted AS (
    INSERT INTO pending_removals (user_id, connection_id, object_id)
    SELECT user_id, copy_connection_id, copy_object_id FROM released
    ON CONFLICT (connection_id, object_id) DO NOTHING
)
UPDATE files
SET copy_connection_id = NULL, copy_object_id = NULL
FROM released
WHERE files.id = released.id;

-- Points a file at its new copy, if the file is still where the copy was made from, and
-- says where the copy it replaces was.
-- name: SetFileCopyForOwner :one
WITH old AS (
    SELECT o.id, o.copy_connection_id, o.copy_object_id
    FROM files o
    WHERE o.user_id = $1 AND o.id = $2 AND o.connection_id = $3 AND o.object_id = $4
    FOR UPDATE
)
UPDATE files f
SET copy_connection_id = sqlc.arg('copy_connection_id')::uuid,
    copy_object_id = sqlc.arg('copy_object_id')::text
FROM old
WHERE f.id = old.id
RETURNING old.copy_connection_id AS old_connection_id, old.copy_object_id AS old_object_id;

-- name: ListCopiesForConnection :many
SELECT id, object_id, copy_object_id::text AS copy_object_id
FROM files
WHERE user_id = $1 AND copy_connection_id = $2 AND copy_object_id IS NOT NULL;

-- By its object, as with files, because the copy may have been replaced meanwhile.
-- name: ForgetFileCopyForOwner :execrows
UPDATE files
SET copy_connection_id = NULL, copy_object_id = NULL
WHERE user_id = $1 AND id = $2 AND copy_connection_id = $3 AND copy_object_id = $4;

-- A file whose object is gone carries on from its copy. A link to the gone object can't
-- work any more, so its record goes with it.
-- name: PromoteFileCopyForObjectForOwner :one
WITH promoted AS (
    UPDATE files f
    SET connection_id = f.copy_connection_id,
        object_id = f.copy_object_id,
        copy_connection_id = NULL,
        copy_object_id = NULL
    WHERE f.user_id = $1 AND f.id = $2 AND f.connection_id = $3 AND f.object_id = $4
      AND f.copy_connection_id IS NOT NULL AND f.copy_object_id IS NOT NULL
    RETURNING f.id
),
dropped AS (
    DELETE FROM file_shares s WHERE s.file_id IN (SELECT id FROM promoted)
)
SELECT count(*) FROM promoted;
