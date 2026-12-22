package alerts

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func mustUnb64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := unb64(s)
	if err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return b
}

// TestEncryptPushMatchesRFC8291 checks the example in RFC 8291 appendix A, byte for byte.
func TestEncryptPushMatchesRFC8291(t *testing.T) {
	server, err := ecdh.P256().NewPrivateKey(mustUnb64(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	if got := b64(server.PublicKey().Bytes()); got != "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8" {
		t.Fatalf("server public key = %s", got)
	}
	browser, err := ecdh.P256().NewPublicKey(mustUnb64(t, "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := encryptPush([]byte("When I grow up, I want to be a watermelon"), browser,
		mustUnb64(t, "BTBZMqHH6r4Tts7J_aSIgg"), server, mustUnb64(t, "DGv6ra1nlYgDCS1FRnbzlw"))
	if err != nil {
		t.Fatal(err)
	}
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if got := b64(body); got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
}

// browser is a stand-in for a browser's PushManager: it has the keys a subscription
// carries and can open what's sent to it.
type browser struct {
	key  *ecdh.PrivateKey
	auth []byte
}

func newBrowser(t *testing.T) browser {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	return browser{key: key, auth: auth}
}

func (b browser) subscription(endpoint string) Subscription {
	return Subscription{Endpoint: endpoint, P256dh: b64(b.key.PublicKey().Bytes()), Auth: b64(b.auth)}
}

// open decrypts a push the way a browser does (RFC 8291 section 3.4, from the receiving side).
func (b browser) open(t *testing.T, body []byte) []byte {
	t.Helper()
	salt, idLen := body[:16], int(body[20])
	server, err := ecdh.P256().NewPublicKey(body[21 : 21+idLen])
	if err != nil {
		t.Fatalf("server key: %v", err)
	}
	shared, err := b.key.ECDH(server)
	if err != nil {
		t.Fatal(err)
	}
	info := "WebPush: info\x00" + string(b.key.PublicKey().Bytes()) + string(server.Bytes())
	ikm, _ := hkdf.Key(sha256.New, shared, b.auth, info, 32)
	prk, _ := hkdf.Extract(sha256.New, ikm, salt)
	cek, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[21+idLen:], nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if plain[len(plain)-1] != 0x02 {
		t.Fatalf("no last-record delimiter")
	}
	return plain[:len(plain)-1]
}

func testPushKey(t *testing.T) *PushKey {
	t.Helper()
	private, err := GeneratePushKey()
	if err != nil {
		t.Fatal(err)
	}
	return NewPushKey(private, "https://files.example.org")
}

// pushSender reaches stand-in push services on the loopback address.
func pushSender() *Sender {
	s := NewSender(nil, local)
	s.pushService = func(string) bool { return true }
	return s
}

func TestVAPIDIsSignedForThePushService(t *testing.T) {
	key := testPushKey(t)
	endpoint, _ := url.Parse("https://fcm.googleapis.com:443/fcm/send/abc")
	now := time.Unix(1_800_000_000, 0)
	header, err := vapid(key, endpoint, now)
	if err != nil {
		t.Fatal(err)
	}
	token, public, ok := strings.Cut(strings.TrimPrefix(header, "vapid t="), ", k=")
	if !ok || public != key.PublicKey() {
		t.Fatalf("header = %s", header)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token = %s", token)
	}
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(mustUnb64(t, parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Aud != "https://fcm.googleapis.com:443" || claims.Exp != now.Add(vapidLifetime).Unix() || claims.Sub != "https://files.example.org" {
		t.Errorf("claims = %+v", claims)
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), mustUnb64(t, public))
	if err != nil {
		t.Fatal(err)
	}
	signature := mustUnb64(t, parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r, s := new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])
	if len(signature) != 64 || !ecdsa.Verify(pub, digest[:], r, s) {
		t.Error("the signature doesn't verify")
	}
	if NewPushKey(key.private, "http://127.0.0.1:3000").subject != "mailto:alerts@tributary.invalid" {
		t.Error("a plain http address was used as the subject")
	}
}

func TestPushKeyRoundTrips(t *testing.T) {
	key := testPushKey(t)
	der, err := marshalPushKey(key.private)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parsePushKey(der)
	if err != nil || !parsed.Equal(key.private) {
		t.Errorf("parsed = %v, %v", parsed, err)
	}
}

func TestCheckPushRefusesWhatItShould(t *testing.T) {
	b := newBrowser(t)
	s := NewSender(nil, nil)
	good := b.subscription("https://fcm.googleapis.com/fcm/send/abc")
	if _, err := s.checkPush(good); err != nil {
		t.Fatalf("a real push address was refused: %v", err)
	}
	for name, c := range map[string]struct {
		sub  Subscription
		want error
	}{
		"another server":     {b.subscription("https://evil.example.com/push"), ErrPushRefused},
		"a lookalike name":   {b.subscription("https://fcm.googleapis.com.evil.example/push"), ErrPushRefused},
		"an internal server": {b.subscription("https://10.0.0.5/push"), ErrPushRefused},
		"plain http":         {b.subscription("http://fcm.googleapis.com/fcm/send/abc"), ErrInvalidPush},
		"no address":         {b.subscription(""), ErrInvalidPush},
		"a bad key":          {Subscription{Endpoint: good.Endpoint, P256dh: b64([]byte("not a point")), Auth: good.Auth}, ErrInvalidPush},
		"a short secret":     {Subscription{Endpoint: good.Endpoint, P256dh: good.P256dh, Auth: b64([]byte("short"))}, ErrInvalidPush},
	} {
		if _, err := s.checkPush(c.sub); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	for _, host := range []string{"updates.push.services.mozilla.com", "web.push.apple.com", "api.push.apple.com", "wns2-par02p.notify.windows.com"} {
		if !knownPushService(host) {
			t.Errorf("%s isn't known", host)
		}
	}
}

func TestSendPush(t *testing.T) {
	key := testPushKey(t)
	b := newBrowser(t)
	m := Message{Event: "account_unreachable", Title: "An account can't be reached", Text: strings.Repeat("é", 1500)}
	t.Run("delivers what the browser can open", func(t *testing.T) {
		srv, got := service(t, http.StatusCreated)
		if err := pushSender().SendPush(context.Background(), key, b.subscription(srv.URL+"/push/secret-device"), m, "/storage"); err != nil {
			t.Fatalf("SendPush: %v", err)
		}
		c := got.all()[0]
		if c.path != "/push/secret-device" || c.contentType != "application/octet-stream" {
			t.Errorf("got %+v", c)
		}
		var payload map[string]string
		if err := json.Unmarshal(b.open(t, c.body), &payload); err != nil {
			t.Fatal(err)
		}
		if payload["title"] != m.Title || payload["event"] != m.Event || payload["url"] != "/storage" ||
			len(payload["body"]) > pushTextBytes || !strings.HasSuffix(payload["body"], "é…") {
			t.Errorf("payload = %v", payload)
		}
		if bytes.Contains(c.body, []byte("reached")) {
			t.Error("the message went in the clear")
		}
	})
	t.Run("a device the service has forgotten is gone", func(t *testing.T) {
		for _, status := range []int{http.StatusNotFound, http.StatusGone} {
			srv, _ := service(t, status)
			if err := pushSender().SendPush(context.Background(), key, b.subscription(srv.URL+"/push"), m, "/"); !errors.Is(err, errDeviceGone) {
				t.Errorf("%d: %v, want errDeviceGone", status, err)
			}
		}
	})
	t.Run("other refusals are failures that don't name the device", func(t *testing.T) {
		srv, _ := service(t, http.StatusTooManyRequests)
		err := pushSender().SendPush(context.Background(), key, b.subscription(srv.URL+"/push/secret-device"), m, "/")
		var sendErr *SendError
		if !errors.As(err, &sendErr) || sendErr.Status != http.StatusTooManyRequests || strings.Contains(err.Error(), "secret-device") {
			t.Errorf("error = %v", err)
		}
	})
	t.Run("the network check still applies", func(t *testing.T) {
		srv, got := service(t, http.StatusCreated)
		// Allowed as a push service, but on the loopback address, which nothing allowed.
		s := NewSender(nil, nil)
		s.pushService = func(string) bool { return true }
		port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
		err := s.SendPush(context.Background(), key, b.subscription("https://localhost:"+port+"/push"), m, "/")
		if !errors.Is(err, ErrBlockedAddress) || len(got.all()) != 0 {
			t.Errorf("error = %v, requests = %d", err, len(got.all()))
		}
	})
}
