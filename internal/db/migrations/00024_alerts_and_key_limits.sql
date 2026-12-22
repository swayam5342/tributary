-- +goose Up
-- A key can be limited to one folder and what's inside it. Deleting the folder deletes
-- the key: falling back to everything would widen what a leaked key can reach.
ALTER TABLE api_keys
    ADD COLUMN folder_id         uuid REFERENCES folders (id) ON DELETE CASCADE,
    ADD COLUMN expires_at        timestamptz,
    -- When its owner was told it's about to expire.
    ADD COLUMN alerted_expiry_at timestamptz;

-- What the quota sync last saw as the account's size, 0 for no limit, so an alert can
-- say an account is nearly full. The alerted_ columns say a condition was announced,
-- and go back to NULL once it clears, so it's announced again if it comes back.
ALTER TABLE storage_connections
    ADD COLUMN limit_bytes            bigint,
    ADD COLUMN alerted_unreachable_at timestamptz,
    ADD COLUMN alerted_full_at        timestamptz;

ALTER TABLE file_problems ADD COLUMN alerted_at timestamptz;

-- Where each person's alerts go. The address grants access to the service on its own,
-- so it's sealed like a token, bound to the user.
CREATE TABLE alert_targets (
    user_id        uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    kind           text NOT NULL CHECK (kind IN ('ntfy', 'discord', 'telegram', 'json')),
    url_key_id     text NOT NULL,
    url_ciphertext bytea NOT NULL,
    -- Only the host, so the owner can see where alerts go.
    host           text NOT NULL,
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE alert_targets;
ALTER TABLE file_problems DROP COLUMN alerted_at;
ALTER TABLE storage_connections
    DROP COLUMN alerted_full_at,
    DROP COLUMN alerted_unreachable_at,
    DROP COLUMN limit_bytes;
ALTER TABLE api_keys
    DROP COLUMN alerted_expiry_at,
    DROP COLUMN expires_at,
    DROP COLUMN folder_id;
