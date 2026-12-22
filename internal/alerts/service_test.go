package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/swayam5342/tributary/internal/db"
	"github.com/swayam5342/tributary/internal/db/dbgen"
	"github.com/swayam5342/tributary/internal/db/dbtest"
	"github.com/swayam5342/tributary/internal/httpx"
	"github.com/swayam5342/tributary/internal/httpx/apigen"
	"github.com/swayam5342/tributary/internal/secrets"
)

const testOrigin = "https://app.example.org"

type fixture struct {
	ctx     context.Context
	keyring *secrets.Keyring
	pool    *pgxpool.Pool
	service *Service
}

// TestAlerts shares one Postgres between its subtests, emptying it each time.
func TestAlerts(t *testing.T) {
	pool := dbtest.Start(t)
	ctx := context.Background()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	keyring, err := secrets.NewKeyring(map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)}, "k1")
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	tests := []struct {
		name string
		run  func(*testing.T, *fixture)
	}{
		{"the address is saved sealed", testSetAndGet},
		{"people only see and get their own alerts", testAlertsAreScoped},
		{"a condition is announced once until it clears", testAnnouncedOnce},
		{"a nearly full account is announced", testNearlyFull},
		{"file problems are grouped by account", testProblemsGrouped},
		{"a key expiring within a week is announced", testExpiringKey},
		{"a failed send is tried again", testFailedSendRetried},
		{"removing stops alerts", testRemoveStops},
		{"devices are sealed, scoped and capped", testDevices},
		{"a device alone gets alerts", testDeviceAlerts},
		{"a device its service has forgotten is removed", testGoneDevice},
		{"a failing device is tried again", testFailingDevice},
		{"the push key is made once and kept", testPushKeyIsKept},
		{"handlers", testHandlers},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := pool.Exec(ctx, `TRUNCATE users, settings, audit_events CASCADE`); err != nil {
				t.Fatalf("reset database: %v", err)
			}
			tt.run(t, &fixture{ctx: ctx, pool: pool, keyring: keyring, service: NewService(NewStore(pool), keyring, pushSender(), testPushKey(t))})
		})
	}
}

func (f *fixture) user(t *testing.T, email string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO users (email) VALUES ($1) RETURNING id`, email).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return id
}

// account links a Drive account as the quota sync last saw it.
func (f *fixture) account(t *testing.T, userID uuid.UUID, email string, ok bool, used, limit int64) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := f.pool.Exec(f.ctx, `INSERT INTO storage_connections (id, user_id, provider, name, settings, secret_key_id, secret_ciphertext, check_ok, used_bytes, limit_bytes)
		VALUES ($1, $2, 'google_drive', $3, jsonb_build_object('email', $3::text), 'k1', '\x00', $4, $5, $6)`, id, userID, email, ok, used, limit)
	if err != nil {
		t.Fatalf("insert account: %v", err)
	}
	return id
}

func (f *fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(f.ctx, sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

// listen saves a JSON stand-in as userID's alert address.
func (f *fixture) listen(t *testing.T, userID uuid.UUID, status int) *received {
	t.Helper()
	srv, got := service(t, status)
	if _, err := f.service.Set(f.ctx, userID, KindJSON, srv.URL+"/secret-topic", "203.0.113.1"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	return got
}

// run sends alerts and fails the test if any send failed.
func (f *fixture) run(t *testing.T) int {
	t.Helper()
	run, err := f.service.SendAlerts(f.ctx)
	if err != nil || len(run.Failures) > 0 {
		t.Fatalf("SendAlerts: %v %v", err, run.Failures)
	}
	return run.Sent
}

type sent struct{ Event, Title, Message string }

func messages(t *testing.T, got *received) []sent {
	t.Helper()
	var out []sent
	for _, c := range got.all() {
		var m sent
		if err := json.Unmarshal(c.body, &m); err != nil {
			t.Fatalf("decode %s: %v", c.body, err)
		}
		out = append(out, m)
	}
	return out
}

func testSetAndGet(t *testing.T, f *fixture) {
	user := f.user(t, "a@example.org")
	srv, _ := service(t, http.StatusOK)
	saved, err := f.service.Set(f.ctx, user, KindNtfy, srv.URL+"/secret-topic", "203.0.113.1")
	if err != nil {
		t.Fatalf("Set: %v", err)
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	if got, err := f.service.Get(f.ctx, user); err != nil || got != saved || got != (Settings{Configured: true, Kind: KindNtfy, Host: host}) {
		t.Errorf("Get = %+v %v, Set gave %+v", got, err, saved)
	}
	var stored []byte
	if err := f.pool.QueryRow(f.ctx, `SELECT url_ciphertext FROM alert_targets WHERE user_id = $1`, user).Scan(&stored); err != nil {
		t.Fatalf("read target: %v", err)
	}
	if bytes.Contains(stored, []byte("secret-topic")) {
		t.Error("the address is stored in the clear")
	}
	var metadata string
	if err := f.pool.QueryRow(f.ctx, `SELECT metadata::text FROM audit_events WHERE action = 'alerts.changed' AND actor_id = $1`, user).Scan(&metadata); err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if strings.Contains(metadata, "secret-topic") || !strings.Contains(metadata, host) {
		t.Errorf("audit metadata = %s", metadata)
	}
	if _, err := f.service.Set(f.ctx, user, "email", srv.URL, ""); !errors.Is(err, ErrInvalidKind) {
		t.Errorf("Set with a bad kind = %v", err)
	}
	if _, err := f.service.Set(f.ctx, user, KindTelegram, srv.URL+"/bot1:x/sendMessage", ""); !errors.Is(err, ErrInvalidAddress) {
		t.Errorf("Set for Telegram with no chat = %v", err)
	}
	if got, err := f.service.Set(f.ctx, user, KindTelegram, srv.URL+"/bot1:x/sendMessage?chat_id=42", ""); err != nil || got.Host != host {
		t.Errorf("Set for Telegram = %+v %v", got, err)
	}
}

func testAlertsAreScoped(t *testing.T, f *fixture) {
	alice, bob := f.user(t, "alice@example.org"), f.user(t, "bob@example.org")
	got := f.listen(t, alice, http.StatusOK)
	f.account(t, bob, "bob@gmail.com", false, 0, 0)
	if settings, err := f.service.Get(f.ctx, bob); err != nil || settings.Configured {
		t.Errorf("bob's settings = %+v %v", settings, err)
	}
	if err := f.service.Remove(f.ctx, bob, ""); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if settings, _ := f.service.Get(f.ctx, alice); !settings.Configured {
		t.Error("bob removed alice's alerts")
	}
	if n := f.run(t); n != 0 || len(got.all()) != 0 {
		t.Errorf("alice was told about bob's account: sent %d", n)
	}
	if err := f.service.Test(f.ctx, bob); !errors.Is(err, ErrNoAlerts) {
		t.Errorf("Test for bob = %v, want ErrNoAlerts", err)
	}
}

func testAnnouncedOnce(t *testing.T, f *fixture) {
	user := f.user(t, "a@example.org")
	got := f.listen(t, user, http.StatusOK)
	account := f.account(t, user, "work@gmail.com", false, 0, 0)
	if n := f.run(t); n != 1 {
		t.Fatalf("first run sent %d, want 1", n)
	}
	m := messages(t, got)[0]
	if m.Event != "account_unreachable" || !strings.Contains(m.Message, "work@gmail.com") {
		t.Errorf("message = %+v", m)
	}
	if n := f.run(t); n != 0 {
		t.Errorf("second run sent %d, want 0", n)
	}
	f.exec(t, `UPDATE storage_connections SET check_ok = true WHERE id = $1`, account)
	if n := f.run(t); n != 0 {
		t.Errorf("run after it came back sent %d", n)
	}
	f.exec(t, `UPDATE storage_connections SET check_ok = false WHERE id = $1`, account)
	if n := f.run(t); n != 1 {
		t.Errorf("run after it broke again sent %d, want 1", n)
	}
	// Two quota syncs between runs, one working and one not, still announce it again.
	queries := dbgen.New(f.pool)
	for _, ok := range []bool{true, false} {
		if err := queries.RecordConnectionCheck(f.ctx, dbgen.RecordConnectionCheckParams{ID: account, CheckOk: ok}); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.run(t); n != 1 {
		t.Errorf("run after a recovery it didn't see sent %d, want 1", n)
	}
}

func testNearlyFull(t *testing.T, f *fixture) {
	user := f.user(t, "a@example.org")
	got := f.listen(t, user, http.StatusOK)
	full := f.account(t, user, "full@gmail.com", true, 95, 100)
	f.account(t, user, "half@gmail.com", true, 50, 100)
	draining := f.account(t, user, "leaving@gmail.com", true, 99, 100)
	f.exec(t, `UPDATE storage_connections SET draining = true WHERE id = $1`, draining)
	if n := f.run(t); n != 1 {
		t.Fatalf("sent %d, want 1", n)
	}
	m := messages(t, got)[0]
	if m.Event != "account_nearly_full" || m.Message != "full@gmail.com is 95% full, with 95 B of 100 B used." {
		t.Errorf("message = %+v", m)
	}
	f.exec(t, `UPDATE storage_connections SET used_bytes = 10 WHERE id = $1`, full)
	f.run(t)
	f.exec(t, `UPDATE storage_connections SET used_bytes = 92 WHERE id = $1`, full)
	if n := f.run(t); n != 1 {
		t.Errorf("filling up again sent %d, want 1", n)
	}
}

func testProblemsGrouped(t *testing.T, f *fixture) {
	user := f.user(t, "a@example.org")
	got := f.listen(t, user, http.StatusOK)
	first := f.account(t, user, "first@gmail.com", true, 0, 100)
	second := f.account(t, user, "second@gmail.com", true, 0, 100)
	for i, p := range []struct {
		account uuid.UUID
		name    string
		kind    string
	}{
		{first, "a.txt", "missing"}, {first, "b.txt", "changed"}, {first, "c.txt", "missing"},
		{first, "d.txt", "changed"}, {first, "e.txt", "missing"}, {second, "f.txt", "damaged"},
	} {
		f.exec(t, `INSERT INTO file_problems (user_id, connection_id, name, size, kind, found_at)
			VALUES ($1, $2, $3, 1, $4, now() - make_interval(mins => 10 - $5::int))`, user, p.account, p.name, p.kind, i)
	}
	if n := f.run(t); n != 2 {
		t.Fatalf("sent %d, want one per account", n)
	}
	ms := messages(t, got)
	if want := "In first@gmail.com: 3 missing, 2 changed (a.txt, b.txt, c.txt and 2 more). See them on the Storage page."; ms[0].Message != want {
		t.Errorf("first = %q", ms[0].Message)
	}
	if want := "In second@gmail.com: 1 damaged (f.txt). See them on the Storage page."; ms[1].Message != want {
		t.Errorf("second = %q", ms[1].Message)
	}
	if n := f.run(t); n != 0 {
		t.Errorf("problems were announced twice: %d", n)
	}
}

func testExpiringKey(t *testing.T, f *fixture) {
	user := f.user(t, "a@example.org")
	got := f.listen(t, user, http.StatusOK)
	for name, expires := range map[string]string{"Soon": "3 days", "Later": "30 days", "Gone": "-1 day"} {
		f.exec(t, `INSERT INTO api_keys (user_id, name, token_hash, prefix, scopes, expires_at)
			VALUES ($1, $2, decode(md5($2), 'hex'), 'dxt_x', '{files:read}', now() + $3::interval)`, user, name, expires)
	}
	if n := f.run(t); n != 1 {
		t.Fatalf("sent %d, want 1", n)
	}
	if m := messages(t, got)[0]; m.Event != "api_key_expiring" || !strings.Contains(m.Message, `"Soon"`) {
		t.Errorf("message = %+v", m)
	}
	if n := f.run(t); n != 0 {
		t.Errorf("the key was announced twice: %d", n)
	}
}

func testFailedSendRetried(t *testing.T, f *fixture) {
	user := f.user(t, "a@example.org")
	f.listen(t, user, http.StatusInternalServerError)
	f.account(t, user, "work@gmail.com", false, 0, 0)
	run, err := f.service.SendAlerts(f.ctx)
	if err != nil || run.Sent != 0 || len(run.Failures) != 1 {
		t.Fatalf("SendAlerts = %+v %v, want one failure", run, err)
	}
	if strings.Contains(run.Failures[0].Error(), "secret-topic") {
		t.Errorf("failure repeats the address: %v", run.Failures[0])
	}
	got := f.listen(t, user, http.StatusOK)
	if n := f.run(t); n != 1 || len(got.all()) != 1 {
		t.Errorf("retry sent %d, want 1", n)
	}
}

func testRemoveStops(t *testing.T, f *fixture) {
	user := f.user(t, "a@example.org")
	got := f.listen(t, user, http.StatusOK)
	f.account(t, user, "work@gmail.com", false, 0, 0)
	if err := f.service.Remove(f.ctx, user, ""); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if err := f.service.Remove(f.ctx, user, ""); err != nil {
		t.Fatalf("second Remove: %v", err)
	}
	if n := f.run(t); n != 0 || len(got.all()) != 0 {
		t.Errorf("sent %d after removing", n)
	}
	var removed int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM audit_events WHERE action = 'alerts.removed'`).Scan(&removed); err != nil || removed != 1 {
		t.Errorf("removals audited = %d %v, want 1", removed, err)
	}
}

// sessions signs requests in by treating the cookie as the user's ID.
type sessions struct{}

func (sessions) ResolveSession(_ context.Context, token string) (httpx.Principal, error) {
	id, err := uuid.Parse(token)
	if err != nil {
		return httpx.Principal{}, httpx.ErrNoSession
	}
	return httpx.Principal{UserID: id, SessionID: id}, nil
}

func testHandlers(t *testing.T, f *fixture) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(httpx.Deps{
		Logger:       logger,
		DB:           f.pool,
		PublicOrigin: testOrigin,
		Sessions:     sessions{},
		Auth:         apigen.Unimplemented{},
		Admin:        apigen.Unimplemented{},
		Storage:      apigen.Unimplemented{},
		Files:        apigen.Unimplemented{},
		Alerts:       NewHandler(f.service, logger),
	})
	call := func(user uuid.UUID, method, target string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var reader io.Reader
		if body != nil {
			encoded, _ := json.Marshal(body)
			reader = bytes.NewReader(encoded)
		}
		req := httptest.NewRequest(method, target, reader)
		req.Header.Set("Origin", testOrigin)
		req.AddCookie(&http.Cookie{Name: httpx.SessionCookieName, Value: user.String()})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	expect := func(rec *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if rec.Code != status || !strings.Contains(rec.Body.String(), code) {
			t.Errorf("got %d %s, want %d %s", rec.Code, rec.Body, status, code)
		}
	}
	alice, bob := f.user(t, "alice@example.org"), f.user(t, "bob@example.org")

	expect(call(alice, http.MethodPost, "/api/v1/alerts/test", nil), http.StatusConflict, "no_alerts")
	expect(call(alice, http.MethodPut, "/api/v1/alerts", map[string]string{"kind": "json", "url": "https://10.0.0.5/hook"}), http.StatusBadRequest, "alert_address_blocked")
	expect(call(alice, http.MethodPut, "/api/v1/alerts", map[string]string{"kind": "email", "url": "https://ntfy.sh/x"}), http.StatusBadRequest, "invalid_alert")

	failing, _ := service(t, http.StatusNotFound)
	expect(call(alice, http.MethodPut, "/api/v1/alerts", map[string]string{"kind": "json", "url": failing.URL + "/secret-topic"}), http.StatusOK, `"configured":true`)
	rec := call(alice, http.MethodPost, "/api/v1/alerts/test", nil)
	expect(rec, http.StatusBadGateway, "alert_failed")
	if strings.Contains(rec.Body.String(), "secret-topic") {
		t.Errorf("the failure repeats the address: %s", rec.Body)
	}

	working, got := service(t, http.StatusOK)
	rec = call(alice, http.MethodPut, "/api/v1/alerts", map[string]string{"kind": "json", "url": working.URL + "/secret-topic"})
	if strings.Contains(rec.Body.String(), "secret-topic") {
		t.Errorf("the response repeats the address: %s", rec.Body)
	}
	expect(call(alice, http.MethodGet, "/api/v1/alerts", nil), http.StatusOK, `"kind":"json"`)
	expect(call(bob, http.MethodGet, "/api/v1/alerts", nil), http.StatusOK, `"configured":false`)
	expect(call(alice, http.MethodPost, "/api/v1/alerts/test", nil), http.StatusNoContent, "")
	if len(got.all()) != 1 {
		t.Errorf("test alerts received = %d, want 1", len(got.all()))
	}
	// Three tests a burst, and alice has used two.
	call(alice, http.MethodPost, "/api/v1/alerts/test", nil)
	expect(call(alice, http.MethodPost, "/api/v1/alerts/test", nil), http.StatusTooManyRequests, "rate_limited")

	expect(call(alice, http.MethodDelete, "/api/v1/alerts", nil), http.StatusNoContent, "")
	expect(call(alice, http.MethodGet, "/api/v1/alerts", nil), http.StatusOK, `"configured":false`)

	// Devices.
	b := newBrowser(t)
	pushes, _ := service(t, http.StatusCreated)
	sub := b.subscription(pushes.URL + "/push/secret-device")
	body := map[string]any{"endpoint": sub.Endpoint, "keys": map[string]string{"p256dh": sub.P256dh, "auth": sub.Auth}}
	rec = call(alice, http.MethodPost, "/api/v1/alerts/push", body)
	expect(rec, http.StatusCreated, `"host"`)
	if strings.Contains(rec.Body.String(), "secret-device") {
		t.Errorf("the response repeats the push address: %s", rec.Body)
	}
	device := decodeDevice(t, rec)
	expect(call(alice, http.MethodGet, "/api/v1/alerts/push", nil), http.StatusOK, device.Id.String())
	expect(call(alice, http.MethodGet, "/api/v1/alerts/push", nil), http.StatusOK, `"public_key":"B`)
	expect(call(bob, http.MethodGet, "/api/v1/alerts/push", nil), http.StatusOK, `"devices":[]`)
	expect(call(bob, http.MethodDelete, "/api/v1/alerts/push/"+device.Id.String(), nil), http.StatusNotFound, "not_found")
	body["endpoint"] = "https://10.0.0.5/push"
	expect(call(alice, http.MethodPost, "/api/v1/alerts/push", body), http.StatusBadRequest, "push_service_refused")
	body["endpoint"], body["keys"] = sub.Endpoint, map[string]string{"p256dh": "bad", "auth": sub.Auth}
	expect(call(alice, http.MethodPost, "/api/v1/alerts/push", body), http.StatusBadRequest, "invalid_push")
	expect(call(alice, http.MethodDelete, "/api/v1/alerts/push/"+device.Id.String(), nil), http.StatusNoContent, "")
	expect(call(alice, http.MethodGet, "/api/v1/alerts/push", nil), http.StatusOK, `"devices":[]`)
}

func decodeDevice(t *testing.T, rec *httptest.ResponseRecorder) apigen.PushDevice {
	t.Helper()
	var d apigen.PushDevice
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return d
}

// device signs a stand-in browser up for userID's alerts, at a push service answering status.
func (f *fixture) device(t *testing.T, userID uuid.UUID, status int) (browser, *received, Device) {
	t.Helper()
	b := newBrowser(t)
	srv, got := service(t, status)
	d, err := f.service.AddDevice(f.ctx, userID, b.subscription(srv.URL+"/push/secret-device"), "Mozilla/5.0 (Linux; Android 15) Chrome/140", "203.0.113.1")
	if err != nil {
		t.Fatalf("AddDevice: %v", err)
	}
	return b, got, d
}

func (f *fixture) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, sql, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", sql, err)
	}
	return n
}

func testDevices(t *testing.T, f *fixture) {
	alice, bob := f.user(t, "alice@example.org"), f.user(t, "bob@example.org")
	b, _, d := f.device(t, alice, http.StatusCreated)
	if d.Host == "" || !strings.HasPrefix(d.UserAgent, "Mozilla/5.0") {
		t.Errorf("device = %+v", d)
	}
	var sealed []byte
	if err := f.pool.QueryRow(f.ctx, `SELECT sealed_ciphertext FROM push_devices WHERE id = $1`, d.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("secret-device")) {
		t.Error("the push address is stored in the clear")
	}
	if devices, _ := f.service.Devices(f.ctx, bob); len(devices) != 0 {
		t.Errorf("bob sees %d devices", len(devices))
	}
	if err := f.service.RemoveDevice(f.ctx, bob, d.ID, ""); !errors.Is(err, ErrDeviceNotFound) {
		t.Errorf("bob removing alice's device = %v", err)
	}
	// The same browser signing up again is the same device.
	srv, _ := service(t, http.StatusCreated)
	sub := b.subscription(srv.URL + "/push/again")
	first, _ := f.service.AddDevice(f.ctx, alice, sub, "", "")
	again, err := f.service.AddDevice(f.ctx, alice, sub, "", "")
	if err != nil || again.ID != first.ID {
		t.Errorf("signing up again = %+v %v, first %+v", again, err, first)
	}
	for i := len("xx"); i < maxDevices; i++ {
		if _, err := f.service.AddDevice(f.ctx, alice, b.subscription(srv.URL+"/push/"+strings.Repeat("d", i)), "", ""); err != nil {
			t.Fatalf("device %d: %v", i, err)
		}
	}
	if _, err := f.service.AddDevice(f.ctx, alice, b.subscription(srv.URL+"/push/one-too-many"), "", ""); !errors.Is(err, ErrTooManyDevices) {
		t.Errorf("device past the cap = %v", err)
	}
	if _, err := f.service.AddDevice(f.ctx, alice, sub, "", ""); err != nil {
		t.Errorf("a known device at the cap = %v", err)
	}
	if err := f.service.RemoveDevice(f.ctx, alice, d.ID, ""); err != nil {
		t.Fatalf("RemoveDevice: %v", err)
	}
	if n := f.count(t, `SELECT count(*) FROM audit_events WHERE action = 'alerts.device_removed'`); n != 1 {
		t.Errorf("removals audited = %d", n)
	}
	if n := f.count(t, `SELECT count(*) FROM audit_events WHERE action = 'alerts.device_added' AND metadata::text LIKE '%secret%'`); n != 0 {
		t.Error("the audit log holds a push address")
	}
}

func testDeviceAlerts(t *testing.T, f *fixture) {
	user := f.user(t, "a@example.org")
	b, got, _ := f.device(t, user, http.StatusCreated)
	f.account(t, user, "work@gmail.com", false, 0, 0)
	if n := f.run(t); n != 1 {
		t.Fatalf("sent %d, want 1", n)
	}
	var payload map[string]string
	if err := json.Unmarshal(b.open(t, got.all()[0].body), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["event"] != "account_unreachable" || payload["url"] != "/storage" || !strings.Contains(payload["body"], "work@gmail.com") {
		t.Errorf("payload = %v", payload)
	}
	if n := f.run(t); n != 0 {
		t.Errorf("sent again: %d", n)
	}
	if err := f.service.Test(f.ctx, user); err != nil || len(got.all()) != 2 {
		t.Errorf("Test = %v, pushes = %d", err, len(got.all()))
	}
}

func testGoneDevice(t *testing.T, f *fixture) {
	user := f.user(t, "a@example.org")
	f.device(t, user, http.StatusGone)
	_, alive, _ := f.device(t, user, http.StatusCreated)
	f.account(t, user, "work@gmail.com", false, 0, 0)
	if n := f.run(t); n != 1 || len(alive.all()) != 1 {
		t.Fatalf("sent %d, live device got %d", n, len(alive.all()))
	}
	if n := f.count(t, `SELECT count(*) FROM push_devices WHERE user_id = $1`, user); n != 1 {
		t.Errorf("devices left = %d, want the live one", n)
	}
	f.exec(t, `DELETE FROM push_devices`)
	f.device(t, user, http.StatusGone)
	if err := f.service.Test(f.ctx, user); !errors.Is(err, errDeviceGone) {
		t.Errorf("Test with only a gone device = %v", err)
	}
}

func testFailingDevice(t *testing.T, f *fixture) {
	user := f.user(t, "a@example.org")
	got := f.listen(t, user, http.StatusOK)
	f.device(t, user, http.StatusInternalServerError)
	f.account(t, user, "work@gmail.com", false, 0, 0)
	run, err := f.service.SendAlerts(f.ctx)
	if err != nil || run.Sent != 0 || len(run.Failures) != 1 {
		t.Fatalf("run = %+v %v", run, err)
	}
	if strings.Contains(run.Failures[0].Error(), "secret") {
		t.Errorf("the failure names an address: %v", run.Failures[0])
	}
	// The address took it, but the alert waits until every service has.
	if len(got.all()) != 1 || f.count(t, `SELECT count(*) FROM storage_connections WHERE alerted_unreachable_at IS NOT NULL`) != 0 {
		t.Errorf("address got %d; marked anyway", len(got.all()))
	}
}

func testPushKeyIsKept(t *testing.T, f *fixture) {
	store := NewStore(f.pool)
	first, replaced, err := LoadPushKey(f.ctx, store, f.keyring, "https://files.example.org")
	if err != nil || replaced {
		t.Fatalf("LoadPushKey = %v, replaced %v", err, replaced)
	}
	again, _, err := LoadPushKey(f.ctx, store, f.keyring, "https://files.example.org")
	if err != nil || again.PublicKey() != first.PublicKey() {
		t.Errorf("the key changed: %v", err)
	}
	var stored string
	if err := f.pool.QueryRow(f.ctx, `SELECT value::text FROM settings WHERE key = 'push_vapid_key'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	other, err := secrets.NewKeyring(map[string][]byte{"k2": bytes.Repeat([]byte{8}, 32)}, "k2")
	if err != nil {
		t.Fatal(err)
	}
	f.device(t, f.user(t, "alice@example.org"), http.StatusCreated)
	lost, replaced, err := LoadPushKey(f.ctx, store, other, "https://files.example.org")
	if err != nil || !replaced || lost.PublicKey() == first.PublicKey() {
		t.Errorf("a key that can't be opened: %v, replaced %v", err, replaced)
	}
	// Subscriptions made with the old key can't work, so the devices go with it.
	var devices int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM push_devices`).Scan(&devices); err != nil || devices != 0 {
		t.Errorf("devices after a new key = %d, %v", devices, err)
	}
}
