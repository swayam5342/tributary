-- name: DeleteStrayCopiesNotListed :exec
DELETE FROM stray_copies
WHERE user_id = $1 AND connection_id = $2 AND NOT (object_id = ANY(sqlc.arg(listed)::text[]));

-- name: AddStrayCopy :exec
INSERT INTO stray_copies (user_id, connection_id, object_id, original_object_id)
VALUES ($1, $2, $3, $4)
ON CONFLICT (connection_id, object_id) DO UPDATE SET original_object_id = EXCLUDED.original_object_id;

-- A copy goes back with its file, in whichever account the file was found. Its tag says
-- someone asked for it, so the file asks again. A file that already has a copy keeps it,
-- and a copy that has since become a file or part itself is left alone.
-- name: AttachStrayCopiesForOwner :many
WITH strays AS (
    SELECT s.connection_id, s.object_id, s.original_object_id
    FROM stray_copies s
    WHERE s.user_id = sqlc.arg(user_id)
      AND NOT EXISTS (SELECT 1 FROM files x WHERE x.connection_id = s.connection_id AND x.object_id = s.object_id)
      AND NOT EXISTS (SELECT 1 FROM file_parts x WHERE x.connection_id = s.connection_id AND x.object_id = s.object_id)
),
whole AS (
    UPDATE files f
    SET copy_connection_id = s.connection_id, copy_object_id = s.object_id, keep_copy = true
    FROM strays s
    WHERE f.user_id = sqlc.arg(user_id)
      AND f.object_id = s.original_object_id AND f.connection_id <> s.connection_id
      AND f.copy_object_id IS NULL AND f.parts = 0
    RETURNING s.connection_id, s.object_id
),
parted AS (
    UPDATE file_parts p
    SET copy_connection_id = s.connection_id, copy_object_id = s.object_id
    FROM strays s
    WHERE p.user_id = sqlc.arg(user_id)
      AND p.object_id = s.original_object_id AND p.connection_id <> s.connection_id
      AND p.copy_object_id IS NULL
    RETURNING p.file_id, s.connection_id, s.object_id
),
asked AS (
    UPDATE files f SET keep_copy = true
    WHERE f.id IN (SELECT file_id FROM parted)
)
DELETE FROM stray_copies s
USING (SELECT connection_id, object_id FROM whole UNION ALL SELECT connection_id, object_id FROM parted) a
WHERE s.connection_id = a.connection_id AND s.object_id = a.object_id
RETURNING s.object_id;

-- name: ListWaitedStrayCopiesForConnection :many
SELECT object_id, original_object_id
FROM stray_copies
WHERE user_id = $1 AND connection_id = $2 AND found_at < sqlc.arg(before);

-- name: DeleteStrayCopyForOwner :exec
DELETE FROM stray_copies WHERE user_id = $1 AND connection_id = $2 AND object_id = $3;
