-- name: CreateAPIKey :one
INSERT INTO api_keys (user_id, name, token_hash, prefix, scopes, folder_id, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: ListAPIKeysForUser :many
SELECT k.id, k.name, k.prefix, k.scopes, k.folder_id, f.name AS folder_name, k.expires_at, k.created_at, k.last_used_at
FROM api_keys k
LEFT JOIN folders f ON f.id = k.folder_id
WHERE k.user_id = $1
ORDER BY k.created_at DESC, k.id;

-- A key can only be limited to a folder its owner has, and not one in the trash.
-- name: GetLiveFolderNameForOwner :one
WITH RECURSIVE path AS (
    SELECT f.id, f.parent_id, f.trashed_at FROM folders f WHERE f.user_id = $1 AND f.id = $2
    -- UNION with no depth, so the whole chain is walked and a loop still ends it.
    UNION
    SELECT p.id, p.parent_id, p.trashed_at
    FROM folders p
    JOIN path ON p.id = path.parent_id
    WHERE p.user_id = $1
)
SELECT f.name
FROM folders f
WHERE f.user_id = $1 AND f.id = $2
  AND NOT EXISTS (SELECT 1 FROM path WHERE path.trashed_at IS NOT NULL);

-- name: DeleteAPIKeyForUser :execrows
DELETE FROM api_keys WHERE user_id = $1 AND id = $2;

-- The key is the credential, so this goes by hashed token.
-- name: GetAPIKeyByTokenHash :one
-- An expired key is treated like a revoked one.
SELECT k.id, k.user_id, k.scopes, k.folder_id, k.last_used_at, u.must_change_password
FROM api_keys k
JOIN users u ON u.id = k.user_id
WHERE k.token_hash = $1
  AND (k.expires_at IS NULL OR k.expires_at > now());

-- name: TouchAPIKey :exec
UPDATE api_keys SET last_used_at = now() WHERE id = $1;
