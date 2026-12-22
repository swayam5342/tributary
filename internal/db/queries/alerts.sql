-- name: UpsertAlertTarget :exec
INSERT INTO alert_targets (user_id, kind, url_key_id, url_ciphertext, host)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (user_id) DO UPDATE
SET kind = excluded.kind,
    url_key_id = excluded.url_key_id,
    url_ciphertext = excluded.url_ciphertext,
    host = excluded.host,
    updated_at = now();

-- name: GetAlertTargetForUser :one
SELECT * FROM alert_targets WHERE user_id = $1;

-- name: DeleteAlertTargetForUser :execrows
DELETE FROM alert_targets WHERE user_id = $1;

-- Only the alerts job calls this.
-- name: ListAlertTargets :many
SELECT * FROM alert_targets ORDER BY user_id;

-- A condition that has cleared is forgotten, so it's announced again if it comes back.
-- name: ClearReachableAlerts :exec
UPDATE storage_connections
SET alerted_unreachable_at = NULL
WHERE alerted_unreachable_at IS NOT NULL AND check_ok;

-- name: ClearFullAlerts :exec
UPDATE storage_connections
SET alerted_full_at = NULL
WHERE alerted_full_at IS NOT NULL
  AND NOT (coalesce(check_ok, false) AND NOT draining AND limit_bytes > 0
           AND used_bytes >= limit_bytes * sqlc.arg(nearly_full)::float8);

-- name: ListUnreachableToAlertForUser :many
SELECT id, coalesce(settings->>'email', name)::text AS summary
FROM storage_connections
WHERE user_id = $1 AND check_ok = false AND alerted_unreachable_at IS NULL
ORDER BY created_at, id;

-- name: ListFullToAlertForUser :many
SELECT id, coalesce(settings->>'email', name)::text AS summary, used_bytes::bigint AS used_bytes, limit_bytes::bigint AS limit_bytes
FROM storage_connections
WHERE user_id = sqlc.arg(user_id) AND check_ok AND NOT draining AND alerted_full_at IS NULL
  AND limit_bytes > 0 AND used_bytes >= limit_bytes * sqlc.arg(nearly_full)::float8
ORDER BY created_at, id;

-- name: ListProblemsToAlertForUser :many
SELECT p.id, p.connection_id, p.kind, p.name, coalesce(c.settings->>'email', c.name)::text AS summary
FROM file_problems p
JOIN storage_connections c ON c.id = p.connection_id
WHERE p.user_id = $1 AND p.alerted_at IS NULL
ORDER BY p.found_at, p.id;

-- name: ListExpiringKeysToAlertForUser :many
SELECT id, name, expires_at::timestamptz AS expires_at
FROM api_keys
WHERE user_id = sqlc.arg(user_id) AND alerted_expiry_at IS NULL
  AND expires_at > now() AND expires_at <= now() + sqlc.arg(warn_within)::interval
ORDER BY expires_at, id;

-- name: MarkUnreachableAlerted :exec
UPDATE storage_connections SET alerted_unreachable_at = now() WHERE user_id = $1 AND id = $2;

-- name: MarkFullAlerted :exec
UPDATE storage_connections SET alerted_full_at = now() WHERE user_id = $1 AND id = $2;

-- name: MarkProblemsAlerted :exec
UPDATE file_problems SET alerted_at = now() WHERE user_id = $1 AND id = ANY(sqlc.arg(ids)::uuid[]);

-- name: MarkKeyExpiryAlerted :exec
UPDATE api_keys SET alerted_expiry_at = now() WHERE user_id = $1 AND id = $2;
