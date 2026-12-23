-- name: CreateConnection :one
INSERT INTO storage_connections (id, user_id, provider, name, settings, secret_key_id, secret_ciphertext)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: ListConnectionsForOwner :many
SELECT *
FROM storage_connections
WHERE user_id = $1
ORDER BY created_at, id;

-- name: GetConnectionForOwner :one
SELECT *
FROM storage_connections
WHERE user_id = $1 AND id = $2;

-- name: GetConnectionByNameForOwner :one
SELECT *
FROM storage_connections
WHERE user_id = $1 AND name = $2;

-- name: UpdateConnectionForOwner :one
UPDATE storage_connections
SET settings = $3,
    secret_key_id = $4,
    secret_ciphertext = $5,
    updated_at = now()
WHERE user_id = $1 AND id = $2
RETURNING *;

-- Before an account goes, a file with a copy elsewhere moves over to its copy, so it
-- stays. Its links are in the account that's going, so Tributary lets go of them.
-- name: DeleteSharesOfPromotedFilesForOwner :exec
DELETE FROM file_shares
WHERE file_id IN (
    SELECT f.id FROM files f
    WHERE f.user_id = $1 AND f.connection_id = $2 AND f.copy_connection_id IS NOT NULL AND f.copy_object_id IS NOT NULL
);

-- name: PromoteCopiesFromConnectionForOwner :execrows
UPDATE files
SET connection_id = copy_connection_id,
    object_id = copy_object_id,
    copy_connection_id = NULL,
    copy_object_id = NULL
WHERE user_id = $1 AND connection_id = $2 AND copy_connection_id IS NOT NULL AND copy_object_id IS NOT NULL;

-- The same for the parts of split files.
-- name: PromotePartCopiesFromConnectionForOwner :one
WITH promoted AS (
    UPDATE file_parts p
    SET connection_id = p.copy_connection_id,
        object_id = p.copy_object_id,
        copy_connection_id = NULL,
        copy_object_id = NULL
    WHERE p.user_id = $1 AND p.connection_id = $2
      AND p.copy_connection_id IS NOT NULL AND p.copy_object_id IS NOT NULL
      AND p.copy_connection_id <> $2
    RETURNING p.file_id, p.part_index, p.connection_id, p.object_id
),
whole AS (
    UPDATE files f
    SET connection_id = promoted.connection_id, object_id = promoted.object_id
    FROM promoted
    WHERE f.id = promoted.file_id AND promoted.part_index = 0
)
SELECT count(DISTINCT file_id) FROM promoted;

-- name: ClearPartCopiesOnConnectionForOwner :exec
UPDATE file_parts
SET copy_connection_id = NULL, copy_object_id = NULL
WHERE user_id = $1 AND copy_connection_id = $2;

-- The copies in an account that's going are forgotten. They stay in it, like its files.
-- name: ClearCopiesOnConnectionForOwner :exec
UPDATE files
SET copy_connection_id = NULL, copy_object_id = NULL
WHERE user_id = $1 AND copy_connection_id = $2;

-- A split file can't be read with a part gone, so removing an account that holds one of
-- its parts, with no copy elsewhere, removes it. Its other parts and their copies stay in
-- their accounts, as a removed account's files stay in it, so linking the account again
-- brings the file back with them.
-- name: DeleteSplitFilesOnConnectionForOwner :execrows
DELETE FROM files f
WHERE f.user_id = $1 AND f.parts > 0
  AND EXISTS (SELECT 1 FROM file_parts p WHERE p.file_id = f.id AND p.connection_id = $2);

-- name: DeleteConnectionForOwner :execrows
DELETE FROM storage_connections
WHERE user_id = $1 AND id = $2;

-- Instance-wide on purpose: only the background jobs call this.
-- name: ListAllConnectionsForJobs :many
SELECT *
FROM storage_connections
ORDER BY created_at, id;

-- A failed check keeps the last known usage, which is better than nothing. One that
-- works clears the outage's alert mark, so another outage is announced even if the
-- alerts job never saw this recovery.
-- name: RecordConnectionCheck :exec
UPDATE storage_connections
SET checked_at = now(),
    check_ok = sqlc.arg(check_ok)::boolean,
    alerted_unreachable_at = CASE WHEN sqlc.arg(check_ok)::boolean THEN NULL ELSE alerted_unreachable_at END,
    used_bytes = CASE WHEN sqlc.arg(check_ok)::boolean THEN sqlc.arg(used_bytes)::bigint ELSE used_bytes END,
    limit_bytes = CASE WHEN sqlc.arg(check_ok)::boolean THEN sqlc.arg(limit_bytes)::bigint ELSE limit_bytes END
WHERE id = sqlc.arg(id);

-- Instance-wide on purpose: only the admin's status page calls this.
-- name: GetConnectionTotals :one
SELECT count(*) AS accounts,
       coalesce(sum(used_bytes), 0)::bigint AS used_bytes
FROM storage_connections;

-- Instance-wide on purpose: only the admin's status page calls this.
-- name: ListUnreachableConnections :many
SELECT c.settings, c.checked_at::timestamptz AS checked_at, u.email AS owner_email
FROM storage_connections c
JOIN users u ON u.id = c.user_id
WHERE c.check_ok = false
ORDER BY c.checked_at, c.id;

-- name: SetConnectionDrainingForOwner :execrows
UPDATE storage_connections
SET draining = $3
WHERE user_id = $1 AND id = $2;

-- name: GetUploadRoutingForOwner :one
SELECT *
FROM upload_routing
WHERE user_id = $1;

-- name: SetUploadRoutingForOwner :exec
INSERT INTO upload_routing (user_id, mode, account_order)
VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE
SET mode = EXCLUDED.mode, account_order = EXCLUDED.account_order;

-- A user with no row yet gets the default mode, which is what no row meant.
-- name: SetUploadRebalanceForOwner :exec
INSERT INTO upload_routing (user_id, mode, rebalance)
VALUES ($1, 'most_space', $2)
ON CONFLICT (user_id) DO UPDATE
SET rebalance = EXCLUDED.rebalance;

-- name: ListRebalancingUsers :many
SELECT user_id FROM upload_routing WHERE rebalance;

-- name: SetLastUploadConnectionForOwner :exec
UPDATE upload_routing
SET last_connection_id = $2
WHERE user_id = $1;
