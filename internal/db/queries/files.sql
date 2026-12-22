-- name: CreateFile :one
INSERT INTO files (id, user_id, connection_id, folder_id, object_id, name, size, content_type, checksum, content_hash, encrypted, key_id, key_ciphertext)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, sqlc.narg('checksum')::text, sqlc.narg('content_hash')::text, $9, sqlc.narg('key_id')::text, $10)
RETURNING *;

-- name: GetFileForOwner :one
SELECT * FROM files WHERE user_id = $1 AND id = $2;

-- name: ListFilesInFolderForOwner :many
SELECT *
FROM files
WHERE user_id = $1
  AND folder_id IS NOT DISTINCT FROM sqlc.narg('folder_id')::uuid
  AND trashed_at IS NULL
ORDER BY lower(name), id;

-- name: RenameFileForOwner :one
UPDATE files
SET name = $3, updated_at = now()
WHERE user_id = $1 AND id = $2
RETURNING *;

-- name: MoveFileForOwner :one
UPDATE files
SET folder_id = sqlc.narg('folder_id')::uuid, updated_at = now()
WHERE user_id = $1 AND id = $2
RETURNING *;

-- name: SetFileTrashedForOwner :execrows
UPDATE files
SET trashed_at = sqlc.narg('trashed_at')::timestamptz, updated_at = now()
WHERE user_id = $1 AND id = $2;

-- name: DeleteFileForOwner :execrows
DELETE FROM files WHERE user_id = $1 AND id = $2;

-- name: ListTrashedFilesForOwner :many
SELECT *
FROM files
WHERE user_id = $1 AND trashed_at IS NOT NULL
ORDER BY trashed_at DESC, id;

-- Every file under a folder at any depth, trashed or not.
-- name: ListFilesUnderFolderForOwner :many
WITH RECURSIVE tree AS (
    SELECT f.id FROM folders f WHERE f.user_id = $1 AND f.id = $2
    -- UNION rather than UNION ALL, so a loop in the tree ends the walk.
    UNION
    SELECT c.id FROM folders c JOIN tree ON c.parent_id = tree.id WHERE c.user_id = $1
)
SELECT files.*
FROM files
JOIN tree ON files.folder_id = tree.id
WHERE files.user_id = $1;

-- name: CreateFolder :one
INSERT INTO folders (user_id, parent_id, name)
VALUES ($1, sqlc.narg('parent_id')::uuid, $2)
RETURNING *;

-- name: GetFolderForOwner :one
SELECT * FROM folders WHERE user_id = $1 AND id = $2;

-- name: ListFoldersInFolderForOwner :many
SELECT *
FROM folders
WHERE user_id = $1
  AND parent_id IS NOT DISTINCT FROM sqlc.narg('parent_id')::uuid
  AND trashed_at IS NULL
ORDER BY lower(name), id;

-- A folder and its ancestors, nearest first.
-- name: ListFolderPathForOwner :many
WITH RECURSIVE path AS (
    SELECT f.*, 0 AS depth FROM folders f WHERE f.user_id = $1 AND f.id = $2
    UNION ALL
    SELECT p.*, path.depth + 1
    FROM folders p
    JOIN path ON p.id = path.parent_id
    WHERE p.user_id = $1
      -- The depth changes every row, so only a limit can end a walk round a loop.
      AND path.depth < 1000
)
SELECT id, user_id, parent_id, name, trashed_at, created_at, updated_at, encrypted, keep_copy
FROM path
ORDER BY depth;

-- name: SetFolderEncryptedForOwner :one
UPDATE folders
SET encrypted = $3, updated_at = now()
WHERE user_id = $1 AND id = $2
RETURNING *;

-- name: RenameFolderForOwner :one
UPDATE folders
SET name = $3, updated_at = now()
WHERE user_id = $1 AND id = $2
RETURNING *;

-- name: MoveFolderForOwner :one
UPDATE folders
SET parent_id = sqlc.narg('parent_id')::uuid, updated_at = now()
WHERE user_id = $1 AND id = $2
RETURNING *;

-- name: SetFolderTrashedForOwner :execrows
UPDATE folders
SET trashed_at = sqlc.narg('trashed_at')::timestamptz, updated_at = now()
WHERE user_id = $1 AND id = $2;

-- name: DeleteFolderForOwner :execrows
DELETE FROM folders WHERE user_id = $1 AND id = $2;

-- name: ListTrashedFoldersForOwner :many
SELECT *
FROM folders
WHERE user_id = $1 AND trashed_at IS NOT NULL
ORDER BY trashed_at DESC, id;

-- Serializes folder moves per user, so two moves can never make a loop.
-- name: LockFolderTreeForOwner :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(user_id)::uuid::text, 1));

-- Live files that match a search. A file inside a trashed folder counts as trashed. Every
-- word has to be in the name, as plain text rather than a pattern. Sorted here, because the
-- limit would otherwise cut off what a sort is looking for.
-- name: SearchFilesForOwner :many
WITH RECURSIVE hidden AS (
    SELECT f.id FROM folders f WHERE f.user_id = $1 AND f.trashed_at IS NOT NULL
    UNION
    SELECT c.id FROM folders c JOIN hidden ON c.parent_id = hidden.id WHERE c.user_id = $1
), inside AS (
    SELECT f.id
    FROM folders f
    WHERE f.user_id = $1 AND strpos(lower(f.name), lower(sqlc.narg('in_folder')::text)) > 0
    UNION
    SELECT c.id FROM folders c JOIN inside ON c.parent_id = inside.id WHERE c.user_id = $1
), within AS (
    -- An API key limited to a folder searches only inside it, before the limit cuts the list.
    SELECT f.id FROM folders f WHERE f.user_id = $1 AND f.id = sqlc.narg('within')::uuid
    UNION
    SELECT c.id FROM folders c JOIN within ON c.parent_id = within.id WHERE c.user_id = $1
)
SELECT files.*
FROM files
WHERE files.user_id = $1
  AND files.trashed_at IS NULL
  AND (files.folder_id IS NULL OR files.folder_id NOT IN (SELECT id FROM hidden))
  AND NOT EXISTS (SELECT 1 FROM unnest(sqlc.arg('words')::text[]) AS word WHERE strpos(lower(files.name), lower(word)) = 0)
  AND NOT EXISTS (SELECT 1 FROM unnest(sqlc.arg('without')::text[]) AS word WHERE strpos(lower(files.name), lower(word)) > 0)
  AND (cardinality(sqlc.arg('types')::text[]) = 0
       OR EXISTS (SELECT 1 FROM unnest(sqlc.arg('types')::text[]) AS kind WHERE files.content_type LIKE kind))
  AND (sqlc.narg('min_size')::bigint IS NULL OR files.size >= sqlc.narg('min_size')::bigint)
  AND (sqlc.narg('max_size')::bigint IS NULL OR files.size <= sqlc.narg('max_size')::bigint)
  AND (sqlc.narg('after')::timestamptz IS NULL OR files.created_at >= sqlc.narg('after')::timestamptz)
  AND (sqlc.narg('before')::timestamptz IS NULL OR files.created_at < sqlc.narg('before')::timestamptz)
  AND (sqlc.narg('account')::text IS NULL OR files.connection_id IN (
      SELECT c.id FROM storage_connections c
      WHERE c.user_id = $1 AND strpos(lower(c.name), lower(sqlc.narg('account')::text)) > 0
  ))
  AND (sqlc.narg('in_folder')::text IS NULL OR files.folder_id IN (SELECT id FROM inside))
  AND (sqlc.narg('within')::uuid IS NULL OR files.folder_id IN (SELECT id FROM within))
  AND (NOT sqlc.arg('starred')::boolean OR files.starred_at IS NOT NULL)
  AND (NOT sqlc.arg('encrypted')::boolean OR files.encrypted)
  AND (NOT sqlc.arg('shared')::boolean OR EXISTS (SELECT 1 FROM file_shares s WHERE s.file_id = files.id))
ORDER BY
  CASE WHEN sqlc.arg('sort')::text = 'name-desc' THEN lower(files.name) END DESC,
  CASE WHEN sqlc.arg('sort')::text = 'date-desc' THEN files.created_at END DESC,
  CASE WHEN sqlc.arg('sort')::text = 'date-asc' THEN files.created_at END ASC,
  CASE WHEN sqlc.arg('sort')::text = 'size-desc' THEN files.size END DESC,
  CASE WHEN sqlc.arg('sort')::text = 'size-asc' THEN files.size END ASC,
  lower(files.name), files.id
LIMIT 500;

-- Live folders whose name matches.
-- name: SearchFoldersForOwner :many
WITH RECURSIVE hidden AS (
    SELECT f.id FROM folders f WHERE f.user_id = $1 AND f.trashed_at IS NOT NULL
    UNION
    SELECT c.id FROM folders c JOIN hidden ON c.parent_id = hidden.id WHERE c.user_id = $1
), within AS (
    -- An API key limited to a folder searches only inside it, before the limit cuts the list.
    SELECT f.id FROM folders f WHERE f.user_id = $1 AND f.id = sqlc.narg('within')::uuid
    UNION
    SELECT c.id FROM folders c JOIN within ON c.parent_id = within.id WHERE c.user_id = $1
)
SELECT folders.*
FROM folders
WHERE folders.user_id = $1
  AND folders.id NOT IN (SELECT id FROM hidden)
  AND (sqlc.narg('within')::uuid IS NULL
       OR (folders.id IN (SELECT id FROM within) AND folders.id <> sqlc.narg('within')::uuid))
  AND NOT EXISTS (SELECT 1 FROM unnest(sqlc.arg('words')::text[]) AS word WHERE strpos(lower(folders.name), lower(word)) = 0)
  AND NOT EXISTS (SELECT 1 FROM unnest(sqlc.arg('without')::text[]) AS word WHERE strpos(lower(folders.name), lower(word)) > 0)
ORDER BY lower(folders.name), folders.id
LIMIT 100;

-- The newest live files, wherever they are.
-- name: ListRecentFilesForOwner :many
WITH RECURSIVE hidden AS (
    SELECT f.id FROM folders f WHERE f.user_id = $1 AND f.trashed_at IS NOT NULL
    UNION
    SELECT c.id FROM folders c JOIN hidden ON c.parent_id = hidden.id WHERE c.user_id = $1
)
SELECT files.*
FROM files
WHERE files.user_id = $1
  AND files.trashed_at IS NULL
  AND (files.folder_id IS NULL OR files.folder_id NOT IN (SELECT id FROM hidden))
ORDER BY files.created_at DESC, files.id
LIMIT 50;

-- Live starred files, the latest star first.
-- name: ListStarredFilesForOwner :many
WITH RECURSIVE hidden AS (
    SELECT f.id FROM folders f WHERE f.user_id = $1 AND f.trashed_at IS NOT NULL
    UNION
    SELECT c.id FROM folders c JOIN hidden ON c.parent_id = hidden.id WHERE c.user_id = $1
)
SELECT files.*
FROM files
WHERE files.user_id = $1
  AND files.starred_at IS NOT NULL
  AND files.trashed_at IS NULL
  AND (files.folder_id IS NULL OR files.folder_id NOT IN (SELECT id FROM hidden))
ORDER BY files.starred_at DESC, files.id
LIMIT 500;

-- Leaves updated_at alone: a star isn't a change to the file.
-- name: SetFileStarredForOwner :execrows
UPDATE files
SET starred_at = CASE WHEN sqlc.arg(starred)::boolean THEN now() END
WHERE user_id = sqlc.arg(user_id) AND id = sqlc.arg(id);

-- name: ListObjectsForConnection :many
SELECT *
FROM files
WHERE user_id = $1 AND connection_id = $2;

-- name: ImportFile :execrows
INSERT INTO files (id, user_id, connection_id, folder_id, object_id, name, size, content_type, external, checksum, content_hash, encrypted, key_id, key_ciphertext)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, sqlc.narg('checksum')::text, sqlc.narg('content_hash')::text, $10, sqlc.narg('key_id')::text, $11)
ON CONFLICT (connection_id, object_id) DO NOTHING;

-- Only if the file is still where the copy was taken from, so a file deleted or moved
-- in the meantime isn't touched.
-- name: SwapFileObjectForOwner :execrows
UPDATE files
SET connection_id = sqlc.arg(target_connection_id), object_id = sqlc.arg(new_object_id)
WHERE user_id = sqlc.arg(user_id)
  AND id = sqlc.arg(id)
  AND connection_id = sqlc.arg(source_connection_id)
  AND object_id = sqlc.arg(old_object_id);

-- For a sync, whose view of an account can be out of date: a file that moved in the
-- meantime is safe in its new account, whatever became of this object.
-- name: DeleteFileForObjectForOwner :execrows
DELETE FROM files
WHERE user_id = $1 AND id = $2 AND connection_id = $3 AND object_id = $4;

-- Trashed files count, because they still take up room in their accounts.
-- name: GetFileUsageForOwner :one
SELECT coalesce(sum(size) FILTER (WHERE content_type LIKE 'image/%'), 0)::bigint AS photo_bytes,
       coalesce(sum(size) FILTER (WHERE content_type LIKE 'video/%'), 0)::bigint AS video_bytes,
       coalesce(sum(size) FILTER (WHERE content_type LIKE 'text/%'
           OR content_type IN ('application/pdf', 'application/rtf', 'application/msword', 'application/epub+zip')
           OR content_type LIKE 'application/vnd.ms-%'
           OR content_type LIKE 'application/vnd.oasis.opendocument.%'
           OR content_type LIKE 'application/vnd.openxmlformats-officedocument.%'), 0)::bigint AS document_bytes
FROM files
WHERE user_id = $1;

-- A folder and everything inside it, at any depth, for what an API key limited to that
-- folder may see in a search or the trash.
-- name: ListFolderTreeForOwner :many
WITH RECURSIVE tree AS (
    SELECT f.id FROM folders f WHERE f.user_id = $1 AND f.id = $2
    -- UNION rather than UNION ALL, so a loop in the tree ends the walk.
    UNION
    SELECT c.id FROM folders c JOIN tree ON c.parent_id = tree.id WHERE c.user_id = $1
)
SELECT id FROM tree;
