-- A file inside a trashed folder counts as trash, though only the folder is marked.
-- name: GetFileStatsForOwner :one
WITH RECURSIVE hidden AS (
    SELECT f.id FROM folders f WHERE f.user_id = $1 AND f.trashed_at IS NOT NULL
    UNION
    SELECT c.id FROM folders c JOIN hidden ON c.parent_id = hidden.id WHERE c.user_id = $1
), counted AS (
    SELECT files.id, files.size, files.created_at, files.content_hash,
           CASE WHEN files.parts = 0 THEN files.copy_connection_id IS NOT NULL ELSE files.copied_parts = files.parts END AS copied,
           files.trashed_at IS NULL AND (files.folder_id IS NULL OR files.folder_id NOT IN (SELECT id FROM hidden)) AS live,
           files.content_type LIKE 'image/%' AS photo,
           files.content_type LIKE 'video/%' AS video,
           (files.content_type LIKE 'text/%'
               OR files.content_type IN ('application/pdf', 'application/rtf', 'application/msword', 'application/epub+zip')
               OR files.content_type LIKE 'application/vnd.ms-%'
               OR files.content_type LIKE 'application/vnd.oasis.opendocument.%'
               OR files.content_type LIKE 'application/vnd.openxmlformats-officedocument.%') AS document
    FROM files
    WHERE files.user_id = $1
), numbered AS (
    -- The oldest of each set of identical files is the one to keep; the rest are extra.
    SELECT counted.*,
           live AND size > 0 AND content_hash IS NOT NULL
               AND row_number() OVER (PARTITION BY live, content_hash, size ORDER BY created_at, id) > 1 AS extra
    FROM counted
)
SELECT count(*) FILTER (WHERE live) AS live_count,
       coalesce(sum(size) FILTER (WHERE live), 0)::bigint AS live_bytes,
       count(*) FILTER (WHERE live AND photo) AS photo_count,
       coalesce(sum(size) FILTER (WHERE live AND photo), 0)::bigint AS photo_bytes,
       count(*) FILTER (WHERE live AND video) AS video_count,
       coalesce(sum(size) FILTER (WHERE live AND video), 0)::bigint AS video_bytes,
       count(*) FILTER (WHERE live AND document) AS document_count,
       coalesce(sum(size) FILTER (WHERE live AND document), 0)::bigint AS document_bytes,
       count(*) FILTER (WHERE NOT live) AS trash_count,
       coalesce(sum(size) FILTER (WHERE NOT live), 0)::bigint AS trash_bytes,
       count(*) FILTER (WHERE live AND created_at > now() - interval '1 day') AS day_count,
       coalesce(sum(size) FILTER (WHERE live AND created_at > now() - interval '1 day'), 0)::bigint AS day_bytes,
       count(*) FILTER (WHERE live AND created_at > now() - interval '7 days') AS week_count,
       coalesce(sum(size) FILTER (WHERE live AND created_at > now() - interval '7 days'), 0)::bigint AS week_bytes,
       count(*) FILTER (WHERE extra) AS duplicate_count,
       coalesce(sum(size) FILTER (WHERE extra), 0)::bigint AS duplicate_bytes,
       count(*) FILTER (WHERE live AND copied) AS copied_count,
       coalesce(sum(size) FILTER (WHERE live AND copied), 0)::bigint AS copied_bytes
FROM numbered;

-- name: GetActivityStatsForOwner :one
SELECT (SELECT count(*) FROM upload_sessions u WHERE u.user_id = $1 AND u.file_id IS NULL) AS unfinished_uploads,
       (SELECT count(*) FROM file_transfers t WHERE t.user_id = $1 AND t.status = 'waiting') AS waiting_transfers,
       (SELECT count(*) FROM file_transfers t WHERE t.user_id = $1 AND t.status = 'failed') AS failed_transfers,
       (SELECT count(*) FROM file_shares s WHERE s.user_id = $1) AS links,
       (SELECT count(*) FROM file_problems p WHERE p.user_id = $1) AS problems;

-- What the last quota check saved, so this asks Google nothing.
-- name: ListAccountStatsForOwner :many
SELECT id, name, used_bytes, limit_bytes, check_ok, checked_at, draining
FROM storage_connections
WHERE user_id = $1
ORDER BY created_at, id;
