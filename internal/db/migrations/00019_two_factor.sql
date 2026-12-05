-- +goose Up
-- A user's authenticator app secret, sealed by the server's keyring and bound to the user.
-- A row without confirmed_at is a setup in progress, which signing in ignores.
CREATE TABLE two_factor (
    user_id uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    key_id text NOT NULL,
    secret_ciphertext bytea NOT NULL,
    confirmed_at timestamptz,
    -- The newest 30-second step a code was accepted for, so no code works twice.
    last_step bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- One-time codes for when the authenticator is lost, stored hashed. Using one deletes it.
CREATE TABLE recovery_codes (
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash bytea NOT NULL,
    PRIMARY KEY (user_id, code_hash)
);

-- +goose Down
DROP TABLE recovery_codes;
DROP TABLE two_factor;
