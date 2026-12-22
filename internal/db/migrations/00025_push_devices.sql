-- +goose Up
-- Browsers and phones that show alerts as notifications. The push address and the
-- keys the browser gave are one sealed value, because the address lets anyone send
-- to that device. endpoint_hash finds the same browser again without unsealing, and
-- a browser belongs to whoever signed it up last.
CREATE TABLE push_devices (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id           uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    endpoint_hash     bytea NOT NULL UNIQUE,
    -- The push service's host, which is safe to show.
    host              text NOT NULL,
    user_agent        text NOT NULL,
    sealed_key_id     text NOT NULL,
    sealed_ciphertext bytea NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX push_devices_user_idx ON push_devices (user_id, created_at);

-- +goose Down
DROP TABLE push_devices;
