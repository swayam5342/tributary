package alerts

// Web push sends alerts as notifications to a browser or phone. Each message is
// encrypted for that one browser (RFC 8291, aes128gcm), so the push service carrying it
// can't read it, and signed with the server's own key (VAPID, RFC 8292), so nobody else
// can send to that browser as us. It uses only the standard library.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// The record size every message is sealed with. A message is one record.
	pushRecordSize = 4096
	// A notification that can't be delivered within a day is no longer news.
	pushTTL = 24 * time.Hour
	// Push services take about 4 KB. The text is cut well short of that, because the
	// title, link and encryption share the space.
	pushTextBytes = 2000
	vapidLifetime = 12 * time.Hour
)

// Errors the handler turns into stable codes.
var (
	ErrInvalidPush = errors.New("invalid push subscription")
	// ErrPushRefused means the subscription names a push service alerts don't go to.
	ErrPushRefused = errors.New("push service is not one alerts go to")
	// errDeviceGone means the push service no longer knows the device, so it's removed.
	errDeviceGone = errors.New("push device is gone")
)

// knownPushService says whether host is a push service a browser uses: Chrome, Edge on
// Android, Opera, Samsung Internet and Brave use Google's; Firefox Mozilla's; Safari and
// iOS Apple's; Edge on Windows Microsoft's. A browser's address could otherwise name any
// server, so this is narrower than the network check every send also gets.
func knownPushService(host string) bool {
	switch host {
	case "fcm.googleapis.com", "updates.push.services.mozilla.com", "web.push.apple.com":
		return true
	}
	return strings.HasSuffix(host, ".push.apple.com") || strings.HasSuffix(host, ".notify.windows.com")
}

// Subscription is what a browser's PushManager gives: where to send, and the keys to
// encrypt for it.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	P256dh   string `json:"p256dh"`
	Auth     string `json:"auth"`
}

// PushKey is the server's VAPID key, which signs every push.
type PushKey struct {
	private *ecdsa.PrivateKey
	// subject tells push services who runs the server, should they need to ask.
	subject string
}

// NewPushKey returns a PushKey for a server reached at publicURL.
func NewPushKey(private *ecdsa.PrivateKey, publicURL string) *PushKey {
	subject := publicURL
	// Apple only takes an https address or an email here.
	if !strings.HasPrefix(publicURL, "https://") {
		subject = "mailto:alerts@tributary.invalid"
	}
	return &PushKey{private: private, subject: subject}
}

// GeneratePushKey makes a new VAPID key.
func GeneratePushKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// PublicKey is the key browsers check pushes against, as PushManager wants it.
func (k *PushKey) PublicKey() string {
	public, err := k.private.PublicKey.ECDH()
	if err != nil {
		// A key from GeneratePushKey or parsePushKey is always on the curve.
		panic(fmt.Sprintf("push key: %v", err))
	}
	return b64(public.Bytes())
}

func marshalPushKey(k *ecdsa.PrivateKey) ([]byte, error) {
	return x509.MarshalPKCS8PrivateKey(k)
}

func parsePushKey(der []byte) (*ecdsa.PrivateKey, error) {
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("parse push key: %w", err)
	}
	k, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || k.Curve != elliptic.P256() {
		return nil, errors.New("parse push key: not a P-256 key")
	}
	return k, nil
}

// pushTarget is a subscription that has been checked.
type pushTarget struct {
	endpoint *url.URL
	key      *ecdh.PublicKey
	auth     []byte
}

// checkPush accepts a subscription only if it names a known push service and carries
// keys that can be encrypted for.
func (s *Sender) checkPush(sub Subscription) (pushTarget, error) {
	u, err := s.Check(sub.Endpoint)
	if errors.Is(err, ErrBlockedAddress) {
		return pushTarget{}, ErrPushRefused
	}
	if err != nil {
		return pushTarget{}, ErrInvalidPush
	}
	if !s.pushService(strings.ToLower(u.Hostname())) {
		return pushTarget{}, ErrPushRefused
	}
	raw, err := unb64(sub.P256dh)
	if err != nil {
		return pushTarget{}, ErrInvalidPush
	}
	key, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return pushTarget{}, ErrInvalidPush
	}
	auth, err := unb64(sub.Auth)
	if err != nil || len(auth) != 16 {
		return pushTarget{}, ErrInvalidPush
	}
	return pushTarget{endpoint: u, key: key, auth: auth}, nil
}

// SendPush delivers one alert as a notification that opens link when tapped.
func (s *Sender) SendPush(ctx context.Context, key *PushKey, sub Subscription, m Message, link string) error {
	t, err := s.checkPush(sub)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]string{
		"title": oneLine(m.Title),
		"body":  cutBytes(m.Text, pushTextBytes),
		"event": m.Event,
		"url":   link,
	})
	if err != nil {
		return err
	}
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	body, err := encryptPush(payload, t.key, t.auth, ephemeral, salt)
	if err != nil {
		return err
	}
	authorization, err := vapid(key, t.endpoint, time.Now())
	if err != nil {
		return err
	}
	err = s.post(ctx, t.endpoint, body, http.Header{
		"Content-Type":     {"application/octet-stream"},
		"Content-Encoding": {"aes128gcm"},
		"Ttl":              {strconv.Itoa(int(pushTTL.Seconds()))},
		"Urgency":          {"normal"},
		"Authorization":    {authorization},
	})
	var sendErr *SendError
	if errors.As(err, &sendErr) && (sendErr.Status == http.StatusNotFound || sendErr.Status == http.StatusGone) {
		return errDeviceGone
	}
	return err
}

// encryptPush seals plaintext for one browser as a single aes128gcm record (RFC 8291
// section 3.4). The ephemeral key and salt come from the caller, so the published test
// vector can be checked.
func encryptPush(plaintext []byte, browser *ecdh.PublicKey, auth []byte, ephemeral *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(plaintext)+1+16 > pushRecordSize {
		return nil, errors.New("push message too long")
	}
	shared, err := ephemeral.ECDH(browser)
	if err != nil {
		return nil, err
	}
	server := ephemeral.PublicKey().Bytes()
	keyInfo := "WebPush: info\x00" + string(browser.Bytes()) + string(server)
	ikm, err := hkdf.Key(sha256.New, shared, auth, keyInfo, 32)
	if err != nil {
		return nil, err
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// The header: salt, record size, and the server's key as the key ID.
	header := make([]byte, 0, 16+4+1+len(server))
	header = append(header, salt...)
	header = binary.BigEndian.AppendUint32(header, pushRecordSize)
	header = append(header, 65) // an uncompressed P-256 point, which is what ecdh gives, is always 65 bytes
	header = append(header, server...)
	// 0x02 marks the last record, which this is.
	return gcm.Seal(header, nonce, append(append([]byte{}, plaintext...), 0x02), nil), nil
}

// vapid signs a token that tells the push service the server is allowed to send
// (RFC 8292). It's for one push service's origin and lasts a few hours.
func vapid(key *PushKey, endpoint *url.URL, now time.Time) (string, error) {
	claims, err := json.Marshal(map[string]any{
		"aud": endpoint.Scheme + "://" + endpoint.Host,
		"exp": now.Add(vapidLifetime).Unix(),
		"sub": key.subject,
	})
	if err != nil {
		return "", err
	}
	unsigned := b64([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64(claims)
	digest := sha256.Sum256([]byte(unsigned))
	r, sv, err := ecdsa.Sign(rand.Reader, key.private, digest[:])
	if err != nil {
		return "", err
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	sv.FillBytes(signature[32:])
	return "vapid t=" + unsigned + "." + b64(signature) + ", k=" + key.PublicKey(), nil
}

func b64(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

// unb64 reads base64url, which browsers send with or without padding.
func unb64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

// cutBytes shortens s to at most n bytes without splitting a character.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
