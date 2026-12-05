-- A new setup replaces an unfinished one, but never one that's turned on.
-- name: StartTwoFactorSetup :execrows
INSERT INTO two_factor (user_id, key_id, secret_ciphertext)
VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE
SET key_id = excluded.key_id,
    secret_ciphertext = excluded.secret_ciphertext,
    last_step = 0,
    created_at = now()
WHERE two_factor.confirmed_at IS NULL;

-- name: GetTwoFactor :one
SELECT key_id, secret_ciphertext, confirmed_at, last_step
FROM two_factor
WHERE user_id = $1;

-- Matching the secret means a setup restarted meanwhile isn't the one turned on.
-- name: ConfirmTwoFactor :execrows
UPDATE two_factor
SET confirmed_at = now()
WHERE user_id = $1 AND secret_ciphertext = $2 AND confirmed_at IS NULL;

-- Only a newer step is accepted, which is what stops a code being used twice,
-- even by two requests at once.
-- name: UseTwoFactorStep :execrows
UPDATE two_factor SET last_step = $2 WHERE user_id = $1 AND last_step < $2;

-- name: DeleteTwoFactor :execrows
DELETE FROM two_factor WHERE user_id = $1;

-- name: DeleteRecoveryCodes :exec
DELETE FROM recovery_codes WHERE user_id = $1;

-- name: AddRecoveryCode :exec
INSERT INTO recovery_codes (user_id, code_hash) VALUES ($1, $2);

-- name: UseRecoveryCode :execrows
DELETE FROM recovery_codes WHERE user_id = $1 AND code_hash = $2;
