package auth

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/httpx"
	"github.com/swayam5342/tributary/internal/secrets"
)

// testNow is the start of a 30-second step, so codes don't drift mid-test.
var testNow = time.Unix(1_800_000_000, 0)

func testKeyring(t *testing.T) *secrets.Keyring {
	t.Helper()
	return keyringOf(t, 9)
}

func keyringOf(t *testing.T, fill byte) *secrets.Keyring {
	t.Helper()
	keyring, err := secrets.NewKeyring(map[string][]byte{"k1": bytes.Repeat([]byte{fill}, 32)}, "k1")
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return keyring
}

// codeAt is the authenticator's code offset steps from testNow.
func codeAt(secret []byte, offset int64) string {
	return totpCode(secret, testNow.Unix()/totpStepSeconds+offset)
}

func TestTOTPMatchesRFC6238(t *testing.T) {
	// RFC 6238 appendix B's SHA-1 vectors. They have eight digits, and six-digit
	// codes are their last six.
	secret := []byte("12345678901234567890")
	for unix, want := range map[int64]string{
		59:          "287082",
		1111111109:  "081804",
		1111111111:  "050471",
		1234567890:  "005924",
		2000000000:  "279037",
		20000000000: "353130",
	} {
		if got := totpCode(secret, unix/totpStepSeconds); got != want {
			t.Errorf("code at %d = %s, want %s", unix, got, want)
		}
	}
}

func TestMatchTOTPAllowsOneStepOfDrift(t *testing.T) {
	secret := []byte("12345678901234567890")
	for offset, want := range map[int64]bool{-2: false, -1: true, 0: true, 1: true, 2: false} {
		step, ok := matchTOTP(secret, codeAt(secret, offset), testNow)
		if ok != want {
			t.Errorf("offset %d: matched = %v, want %v", offset, ok, want)
		}
		if ok && step != testNow.Unix()/totpStepSeconds+offset {
			t.Errorf("offset %d: step = %d", offset, step)
		}
	}
}

func TestChallenges(t *testing.T) {
	s := &Service{keyring: testKeyring(t), clock: func() time.Time { return testNow }}
	userID := uuid.New()
	token := s.sealChallenge(userID, "password", testNow)

	gotUser, method, err := s.openChallenge(token, testNow.Add(challengeLifetime))
	if err != nil || gotUser != userID || method != "password" {
		t.Errorf("open = %v, %q, %v", gotUser, method, err)
	}
	if _, _, err := s.openChallenge(token, testNow.Add(challengeLifetime+time.Second)); !errors.Is(err, ErrChallengeExpired) {
		t.Errorf("expired: error = %v", err)
	}
	tampered := token[:len(token)-2] + "AA"
	if _, _, err := s.openChallenge(tampered, testNow); !errors.Is(err, ErrChallengeExpired) {
		t.Errorf("tampered: error = %v", err)
	}
	for _, bad := range []string{"", "nodot", "k1.!!!", "missing." + token[strings.LastIndexByte(token, '.')+1:]} {
		if _, _, err := s.openChallenge(bad, testNow); !errors.Is(err, ErrChallengeExpired) {
			t.Errorf("%q: error = %v", bad, err)
		}
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes, hashes := newRecoveryCodes()
	if len(codes) != recoveryCodeCount || len(hashes) != recoveryCodeCount {
		t.Fatalf("%d codes, %d hashes", len(codes), len(hashes))
	}
	seen := map[string]bool{}
	for i, code := range codes {
		if len(code) != recoveryCodeChars+3 || strings.Count(code, "-") != 3 || seen[code] {
			t.Errorf("code %q", code)
		}
		seen[code] = true
		loose := " " + strings.ToLower(strings.ReplaceAll(code, "-", " ")) + " "
		if !bytes.Equal(hashRecoveryCode(loose), hashes[i]) {
			t.Errorf("%q doesn't match its own hash when typed loosely", code)
		}
		if isTOTPCode(normalizeCode(code)) {
			t.Errorf("%q looks like an authenticator code", code)
		}
	}
}

// enableTwoFactor turns two-factor sign-in on for a signed-in user, as of testNow.
func (f *fixture) enableTwoFactor(t *testing.T, issued Issued) ([]byte, []string) {
	t.Helper()
	f.service.clock = func() time.Time { return testNow }
	setup, err := f.service.StartTwoFactor(f.ctx, issued.User.ID)
	if err != nil {
		t.Fatalf("StartTwoFactor: %v", err)
	}
	if !strings.HasPrefix(setup.URI, "otpauth://totp/Tributary:") || !strings.Contains(setup.URI, "secret="+setup.Secret) {
		t.Errorf("uri = %q", setup.URI)
	}
	secret, err := base32NoPadding.DecodeString(setup.Secret)
	if err != nil {
		t.Fatalf("decode secret: %v", err)
	}
	codes, err := f.service.EnableTwoFactor(f.ctx, f.principal(t, issued), codeAt(secret, -1), client)
	if err != nil {
		t.Fatalf("EnableTwoFactor: %v", err)
	}
	return secret, codes
}

func (f *fixture) principal(t *testing.T, issued Issued) httpx.Principal {
	t.Helper()
	p, err := f.service.ResolveSession(f.ctx, issued.Token)
	if err != nil {
		t.Fatalf("ResolveSession: %v", err)
	}
	return p
}

func testEnableTwoFactor(t *testing.T, f *fixture) {
	first := f.register(t, "person@example.org")
	if _, err := f.service.Login(f.ctx, "person@example.org", goodPassword, client); err != nil {
		t.Fatalf("Login: %v", err)
	}
	_, codes := f.enableTwoFactor(t, first)
	if len(codes) != recoveryCodeCount {
		t.Errorf("%d recovery codes", len(codes))
	}
	if got := f.count(t, `SELECT count(*) FROM sessions`); got != 1 {
		t.Errorf("%d sessions, want only the one that turned it on", got)
	}
	me, err := f.service.Me(f.ctx, first.User.ID)
	if err != nil || !me.TwoFactorEnabled {
		t.Errorf("me = %+v, %v", me, err)
	}
	if got := f.auditCount(t, "auth.two_factor_enabled"); got != 1 {
		t.Errorf("audit events = %d", got)
	}
	if _, err := f.service.StartTwoFactor(f.ctx, first.User.ID); !errors.Is(err, ErrTwoFactorEnabled) {
		t.Errorf("starting again: error = %v, want ErrTwoFactorEnabled", err)
	}
}

func testEnableNeedsTheRightCode(t *testing.T, f *fixture) {
	first := f.register(t, "person@example.org")
	f.service.clock = func() time.Time { return testNow }
	old, err := f.service.StartTwoFactor(f.ctx, first.User.ID)
	if err != nil {
		t.Fatalf("StartTwoFactor: %v", err)
	}
	// Starting again replaces the secret, so the first one's codes stop working.
	if _, err := f.service.StartTwoFactor(f.ctx, first.User.ID); err != nil {
		t.Fatalf("StartTwoFactor again: %v", err)
	}
	oldSecret, _ := base32NoPadding.DecodeString(old.Secret)
	for _, code := range []string{codeAt(oldSecret, 0), "", "abcdef"} {
		if _, err := f.service.EnableTwoFactor(f.ctx, f.principal(t, first), code, client); !errors.Is(err, ErrInvalidCode) {
			t.Errorf("%q: error = %v, want ErrInvalidCode", code, err)
		}
	}
	if me, _ := f.service.Me(f.ctx, first.User.ID); me.TwoFactorEnabled {
		t.Error("turned on with a wrong code")
	}
	if issued, err := f.service.Login(f.ctx, "person@example.org", goodPassword, client); err != nil || issued.Token == "" {
		t.Errorf("an unfinished setup changed sign-in: %+v, %v", issued, err)
	}
}

func testSignInNeedsACode(t *testing.T, f *fixture) {
	first := f.register(t, "person@example.org")
	secret, codes := f.enableTwoFactor(t, first)
	sessions := f.count(t, `SELECT count(*) FROM sessions`)

	started, err := f.service.Login(f.ctx, "person@example.org", goodPassword, client)
	if err != nil || started.Token != "" || started.Challenge == "" {
		t.Fatalf("Login = %+v, %v; want a challenge and no session", started, err)
	}
	if got := f.count(t, `SELECT count(*) FROM sessions`); got != sessions {
		t.Errorf("a session was made before the code")
	}
	if _, err := f.service.CompleteSignIn(f.ctx, started.Challenge, codeAt(secret, 5), client); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("wrong code: error = %v", err)
	}
	issued, err := f.service.CompleteSignIn(f.ctx, started.Challenge, codeAt(secret, 0), client)
	if err != nil || issued.Token == "" || issued.User.Email != "person@example.org" {
		t.Fatalf("CompleteSignIn = %+v, %v", issued, err)
	}
	// A code that worked, or any older one, can't be used again.
	for _, code := range []string{codeAt(secret, 0), codeAt(secret, -1)} {
		if _, err := f.service.CompleteSignIn(f.ctx, started.Challenge, code, client); !errors.Is(err, ErrInvalidCode) {
			t.Errorf("reused code: error = %v", err)
		}
	}
	// A recovery code works once, however it's typed.
	loose := strings.ToLower(strings.ReplaceAll(codes[3], "-", " "))
	if _, err := f.service.CompleteSignIn(f.ctx, started.Challenge, loose, client); err != nil {
		t.Errorf("recovery code: %v", err)
	}
	if _, err := f.service.CompleteSignIn(f.ctx, started.Challenge, codes[3], client); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("recovery code again: error = %v", err)
	}
	if got := f.count(t, `SELECT count(*) FROM recovery_codes`); got != recoveryCodeCount-1 {
		t.Errorf("%d recovery codes left", got)
	}
	if got := f.count(t, `SELECT count(*) FROM audit_events WHERE action = 'auth.login_failed' AND metadata->>'reason' = 'two_factor'`); got != 4 {
		t.Errorf("failed code events = %d, want 4", got)
	}
	if got := f.count(t, `SELECT count(*) FROM audit_events WHERE action = 'auth.login' AND metadata->>'second_factor' = 'recovery_code'`); got != 1 {
		t.Errorf("recovery sign-ins recorded = %d", got)
	}
}

func testChallengesExpire(t *testing.T, f *fixture) {
	first := f.register(t, "person@example.org")
	secret, _ := f.enableTwoFactor(t, first)
	started, err := f.service.Login(f.ctx, "person@example.org", goodPassword, client)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	f.service.clock = func() time.Time { return testNow.Add(challengeLifetime + time.Second) }
	late := totpCode(secret, f.service.clock().Unix()/totpStepSeconds)
	if _, err := f.service.CompleteSignIn(f.ctx, started.Challenge, late, client); !errors.Is(err, ErrChallengeExpired) {
		t.Errorf("error = %v, want ErrChallengeExpired", err)
	}
	// A challenge made by another server, or with another key, doesn't open.
	other := NewService(f.service.store, keyringOf(t, 3))
	other.clock = f.service.clock
	if _, err := other.CompleteSignIn(f.ctx, started.Challenge, late, client); !errors.Is(err, ErrChallengeExpired) {
		t.Errorf("other key: error = %v", err)
	}
}

func testTwoFactorSecretsAreSealed(t *testing.T, f *fixture) {
	first := f.register(t, "person@example.org")
	secret, codes := f.enableTwoFactor(t, first)
	var stored []byte
	if err := f.pool.QueryRow(f.ctx, `SELECT secret_ciphertext FROM two_factor`).Scan(&stored); err != nil {
		t.Fatalf("read secret: %v", err)
	}
	if bytes.Contains(stored, secret) || bytes.Contains(stored, []byte(base32NoPadding.EncodeToString(secret))) {
		t.Error("the secret is stored in the clear")
	}
	var hashes []byte
	if err := f.pool.QueryRow(f.ctx, `SELECT string_agg(code_hash, '') FROM recovery_codes`).Scan(&hashes); err != nil {
		t.Fatalf("read codes: %v", err)
	}
	if bytes.Contains(hashes, []byte(strings.ReplaceAll(codes[0], "-", ""))) {
		t.Error("recovery codes are stored in the clear")
	}
	// The secret is bound to its user, so moving it to another row doesn't work.
	second := addUser(t, f.ctx, f.service, "other@example.org")
	_, err := f.pool.Exec(f.ctx, `INSERT INTO two_factor (user_id, key_id, secret_ciphertext, confirmed_at)
		SELECT $1, key_id, secret_ciphertext, now() FROM two_factor WHERE user_id = $2`, second.User.ID, first.User.ID)
	if err != nil {
		t.Fatalf("copy secret: %v", err)
	}
	started, err := f.service.Login(f.ctx, "other@example.org", goodPassword, client)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if _, err := f.service.CompleteSignIn(f.ctx, started.Challenge, codeAt(secret, 0), client); err == nil {
		t.Error("a secret copied to another account worked there")
	}
}

func testGoogleSignInNeedsACode(t *testing.T, f *fixture) {
	first, err := f.service.SignInWithGoogle(f.ctx, googleID("sub-1", "person@example.org"), client)
	if err != nil {
		t.Fatalf("SignInWithGoogle: %v", err)
	}
	secret, _ := f.enableTwoFactor(t, first)
	started, err := f.service.SignInWithGoogle(f.ctx, googleID("sub-1", "person@example.org"), client)
	if err != nil || started.Token != "" || started.Challenge == "" {
		t.Fatalf("SignInWithGoogle = %+v, %v; want a challenge", started, err)
	}
	if _, err := f.service.CompleteSignIn(f.ctx, started.Challenge, codeAt(secret, 0), client); err != nil {
		t.Errorf("CompleteSignIn: %v", err)
	}
	// With no password, the code alone turns it off.
	if err := f.service.DisableTwoFactor(f.ctx, f.principal(t, first), "", codeAt(secret, 1), client); err != nil {
		t.Errorf("DisableTwoFactor: %v", err)
	}
}

func testDisableTwoFactor(t *testing.T, f *fixture) {
	first := f.register(t, "person@example.org")
	secret, _ := f.enableTwoFactor(t, first)
	p := f.principal(t, first)
	if err := f.service.DisableTwoFactor(f.ctx, p, "wrong password", codeAt(secret, 0), client); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("wrong password: error = %v", err)
	}
	if err := f.service.DisableTwoFactor(f.ctx, p, goodPassword, codeAt(secret, 5), client); !errors.Is(err, ErrInvalidCode) {
		t.Errorf("wrong code: error = %v", err)
	}
	if err := f.service.DisableTwoFactor(f.ctx, p, goodPassword, codeAt(secret, 0), client); err != nil {
		t.Fatalf("DisableTwoFactor: %v", err)
	}
	if got := f.count(t, `SELECT count(*) FROM two_factor`) + f.count(t, `SELECT count(*) FROM recovery_codes`); got != 0 {
		t.Errorf("%d rows left behind", got)
	}
	if issued, err := f.service.Login(f.ctx, "person@example.org", goodPassword, client); err != nil || issued.Token == "" {
		t.Errorf("Login = %+v, %v; want a session straight away", issued, err)
	}
	if err := f.service.DisableTwoFactor(f.ctx, p, goodPassword, codeAt(secret, 1), client); !errors.Is(err, ErrTwoFactorOff) {
		t.Errorf("already off: error = %v", err)
	}
	if got := f.auditCount(t, "auth.two_factor_disabled"); got != 1 {
		t.Errorf("audit events = %d", got)
	}
}

func testResetTwoFactor(t *testing.T, f *fixture) {
	boss := f.register(t, "boss@example.org")
	person := addUser(t, f.ctx, f.service, "person@example.org")
	f.enableTwoFactor(t, person)
	if err := f.service.ResetTwoFactor(f.ctx, boss.User.ID, boss.User.ID, client); !errors.Is(err, ErrOwnAccount) {
		t.Errorf("own account: error = %v", err)
	}
	if err := f.service.ResetTwoFactor(f.ctx, boss.User.ID, person.User.ID, client); err != nil {
		t.Fatalf("ResetTwoFactor: %v", err)
	}
	if err := f.service.ResetTwoFactor(f.ctx, boss.User.ID, person.User.ID, client); !errors.Is(err, ErrTwoFactorOff) {
		t.Errorf("already off: error = %v", err)
	}
	// The command line is how the admin gets back in.
	f.enableTwoFactor(t, boss)
	if err := f.service.ResetTwoFactorFromCLI(f.ctx, "BOSS@example.org"); err != nil {
		t.Fatalf("ResetTwoFactorFromCLI: %v", err)
	}
	if err := f.service.ResetTwoFactorFromCLI(f.ctx, "nobody@example.org"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("unknown user: error = %v", err)
	}
	if got := f.count(t, `SELECT count(*) FROM two_factor`); got != 0 {
		t.Errorf("%d secrets left", got)
	}
	if got := f.auditCount(t, "user.two_factor_reset"); got != 2 {
		t.Errorf("audit events = %d, want 2", got)
	}
}

// Handler tests.

func (s *server) enableTwoFactor(b *browser) []byte {
	s.t.Helper()
	s.service.clock = func() time.Time { return testNow }
	rec := b.do(http.MethodPost, "/api/v1/auth/two-factor/setup", nil)
	if rec.Code != http.StatusOK {
		s.t.Fatalf("setup: status = %d, body %s", rec.Code, rec.Body)
	}
	secret, err := base32NoPadding.DecodeString(decode[map[string]string](s.t, rec)["secret"])
	if err != nil {
		s.t.Fatalf("decode secret: %v", err)
	}
	rec = b.do(http.MethodPost, "/api/v1/auth/two-factor/enable", map[string]string{"code": codeAt(secret, -1)})
	if rec.Code != http.StatusOK {
		s.t.Fatalf("enable: status = %d, body %s", rec.Code, rec.Body)
	}
	if codes := decode[map[string][]string](s.t, rec)["codes"]; len(codes) != recoveryCodeCount {
		s.t.Errorf("%d recovery codes", len(codes))
	}
	return secret
}

func testSignInWithCode(t *testing.T, s *server) {
	secret := s.enableTwoFactor(s.signUp("person@example.org"))
	b := s.browser()
	rec := b.do(http.MethodPost, "/api/v1/auth/login", credentials("person@example.org"))
	if rec.Code != http.StatusAccepted || !decode[map[string]bool](t, rec)["two_factor_required"] {
		t.Fatalf("login: status = %d, body %s", rec.Code, rec.Body)
	}
	if _, ok := b.cookies[httpx.SessionCookieName]; ok {
		t.Fatal("a session cookie came before the code")
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == challengeCookieName && (!c.HttpOnly || !c.Secure || c.Path != challengeCookiePath || c.MaxAge <= 0) {
			t.Errorf("challenge cookie = %+v", c)
		}
	}
	// The challenge isn't a session.
	wantError(t, b.do(http.MethodGet, "/api/v1/auth/me", nil), http.StatusUnauthorized, httpx.CodeUnauthorized)
	wantError(t, b.do(http.MethodPost, "/api/v1/auth/login/code", map[string]string{"code": codeAt(secret, 5)}),
		http.StatusBadRequest, codeInvalidCode)

	rec = b.do(http.MethodPost, "/api/v1/auth/login/code", map[string]string{"code": codeAt(secret, 0)})
	if rec.Code != http.StatusOK {
		t.Fatalf("code: status = %d, body %s", rec.Code, rec.Body)
	}
	sessionCookie(t, rec)
	if _, ok := b.cookies[challengeCookieName]; ok {
		t.Error("the challenge cookie was not cleared")
	}
	me := decode[map[string]any](t, b.do(http.MethodGet, "/api/v1/auth/me", nil))
	if me["two_factor_enabled"] != true {
		t.Errorf("me = %v", me)
	}
}

func testCodeNeedsAChallenge(t *testing.T, s *server) {
	b := s.browser()
	wantError(t, b.do(http.MethodPost, "/api/v1/auth/login/code", map[string]string{"code": "123456"}),
		http.StatusUnauthorized, codeChallengeExpired)
	b.cookies[challengeCookieName] = "k1.forged"
	wantError(t, b.do(http.MethodPost, "/api/v1/auth/login/code", map[string]string{"code": "123456"}),
		http.StatusUnauthorized, codeChallengeExpired)
}

func testCodeGuessesAreLimited(t *testing.T, s *server) {
	secret := s.enableTwoFactor(s.signUp("person@example.org"))
	b := s.browser()
	if rec := b.do(http.MethodPost, "/api/v1/auth/login", credentials("person@example.org")); rec.Code != http.StatusAccepted {
		t.Fatalf("login: status = %d", rec.Code)
	}
	// The setup above spent one of the account's attempts.
	for range codeBurst - 1 {
		wantError(t, b.do(http.MethodPost, "/api/v1/auth/login/code", map[string]string{"code": codeAt(secret, 5)}),
			http.StatusBadRequest, codeInvalidCode)
	}
	// From anywhere, the account's limit holds, even for the right code.
	b.ip = "192.0.2.99"
	wantError(t, b.do(http.MethodPost, "/api/v1/auth/login/code", map[string]string{"code": codeAt(secret, 0)}),
		http.StatusTooManyRequests, httpx.CodeRateLimited)
}

func testGoogleSignInAsksForCode(t *testing.T, s *server) {
	s.google.identity = googleID("sub-1", "person@example.org")
	b := s.browser()
	wantRedirect(t, callback(b, startFlow(t, b)), "/")
	secret := s.enableTwoFactor(b)

	c := s.browser()
	rec := callback(c, startFlow(t, c))
	wantRedirect(t, rec, "/sign-in?step=code")
	if _, ok := c.cookies[httpx.SessionCookieName]; ok {
		t.Fatal("a session cookie came before the code")
	}
	if rec := c.do(http.MethodPost, "/api/v1/auth/login/code", map[string]string{"code": codeAt(secret, 0)}); rec.Code != http.StatusOK {
		t.Errorf("code: status = %d, body %s", rec.Code, rec.Body)
	}
}

func testAdminResetsTwoFactor(t *testing.T, s *server) {
	boss := s.signUp("boss@example.org")
	person := s.signUp("person@example.org")
	s.enableTwoFactor(person)
	users := decode[[]map[string]any](t, boss.do(http.MethodGet, "/api/v1/admin/users", nil))
	var bossID, personID string
	for _, u := range users {
		if u["email"] == "person@example.org" {
			personID = u["id"].(string)
			if u["two_factor_enabled"] != true {
				t.Errorf("user list = %v", u)
			}
		} else {
			bossID = u["id"].(string)
		}
	}
	wantError(t, person.do(http.MethodDelete, "/api/v1/admin/users/"+bossID+"/two-factor", nil), http.StatusForbidden, httpx.CodeForbidden)
	wantError(t, boss.do(http.MethodDelete, "/api/v1/admin/users/"+bossID+"/two-factor", nil), http.StatusBadRequest, codeOwnAccount)
	if rec := boss.do(http.MethodDelete, "/api/v1/admin/users/"+personID+"/two-factor", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("reset: status = %d, body %s", rec.Code, rec.Body)
	}
	if rec := s.browser().do(http.MethodPost, "/api/v1/auth/login", credentials("person@example.org")); rec.Code != http.StatusOK {
		t.Errorf("login after reset: status = %d", rec.Code)
	}
}
