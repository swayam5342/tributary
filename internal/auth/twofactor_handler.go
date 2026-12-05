package auth

import (
	"errors"
	"net/http"
	"time"

	"github.com/oapi-codegen/runtime/types"

	"github.com/swayam5342/tributary/internal/httpx"
	"github.com/swayam5342/tributary/internal/httpx/apigen"
)

const (
	// challengeCookieName carries a sign-in that's waiting for its code. Its path
	// covers the code route and the Google callback that sets it.
	challengeCookieName = "dextro_challenge"
	challengeCookiePath = "/api/v1/auth"

	// Guesses at a six-digit code are limited per account, wherever they come
	// from. Three codes are valid at a time, so this is about 1 in 1,000 a day.
	codeBurst       = 5
	codeEveryByUser = 5 * time.Minute
)

// CompleteSignIn implements apigen.ServerInterface.
func (h *Handler) CompleteSignIn(w http.ResponseWriter, r *http.Request) {
	var body apigen.TwoFactorCode
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	if !h.loginByIP.Allow(ipKey(r)) {
		writeRateLimited(w, r, loginEveryByIP)
		return
	}
	cookie, err := r.Cookie(challengeCookieName)
	if err != nil {
		h.fail(w, r, ErrChallengeExpired)
		return
	}
	userID, err := h.service.ChallengeUser(cookie.Value)
	if err != nil {
		clearCookie(w, challengeCookieName, challengeCookiePath)
		h.fail(w, r, err)
		return
	}
	if !h.codesByUser.Allow(userID.String()) {
		writeRateLimited(w, r, codeEveryByUser)
		return
	}
	issued, err := h.service.CompleteSignIn(r.Context(), cookie.Value, body.Code, clientFrom(r))
	if err != nil {
		if errors.Is(err, ErrChallengeExpired) {
			clearCookie(w, challengeCookieName, challengeCookiePath)
		}
		h.fail(w, r, err)
		return
	}
	clearCookie(w, challengeCookieName, challengeCookiePath)
	setSessionCookie(w, issued)
	httpx.WriteJSON(w, http.StatusOK, toAPIUser(issued.User))
}

// StartTwoFactor implements apigen.ServerInterface.
func (h *Handler) StartTwoFactor(w http.ResponseWriter, r *http.Request) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	setup, err := h.service.StartTwoFactor(r.Context(), principal.UserID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, apigen.TwoFactorSetup{Secret: setup.Secret, Uri: setup.URI})
}

// EnableTwoFactor implements apigen.ServerInterface.
func (h *Handler) EnableTwoFactor(w http.ResponseWriter, r *http.Request) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	if !h.codesByUser.Allow(principal.UserID.String()) {
		writeRateLimited(w, r, codeEveryByUser)
		return
	}
	var body apigen.TwoFactorCode
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	codes, err := h.service.EnableTwoFactor(r.Context(), principal, body.Code, clientFrom(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, apigen.RecoveryCodes{Codes: codes})
}

// DisableTwoFactor implements apigen.ServerInterface.
func (h *Handler) DisableTwoFactor(w http.ResponseWriter, r *http.Request) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	// A stolen session mustn't become a way to guess the password or the code.
	if !h.codesByUser.Allow(principal.UserID.String()) {
		writeRateLimited(w, r, codeEveryByUser)
		return
	}
	var body apigen.DisableTwoFactor
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	password := ""
	if body.Password != nil {
		password = *body.Password
	}
	if err := h.service.DisableTwoFactor(r.Context(), principal, password, body.Code, clientFrom(r)); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ResetUserTwoFactor implements apigen.ServerInterface. It sits under
// /api/v1/admin, so requireAdmin has run.
func (h *Handler) ResetUserTwoFactor(w http.ResponseWriter, r *http.Request, id types.UUID) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	if err := h.service.ResetTwoFactor(r.Context(), principal.UserID, id, clientFrom(r)); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func setChallengeCookie(w http.ResponseWriter, challenge string) {
	http.SetCookie(w, &http.Cookie{
		Name:     challengeCookieName,
		Value:    challenge,
		Path:     challengeCookiePath,
		MaxAge:   int(challengeLifetime.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}
