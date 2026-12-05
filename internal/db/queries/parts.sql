-- name: SetFileSplitForOwner :exec
UPDATE files SET parts = $3, split_id = $4 WHERE user_id = $1 AND id = $2;

-- name: CreateFilePart :exec
INSERT INTO file_parts (file_id, part_index, user_id, connection_id, object_id, start_offset, size, checksum)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: ListFilePartsForOwner :many
SELECT * FROM file_parts WHERE user_id = $1 AND file_id = $2 ORDER BY part_index;

-- name: ListPartsOnConnectionForOwner :many
SELECT p.file_id, p.part_index, p.object_id, p.size, f.name, f.trashed_at, f.size AS file_size
FROM file_parts p
JOIN files f ON f.id = p.file_id
WHERE p.user_id = $1 AND p.connection_id = $2
ORDER BY p.file_id, p.part_index;

-- Only if the part is still where it was copied from.
-- name: SwapFilePartObjectForOwner :execrows
UPDATE file_parts
SET connection_id = sqlc.arg(target_connection_id), object_id = sqlc.arg(new_object_id)
WHERE user_id = sqlc.arg(user_id)
  AND file_id = sqlc.arg(file_id)
  AND part_index = sqlc.arg(part_index)
  AND connection_id = sqlc.arg(source_connection_id)
  AND object_id = sqlc.arg(old_object_id);

-- A split file is no use with a part gone, so a sync that finds one gone removes the file.
-- name: DeleteFileForPartObjectForOwner :execrows
DELETE FROM files f
USING file_parts p
WHERE f.user_id = $1 AND f.id = $2
  AND p.file_id = f.id AND p.connection_id = $3 AND p.object_id = $4;

-- name: CreateUploadPart :exec
INSERT INTO upload_parts (id, upload_id, part_index, user_id, connection_id, start_offset, size)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: SetUploadSessionPartsForOwner :exec
UPDATE upload_sessions SET parts = $3 WHERE user_id = $1 AND id = $2;

-- name: SetUploadPartSecretForOwner :execrows
UPDATE upload_parts
SET secret_key_id = $3, secret_ciphertext = $4
WHERE user_id = $1 AND id = $2;

-- name: ListUploadPartsForOwner :many
SELECT * FROM upload_parts WHERE user_id = $1 AND upload_id = $2 ORDER BY part_index;

-- A finished part's address is no use any more, and it's a secret, so it goes.
-- name: FinishUploadPartForOwner :exec
UPDATE upload_parts
SET object_id = $3, checksum = $4, secret_key_id = NULL, secret_ciphertext = NULL
WHERE user_id = $1 AND id = $2;

-- name: DeleteStrayPartsForConnection :exec
DELETE FROM stray_parts WHERE user_id = $1 AND connection_id = $2;

-- name: AddStrayPart :exec
INSERT INTO stray_parts (user_id, connection_id, object_id, split_id, part_index, part_count, start_offset, size, total_size, name, content_type, checksum, folder_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (connection_id, object_id) DO NOTHING;

-- A file can come back once every one of its parts has been found.
-- name: ListCompleteStrayGroupsForOwner :many
SELECT split_id
FROM stray_parts
WHERE user_id = $1
GROUP BY split_id
HAVING min(part_count) = max(part_count)
   AND count(DISTINCT part_index) = max(part_count)
   AND min(part_index) = 0
   AND max(part_index) = max(part_count) - 1;

-- name: ListStrayPartsForOwner :many
SELECT DISTINCT ON (part_index) *
FROM stray_parts
WHERE user_id = $1 AND split_id = $2
ORDER BY part_index, connection_id, object_id;

-- name: DeleteStrayGroupForOwner :exec
DELETE FROM stray_parts WHERE user_id = $1 AND split_id = $2;
