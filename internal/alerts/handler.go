package alerts

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/oapi-codegen/runtime/types"

	"github.com/swayam5342/tributary/internal/httpx"
	"github.com/swayam5342/tributary/internal/httpx/apigen"
)

// Error codes the alerts API adds to the shared ones. Clients may depend on these.
const (
	codeInvalidAlert   = "invalid_alert"
	codeAddressBlocked = "alert_address_blocked"
	codeNoAlerts       = "no_alerts"
	codeAlertFailed    = "alert_failed"
	codeInvalidPush    = "invalid_push"
	codePushRefused    = "push_service_refused"
	codeTooManyDevices = "too_many_devices"
	codeDeviceGone     = "push_device_gone"
)

// A test makes the server send a request, so it's limited like other actions that reach out.
const (
	testEvery = 10 * time.Second
	testBurst = 3
)

// Handler serves the alert routes. They're session only: none is in keyRoutes.
type Handler struct {
	service *Service
	logger  *slog.Logger
	tests   *httpx.RateLimiter
}

// NewHandler returns a Handler for service.
func NewHandler(service *Service, logger *slog.Logger) *Handler {
	return &Handler{service: service, logger: logger, tests: httpx.NewRateLimiter(testEvery, testBurst)}
}

// GetAlerts implements apigen.ServerInterface.
func (h *Handler) GetAlerts(w http.ResponseWriter, r *http.Request) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	settings, err := h.service.Get(r.Context(), principal.UserID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toAPI(settings))
}

// SetAlerts implements apigen.ServerInterface.
func (h *Handler) SetAlerts(w http.ResponseWriter, r *http.Request) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	var body apigen.AlertInput
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	settings, err := h.service.Set(r.Context(), principal.UserID, Kind(body.Kind), body.Url, httpx.ClientIP(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toAPI(settings))
}

// DeleteAlerts implements apigen.ServerInterface.
func (h *Handler) DeleteAlerts(w http.ResponseWriter, r *http.Request) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	if err := h.service.Remove(r.Context(), principal.UserID, httpx.ClientIP(r.Context())); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// TestAlerts implements apigen.ServerInterface.
func (h *Handler) TestAlerts(w http.ResponseWriter, r *http.Request) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	if !h.tests.Allow(principal.UserID.String()) {
		w.Header().Set("Retry-After", strconv.Itoa(int(testEvery.Seconds())))
		httpx.WriteError(w, r, http.StatusTooManyRequests, httpx.CodeRateLimited, "Too many tests. Try again in a moment.")
		return
	}
	if err := h.service.Test(r.Context(), principal.UserID); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetPushDevices implements apigen.ServerInterface.
func (h *Handler) GetPushDevices(w http.ResponseWriter, r *http.Request) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	devices, err := h.service.Devices(r.Context(), principal.UserID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	body := apigen.PushDevices{PublicKey: h.service.PushPublicKey(), Devices: make([]apigen.PushDevice, 0, len(devices))}
	for _, d := range devices {
		body.Devices = append(body.Devices, toDevice(d))
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}

// AddPushDevice implements apigen.ServerInterface.
func (h *Handler) AddPushDevice(w http.ResponseWriter, r *http.Request) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	var body apigen.PushSubscription
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	sub := Subscription{Endpoint: body.Endpoint, P256dh: body.Keys.P256dh, Auth: body.Keys.Auth}
	device, err := h.service.AddDevice(r.Context(), principal.UserID, sub, r.UserAgent(), httpx.ClientIP(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, toDevice(device))
}

// RemovePushDevice implements apigen.ServerInterface.
func (h *Handler) RemovePushDevice(w http.ResponseWriter, r *http.Request, id types.UUID) {
	principal, _ := httpx.PrincipalFrom(r.Context())
	if err := h.service.RemoveDevice(r.Context(), principal.UserID, id, httpx.ClientIP(r.Context())); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func toDevice(d Device) apigen.PushDevice {
	return apigen.PushDevice{Id: d.ID, Host: d.Host, UserAgent: d.UserAgent, CreatedAt: d.CreatedAt}
}

// fail sends the response for a service error. A failed send says only what the
// service answered: the address is a secret, and the reason can name internal hosts.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	var sendErr *SendError
	switch {
	case errors.Is(err, ErrInvalidKind), errors.Is(err, ErrInvalidAddress):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidAlert,
			"Choose ntfy, Discord, Telegram or JSON, and an https:// address. Telegram needs a bot token and a chat ID.")
	case errors.Is(err, ErrBlockedAddress):
		httpx.WriteError(w, r, http.StatusBadRequest, codeAddressBlocked,
			"That address is on this server's own network. The admin can allow it with DEXTRO_ALERT_ALLOWED_HOSTS.")
	case errors.Is(err, ErrNoAlerts):
		httpx.WriteError(w, r, http.StatusConflict, codeNoAlerts, "Save where alerts go, or turn on notifications on a device, first.")
	case errors.Is(err, ErrInvalidPush):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidPush,
			"This browser's notification details couldn't be read. Try turning notifications on again.")
	case errors.Is(err, ErrPushRefused):
		httpx.WriteError(w, r, http.StatusBadRequest, codePushRefused,
			"This browser uses a push service Tributary doesn't send to.")
	case errors.Is(err, ErrTooManyDevices):
		httpx.WriteError(w, r, http.StatusConflict, codeTooManyDevices,
			"You have 20 devices getting notifications. Remove one first.")
	case errors.Is(err, ErrDeviceNotFound):
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "Not found.")
	case errors.Is(err, errDeviceGone):
		httpx.WriteError(w, r, http.StatusConflict, codeDeviceGone,
			"This device's notifications had expired, so it was removed. Turn them on again.")
	case errors.As(err, &sendErr):
		h.logger.WarnContext(r.Context(), "test alert failed",
			"request_id", httpx.RequestID(r.Context()), "error", err)
		message := "The service couldn't be reached."
		if sendErr.Status > 0 {
			message = "The service answered " + strconv.Itoa(sendErr.Status) + ". Check the address."
		}
		httpx.WriteError(w, r, http.StatusBadGateway, codeAlertFailed, message)
	default:
		h.logger.ErrorContext(r.Context(), "alerts request failed",
			"request_id", httpx.RequestID(r.Context()), "error", err)
		httpx.WriteError(w, r, http.StatusInternalServerError, httpx.CodeInternal, "Something went wrong.")
	}
}

func toAPI(s Settings) apigen.AlertSettings {
	body := apigen.AlertSettings{Configured: s.Configured}
	if s.Configured {
		kind := apigen.AlertKind(s.Kind)
		host := s.Host
		body.Kind, body.Host = &kind, &host
	}
	return body
}
