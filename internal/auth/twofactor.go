package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238's default, and the only one every authenticator app supports. HMAC-SHA1 is still sound.
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/audit"
	"github.com/swayam5342/tributary/internal/httpx"
	"github.com/swayam5342/tributary/internal/secrets"
)

const (
	totpStepSeconds   = 30
	totpSecretBytes   = 20
	totpIssuer        = "Tributary"
	recoveryCodeCount = 10
	recoveryCodeChars = 16
	// challengeLifetime is how long someone has to type a code after their password.
	challengeLifetime = 5 * time.Minute

	twoFactorContextID = "two-factor:"
	challengeContextID = "sign-in-challenge"

	factorTOTP     = "totp"
	factorRecovery = "recovery_code"
)

// Errors the handlers turn into stable API error codes.
var (
	ErrTwoFactorEnabled = errors.New("two-factor sign-in is already on")
	ErrTwoFactorOff     = errors.New("two-factor sign-in is off")
	ErrInvalidCode      = errors.New("invalid two-factor code")
	ErrChallengeExpired = errors.New("sign-in challenge expired")
)

var base32NoPadding = base32.StdEncoding.WithPadding(base32.NoPadding)

// TwoFactorSetup is what an authenticator app needs: the secret, for typing in,
// and the same as an otpauth address, for a QR code.
type TwoFactorSetup struct {
	Secret string
	URI    string
}

// StartTwoFactor makes a new secret for the user to add to their authenticator.
// Nothing changes at sign-in until EnableTwoFactor proves the app has it.
func (s *Service) StartTwoFactor(ctx context.Context, userID uuid.UUID) (TwoFactorSetup, error) {
	found, err := s.store.Account(ctx, userID)
	if err != nil {
		return TwoFactorSetup{}, err
	}
	secret := make([]byte, totpSecretBytes)
	_, _ = rand.Read(secret) // crypto/rand never returns an error.
	if err := s.store.StartTwoFactorSetup(ctx, userID, s.sealSecret(userID, secret)); err != nil {
		return TwoFactorSetup{}, err
	}
	encoded := base32NoPadding.EncodeToString(secret)
	query := url.Values{"secret": {encoded}, "issuer": {totpIssuer}}
	return TwoFactorSetup{
		Secret: encoded,
		URI:    "otpauth://totp/" + url.PathEscape(totpIssuer+":"+found.Email) + "?" + query.Encode(),
	}, nil
}

// EnableTwoFactor turns two-factor sign-in on once a code shows the authenticator
// has the secret. It returns recovery codes, which are never shown again, and
// signs out the user's other devices, as changing the password does.
func (s *Service) EnableTwoFactor(ctx context.Context, p httpx.Principal, code string, c Client) ([]string, error) {
	record, err := s.store.TwoFactor(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	if record.confirmed {
		return nil, ErrTwoFactorEnabled
	}
	if err := s.checkTOTP(ctx, p.UserID, record, code); err != nil {
		return nil, err
	}
	codes, hashes := newRecoveryCodes()
	err = s.store.InTx(ctx, func(tx *Store) error {
		// The secret is matched, so a setup restarted in another tab meanwhile
		// can't be turned on with a secret the app doesn't have.
		if err := tx.ConfirmTwoFactor(ctx, p.UserID, record.sealed); err != nil {
			return err
		}
		if err := tx.ReplaceRecoveryCodes(ctx, p.UserID, hashes); err != nil {
			return err
		}
		if err := tx.DeleteOtherSessionsForUser(ctx, p.UserID, p.SessionID); err != nil {
			return err
		}
		return tx.Audit().Record(ctx, audit.Event{ActorID: p.UserID, Action: audit.ActionTwoFactorEnabled, IP: c.IP})
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// DisableTwoFactor turns two-factor sign-in off. It takes the password as well as
// a code, so a device left signed in isn't enough. Accounts that sign in with
// Google have no password, so for them the code is all.
func (s *Service) DisableTwoFactor(ctx context.Context, p httpx.Principal, password, code string, c Client) error {
	found, err := s.store.Account(ctx, p.UserID)
	if err != nil {
		return err
	}
	if found.passwordHash != "" {
		matches, err := s.hasher.verify(ctx, found.passwordHash, password)
		if err != nil {
			return fmt.Errorf("verify password: %w", err)
		}
		if !matches {
			return ErrInvalidCredentials
		}
	}
	factor, err := s.checkSecondFactor(ctx, p.UserID, code)
	if err != nil {
		return err
	}
	return s.store.InTx(ctx, func(tx *Store) error {
		if err := tx.DeleteTwoFactor(ctx, p.UserID); err != nil {
			return err
		}
		return tx.Audit().Record(ctx, audit.Event{
			ActorID:  p.UserID,
			Action:   audit.ActionTwoFactorDisabled,
			IP:       c.IP,
			Metadata: map[string]any{"factor": factor},
		})
	})
}

// ResetTwoFactor turns off someone's two-factor sign-in for them, when they've
// lost their authenticator and their recovery codes. Only the admin's user list
// calls this, and it can't be used on the admin's own account: that's what the
// command line is for.
func (s *Service) ResetTwoFactor(ctx context.Context, actor, target uuid.UUID, c Client) error {
	if actor == target {
		return ErrOwnAccount
	}
	return s.store.InTx(ctx, func(tx *Store) error {
		found, err := tx.Account(ctx, target)
		if err != nil {
			return err
		}
		return resetTwoFactor(ctx, tx, found, actor, c.IP)
	})
}

// ResetTwoFactorFromCLI gets someone back in, the admin included, when their
// authenticator and recovery codes are gone.
func (s *Service) ResetTwoFactorFromCLI(ctx context.Context, rawEmail string) error {
	email, ok := normalizeEmail(rawEmail)
	if !ok {
		return ErrUserNotFound
	}
	return s.store.InTx(ctx, func(tx *Store) error {
		found, err := tx.AccountForLogin(ctx, email)
		if err != nil {
			return err
		}
		return resetTwoFactor(ctx, tx, found, uuid.Nil, cliActor)
	})
}

func resetTwoFactor(ctx context.Context, tx *Store, found account, actor uuid.UUID, ip string) error {
	if err := tx.DeleteTwoFactor(ctx, found.ID); err != nil {
		return err
	}
	return tx.Audit().Record(ctx, audit.Event{
		ActorID:  actor,
		Action:   audit.ActionTwoFactorReset,
		IP:       ip,
		Metadata: map[string]any{"email": found.Email},
	})
}

// startSignIn is where every sign-in to an existing account goes once its first
// factor checks out. With two-factor sign-in on, it returns a challenge instead
// of a session, and nothing is recorded until the code is right.
func (s *Service) startSignIn(ctx context.Context, tx *Store, userID uuid.UUID, method string, c Client) (Issued, error) {
	record, err := tx.TwoFactor(ctx, userID)
	switch {
	case err == nil && record.confirmed:
		return Issued{Challenge: s.sealChallenge(userID, method, s.clock())}, nil
	case err != nil && !errors.Is(err, ErrTwoFactorOff):
		return Issued{}, err
	}
	return signInTx(ctx, tx, userID, method, c)
}

// ChallengeUser says whose sign-in a challenge is for, so that guesses at the
// code can be limited per account.
func (s *Service) ChallengeUser(token string) (uuid.UUID, error) {
	userID, _, err := s.openChallenge(token, s.clock())
	return userID, err
}

// CompleteSignIn takes the code that a challenge is waiting for, from the
// authenticator or a recovery code, and starts the session.
func (s *Service) CompleteSignIn(ctx context.Context, token, code string, c Client) (Issued, error) {
	userID, method, err := s.openChallenge(token, s.clock())
	if err != nil {
		return Issued{}, err
	}
	factor, err := s.checkSecondFactor(ctx, userID, code)
	switch {
	case errors.Is(err, ErrInvalidCode):
		auditErr := s.store.Audit().Record(ctx, audit.Event{
			ActorID:  userID,
			Action:   audit.ActionLoginFailed,
			IP:       c.IP,
			Metadata: map[string]any{"method": method, "reason": "two_factor"},
		})
		return Issued{}, errors.Join(err, auditErr)
	case errors.Is(err, ErrTwoFactorOff):
		// Turned off, or the account deleted, since the password was checked.
		return Issued{}, ErrChallengeExpired
	case err != nil:
		return Issued{}, err
	}
	var issued Issued
	err = s.store.InTx(ctx, func(tx *Store) error {
		err := tx.Audit().Record(ctx, audit.Event{
			ActorID:  userID,
			Action:   audit.ActionLogin,
			IP:       c.IP,
			Metadata: map[string]any{"method": method, "second_factor": factor},
		})
		if err != nil {
			return err
		}
		issued, err = issueSession(ctx, tx, userID, c)
		return err
	})
	if err != nil {
		return Issued{}, err
	}
	return issued, nil
}

// checkSecondFactor accepts a code from the authenticator or an unused recovery
// code, and says which it was.
func (s *Service) checkSecondFactor(ctx context.Context, userID uuid.UUID, code string) (string, error) {
	record, err := s.store.TwoFactor(ctx, userID)
	if err != nil {
		return "", err
	}
	if !record.confirmed {
		return "", ErrTwoFactorOff
	}
	if isTOTPCode(normalizeCode(code)) {
		return factorTOTP, s.checkTOTP(ctx, userID, record, code)
	}
	used, err := s.store.UseRecoveryCode(ctx, userID, hashRecoveryCode(code))
	if err != nil {
		return "", err
	}
	if !used {
		return "", ErrInvalidCode
	}
	return factorRecovery, nil
}

// checkTOTP accepts a code from the authenticator once. A code that worked
// can't be used again, even within its 30 seconds.
func (s *Service) checkTOTP(ctx context.Context, userID uuid.UUID, record twoFactorRecord, code string) error {
	secret, err := s.keyring.Decrypt(record.sealed, twoFactorContextID+userID.String())
	if err != nil {
		return fmt.Errorf("open two-factor secret: %w", err)
	}
	step, ok := matchTOTP(secret, normalizeCode(code), s.clock())
	if !ok {
		return ErrInvalidCode
	}
	fresh, err := s.store.UseTwoFactorStep(ctx, userID, step)
	if err != nil {
		return err
	}
	if !fresh {
		return ErrInvalidCode
	}
	return nil
}

func (s *Service) sealSecret(userID uuid.UUID, secret []byte) secrets.Sealed {
	return s.keyring.Encrypt(secret, twoFactorContextID+userID.String())
}

// sealChallenge makes the token a browser holds between the password and the
// code. It's sealed rather than stored, so it needs no table or cleanup, and it
// can't be forged or stretched past its expiry.
func (s *Service) sealChallenge(userID uuid.UUID, method string, now time.Time) string {
	plain := strings.Join([]string{userID.String(), method, strconv.FormatInt(now.Add(challengeLifetime).Unix(), 10)}, "|")
	sealed := s.keyring.Encrypt([]byte(plain), challengeContextID)
	return sealed.KeyID + "." + base64.RawURLEncoding.EncodeToString(sealed.Ciphertext)
}

func (s *Service) openChallenge(token string, now time.Time) (uuid.UUID, string, error) {
	// Key IDs are the operator's to name, so the split is at the last dot, which
	// base64 never contains.
	cut := strings.LastIndexByte(token, '.')
	if cut < 0 {
		return uuid.Nil, "", ErrChallengeExpired
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(token[cut+1:])
	if err != nil {
		return uuid.Nil, "", ErrChallengeExpired
	}
	plain, err := s.keyring.Decrypt(secrets.Sealed{KeyID: token[:cut], Ciphertext: ciphertext}, challengeContextID)
	if err != nil {
		return uuid.Nil, "", ErrChallengeExpired
	}
	parts := strings.Split(string(plain), "|")
	if len(parts) != 3 {
		return uuid.Nil, "", ErrChallengeExpired
	}
	userID, err := uuid.Parse(parts[0])
	if err != nil {
		return uuid.Nil, "", ErrChallengeExpired
	}
	expires, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || now.Unix() > expires {
		return uuid.Nil, "", ErrChallengeExpired
	}
	return userID, parts[1], nil
}

// totpCode is RFC 6238's code for one 30-second step: six digits, HMAC-SHA1.
func totpCode(secret []byte, step int64) string {
	var message [8]byte
	binary.BigEndian.PutUint64(message[:], uint64(step)) //nolint:gosec // Steps since 1970 are positive.
	mac := hmac.New(sha1.New, secret)
	mac.Write(message[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1_000_000)
}

// matchTOTP finds the step a code belongs to, allowing one either side because a
// phone's clock and the server's are rarely exactly together.
func matchTOTP(secret []byte, code string, now time.Time) (int64, bool) {
	current := now.Unix() / totpStepSeconds
	for step := current - 1; step <= current+1; step++ {
		if subtle.ConstantTimeCompare([]byte(totpCode(secret, step)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// normalizeCode takes what someone typed: authenticator apps show "123 456", and
// recovery codes are printed in groups with dashes.
func normalizeCode(code string) string {
	return strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(code)))
}

func isTOTPCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// newRecoveryCodes makes the codes to show once and the hashes to keep. Each is
// 80 random bits, so like session tokens they need no slow hash.
func newRecoveryCodes() ([]string, [][]byte) {
	codes := make([]string, 0, recoveryCodeCount)
	hashes := make([][]byte, 0, recoveryCodeCount)
	for range recoveryCodeCount {
		raw := rand.Text()[:recoveryCodeChars]
		codes = append(codes, raw[:4]+"-"+raw[4:8]+"-"+raw[8:12]+"-"+raw[12:])
		hashes = append(hashes, hashToken(raw))
	}
	return codes, hashes
}

func hashRecoveryCode(code string) []byte {
	return hashToken(normalizeCode(code))
}
