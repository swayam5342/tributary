package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/swayam5342/tributary/internal/db/dbgen"
	"github.com/swayam5342/tributary/internal/secrets"
)

// twoFactorRecord is a user's authenticator secret, still sealed.
type twoFactorRecord struct {
	sealed    secrets.Sealed
	confirmed bool
}

// StartTwoFactorSetup saves a new secret waiting to be confirmed. It returns
// ErrTwoFactorEnabled if the user already has two-factor sign-in turned on.
func (s *Store) StartTwoFactorSetup(ctx context.Context, userID uuid.UUID, sealed secrets.Sealed) error {
	rows, err := s.queries.StartTwoFactorSetup(ctx, dbgen.StartTwoFactorSetupParams{
		UserID:           userID,
		KeyID:            sealed.KeyID,
		SecretCiphertext: sealed.Ciphertext,
	})
	if err != nil {
		return fmt.Errorf("start two-factor setup: %w", err)
	}
	if rows == 0 {
		return ErrTwoFactorEnabled
	}
	return nil
}

// TwoFactor returns a user's secret. It returns ErrTwoFactorOff if there's none,
// not even one being set up.
func (s *Store) TwoFactor(ctx context.Context, userID uuid.UUID) (twoFactorRecord, error) {
	row, err := s.queries.GetTwoFactor(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return twoFactorRecord{}, ErrTwoFactorOff
	}
	if err != nil {
		return twoFactorRecord{}, fmt.Errorf("get two-factor: %w", err)
	}
	return twoFactorRecord{
		sealed:    secrets.Sealed{KeyID: row.KeyID, Ciphertext: row.SecretCiphertext},
		confirmed: row.ConfirmedAt != nil,
	}, nil
}

// ConfirmTwoFactor turns on the secret that was being set up. It returns
// ErrInvalidCode if that secret has been replaced or turned on since.
func (s *Store) ConfirmTwoFactor(ctx context.Context, userID uuid.UUID, sealed secrets.Sealed) error {
	rows, err := s.queries.ConfirmTwoFactor(ctx, dbgen.ConfirmTwoFactorParams{UserID: userID, SecretCiphertext: sealed.Ciphertext})
	if err != nil {
		return fmt.Errorf("confirm two-factor: %w", err)
	}
	if rows == 0 {
		return ErrInvalidCode
	}
	return nil
}

// UseTwoFactorStep records that a code for this step was accepted. It reports
// false if that step, or a later one, was already used.
func (s *Store) UseTwoFactorStep(ctx context.Context, userID uuid.UUID, step int64) (bool, error) {
	rows, err := s.queries.UseTwoFactorStep(ctx, dbgen.UseTwoFactorStepParams{UserID: userID, LastStep: step})
	if err != nil {
		return false, fmt.Errorf("use two-factor step: %w", err)
	}
	return rows == 1, nil
}

// DeleteTwoFactor turns two-factor sign-in off and drops the recovery codes. It
// returns ErrTwoFactorOff if there was nothing to remove.
func (s *Store) DeleteTwoFactor(ctx context.Context, userID uuid.UUID) error {
	if err := s.queries.DeleteRecoveryCodes(ctx, userID); err != nil {
		return fmt.Errorf("delete recovery codes: %w", err)
	}
	rows, err := s.queries.DeleteTwoFactor(ctx, userID)
	if err != nil {
		return fmt.Errorf("delete two-factor: %w", err)
	}
	if rows == 0 {
		return ErrTwoFactorOff
	}
	return nil
}

// ReplaceRecoveryCodes swaps a user's recovery codes for these hashes.
func (s *Store) ReplaceRecoveryCodes(ctx context.Context, userID uuid.UUID, hashes [][]byte) error {
	if err := s.queries.DeleteRecoveryCodes(ctx, userID); err != nil {
		return fmt.Errorf("delete recovery codes: %w", err)
	}
	for _, hash := range hashes {
		if err := s.queries.AddRecoveryCode(ctx, dbgen.AddRecoveryCodeParams{UserID: userID, CodeHash: hash}); err != nil {
			return fmt.Errorf("add recovery code: %w", err)
		}
	}
	return nil
}

// UseRecoveryCode deletes a matching recovery code, reporting whether there was one.
func (s *Store) UseRecoveryCode(ctx context.Context, userID uuid.UUID, hash []byte) (bool, error) {
	rows, err := s.queries.UseRecoveryCode(ctx, dbgen.UseRecoveryCodeParams{UserID: userID, CodeHash: hash})
	if err != nil {
		return false, fmt.Errorf("use recovery code: %w", err)
	}
	return rows == 1, nil
}
