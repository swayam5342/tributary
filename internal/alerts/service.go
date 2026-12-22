// Package alerts tells people outside the app when something needs them: an account
// that can't be reached or is nearly full, files that are missing, changed or damaged,
// and an API key about to expire. Each person sends their own to ntfy, Discord, Telegram
// or any service that takes JSON, and as notifications to their browsers and phones.
package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/audit"
	"github.com/swayam5342/tributary/internal/secrets"
)

// Kind is how alerts are sent. These are stored.
type Kind string

// The services alerts can go to.
const (
	KindNtfy     Kind = "ntfy"
	KindDiscord  Kind = "discord"
	KindTelegram Kind = "telegram"
	KindJSON     Kind = "json"
)

const (
	// nearlyFull matches the app's own banner, so the two agree.
	nearlyFull = 0.9
	keyWarning = 7 * 24 * time.Hour
	// A file problem alert names this many files and counts the rest.
	namedFiles = 3
	// targetContext binds a sealed address to its owner, so it can't be moved to someone else.
	targetContext = "alert-target:"
	// deviceContext does the same for a device, and to that one browser.
	deviceContext = "push-device:"
	// maxDevices keeps one person from filling the table.
	maxDevices = 20
	// The server's VAPID key lives in settings, sealed.
	pushKeySetting = "push_vapid_key"
	pushKeyContext = "push-vapid-key"
	// A user agent is only for telling devices apart.
	userAgentBytes = 512
)

// Errors the handler turns into stable codes.
var (
	ErrInvalidKind    = errors.New("invalid alert kind")
	ErrNoAlerts       = errors.New("no alert target")
	ErrTooManyDevices = errors.New("too many push devices")
	ErrDeviceNotFound = errors.New("push device not found")
)

// Settings is where a person's alerts go, as they see it: the address itself stays here.
type Settings struct {
	Configured bool
	Kind       Kind
	Host       string
}

// Run says how an alerts run went. A failure is one person's service refusing or not
// answering; it's tried again next run.
type Run struct {
	Sent     int
	Failures []error
}

// Service manages alert settings and sends alerts.
type Service struct {
	store   *Store
	keyring *secrets.Keyring
	sender  *Sender
	push    *PushKey
}

// NewService returns a Service that signs pushes with push.
func NewService(store *Store, keyring *secrets.Keyring, sender *Sender, push *PushKey) *Service {
	return &Service{store: store, keyring: keyring, sender: sender, push: push}
}

// sealedValue is a sealed value kept in settings.
type sealedValue struct {
	KeyID      string `json:"key_id"`
	Ciphertext []byte `json:"ciphertext"`
}

// LoadPushKey returns the server's VAPID key, making it the first time. Browsers check
// every push against it, so it must not change: a new one would silence every device
// until it signed up again. A stored key that can't be opened, because ENCRYPTION_KEYS
// lost the key that sealed it, is replaced, and replaced says so.
func LoadPushKey(ctx context.Context, store *Store, keyring *secrets.Keyring, publicURL string) (key *PushKey, replaced bool, err error) {
	fresh, err := GeneratePushKey()
	if err != nil {
		return nil, false, err
	}
	der, err := marshalPushKey(fresh)
	if err != nil {
		return nil, false, err
	}
	sealed := keyring.Encrypt(der, pushKeyContext)
	value, err := json.Marshal(sealedValue{KeyID: sealed.KeyID, Ciphertext: sealed.Ciphertext})
	if err != nil {
		return nil, false, err
	}
	if err := store.insertSettingIfAbsent(ctx, pushKeySetting, value); err != nil {
		return nil, false, fmt.Errorf("save push key: %w", err)
	}
	raw, err := store.setting(ctx, pushKeySetting)
	if err != nil {
		return nil, false, fmt.Errorf("read push key: %w", err)
	}
	var stored sealedValue
	if err := json.Unmarshal(raw, &stored); err == nil {
		opened, err := keyring.Decrypt(secrets.Sealed{KeyID: stored.KeyID, Ciphertext: stored.Ciphertext}, pushKeyContext)
		if err == nil {
			if private, err := parsePushKey(opened); err == nil {
				return NewPushKey(private, publicURL), false, nil
			}
		}
	}
	if _, err := store.replacePushKey(ctx, pushKeySetting, value); err != nil {
		return nil, false, fmt.Errorf("replace push key: %w", err)
	}
	return NewPushKey(fresh, publicURL), true, nil
}

// PushPublicKey is what a browser needs to sign up for notifications.
func (s *Service) PushPublicKey() string {
	return s.push.PublicKey()
}

// Devices lists a person's devices.
func (s *Service) Devices(ctx context.Context, userID uuid.UUID) ([]Device, error) {
	return s.store.PushDevicesForUser(ctx, userID)
}

func deviceBinding(userID uuid.UUID, hash []byte) string {
	return deviceContext + userID.String() + ":" + hex.EncodeToString(hash)
}

// AddDevice sends a person's alerts to a browser as notifications. The same browser
// signing up again, for this person or another, replaces its earlier row.
func (s *Service) AddDevice(ctx context.Context, userID uuid.UUID, sub Subscription, userAgent, ip string) (Device, error) {
	t, err := s.sender.checkPush(sub)
	if err != nil {
		return Device{}, err
	}
	sub.Endpoint = t.endpoint.String()
	hash := sha256.Sum256([]byte(sub.Endpoint))
	plain, err := json.Marshal(sub)
	if err != nil {
		return Device{}, err
	}
	sealed := s.keyring.Encrypt(plain, deviceBinding(userID, hash[:]))
	var device Device
	err = s.store.InTx(ctx, func(tx *Store) error {
		others, err := tx.CountOtherPushDevices(ctx, userID, hash[:])
		if err != nil {
			return err
		}
		if others >= maxDevices {
			return ErrTooManyDevices
		}
		if device, err = tx.SavePushDevice(ctx, userID, hash[:], t.endpoint.Host, cutBytes(userAgent, userAgentBytes), sealed); err != nil {
			return err
		}
		return tx.Audit().Record(ctx, audit.Event{
			ActorID:  userID,
			Action:   audit.ActionPushDeviceAdded,
			IP:       ip,
			Metadata: map[string]any{"service": t.endpoint.Host},
		})
	})
	if err != nil {
		return Device{}, err
	}
	return device, nil
}

// RemoveDevice stops alerts on one of a person's devices.
func (s *Service) RemoveDevice(ctx context.Context, userID, id uuid.UUID, ip string) error {
	return s.store.InTx(ctx, func(tx *Store) error {
		removed, err := tx.DeletePushDeviceForUser(ctx, userID, id)
		if err != nil {
			return err
		}
		if !removed {
			return ErrDeviceNotFound
		}
		return tx.Audit().Record(ctx, audit.Event{ActorID: userID, Action: audit.ActionPushDeviceRemoved, IP: ip})
	})
}

// Get returns where a person's alerts go.
func (s *Service) Get(ctx context.Context, userID uuid.UUID) (Settings, error) {
	t, err := s.store.TargetForUser(ctx, userID)
	if errors.Is(err, ErrNoAlerts) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	return Settings{Configured: true, Kind: t.kind, Host: t.host}, nil
}

// Set sends a person's alerts to a new address.
func (s *Service) Set(ctx context.Context, userID uuid.UUID, kind Kind, raw, ip string) (Settings, error) {
	if kind != KindNtfy && kind != KindDiscord && kind != KindTelegram && kind != KindJSON {
		return Settings{}, ErrInvalidKind
	}
	u, err := s.sender.Check(raw)
	if err != nil {
		return Settings{}, err
	}
	if kind == KindTelegram {
		if _, err := telegramChat(u); err != nil {
			return Settings{}, err
		}
	}
	t := target{
		userID: userID,
		kind:   kind,
		host:   u.Host,
		sealed: s.keyring.Encrypt([]byte(u.String()), targetContext+userID.String()),
	}
	err = s.store.InTx(ctx, func(tx *Store) error {
		if err := tx.SaveTarget(ctx, t); err != nil {
			return err
		}
		return tx.Audit().Record(ctx, audit.Event{
			ActorID:  userID,
			Action:   audit.ActionAlertsChanged,
			IP:       ip,
			Metadata: map[string]any{"kind": kind, "host": t.host},
		})
	})
	if err != nil {
		return Settings{}, err
	}
	return Settings{Configured: true, Kind: kind, Host: t.host}, nil
}

// Remove stops a person's alerts going to their address. Their devices keep getting them.
func (s *Service) Remove(ctx context.Context, userID uuid.UUID, ip string) error {
	return s.store.InTx(ctx, func(tx *Store) error {
		removed, err := tx.DeleteTargetForUser(ctx, userID)
		if err != nil || !removed {
			return err
		}
		return tx.Audit().Record(ctx, audit.Event{ActorID: userID, Action: audit.ActionAlertsRemoved, IP: ip})
	})
}

// Test sends a test alert everywhere a person gets alerts.
func (s *Service) Test(ctx context.Context, userID uuid.UUID) error {
	c, err := s.channelsFor(ctx, userID)
	if err != nil {
		return err
	}
	if !c.any() {
		return ErrNoAlerts
	}
	had := len(c.devices)
	err = s.deliver(ctx, userID, &c, Message{
		Event: "test",
		Title: "Tributary alerts work",
		Text:  "This is a test from your Tributary server. Alerts like this say when an account can't be reached or is nearly full, when files need a look, and when an API key is about to expire.",
	})
	if err != nil {
		return err
	}
	if c.address == "" && had > 0 && len(c.devices) == 0 {
		return errDeviceGone
	}
	return nil
}

// SendAlerts announces everything that needs it, once each, to everyone with alerts set.
// A condition that has cleared is forgotten first, so it's announced again if it comes
// back. A message is marked as sent only after every service took it.
func (s *Service) SendAlerts(ctx context.Context) (Run, error) {
	if err := s.store.ClearResolved(ctx); err != nil {
		return Run{}, err
	}
	users, err := s.store.AlertUsers(ctx)
	if err != nil {
		return Run{}, err
	}
	var run Run
	for _, userID := range users {
		sent, err := s.sendFor(ctx, userID)
		run.Sent += sent
		if ctx.Err() != nil {
			return run, ctx.Err()
		}
		if err != nil {
			run.Failures = append(run.Failures, fmt.Errorf("alerts for user %s: %w", userID, err))
		}
	}
	return run, nil
}

// pending is one message waiting to go, and how to remember it went.
type pending struct {
	message Message
	mark    func(ctx context.Context) error
}

// channels is everywhere one person's alerts go, opened.
type channels struct {
	kind    Kind
	address string
	devices []openDevice
}

type openDevice struct {
	id  uuid.UUID
	sub Subscription
}

func (c channels) any() bool {
	return c.address != "" || len(c.devices) > 0
}

func (s *Service) channelsFor(ctx context.Context, userID uuid.UUID) (channels, error) {
	var c channels
	t, err := s.store.TargetForUser(ctx, userID)
	switch {
	case errors.Is(err, ErrNoAlerts):
	case err != nil:
		return c, err
	default:
		if c.address, err = s.open(t); err != nil {
			return c, err
		}
		c.kind = t.kind
	}
	sealed, err := s.store.sealedDevicesForUser(ctx, userID)
	if err != nil {
		return c, err
	}
	for _, d := range sealed {
		plain, err := s.keyring.Decrypt(d.sealed, deviceBinding(userID, d.hash))
		if err != nil {
			return c, fmt.Errorf("open push device: %w", err)
		}
		var sub Subscription
		if err := json.Unmarshal(plain, &sub); err != nil {
			return c, fmt.Errorf("read push device: %w", err)
		}
		c.devices = append(c.devices, openDevice{id: d.id, sub: sub})
	}
	return c, nil
}

// deliver sends m everywhere in c. A device its push service has forgotten is removed,
// from c too, and counts as delivered. Every device is tried even after one fails, and
// the first failure is returned.
func (s *Service) deliver(ctx context.Context, userID uuid.UUID, c *channels, m Message) error {
	if c.address != "" {
		if err := s.sender.Send(ctx, c.kind, c.address, m); err != nil {
			return err
		}
	}
	var failure error
	kept := c.devices[:0]
	for _, d := range c.devices {
		err := s.sender.SendPush(ctx, s.push, d.sub, m, linkFor(m.Event))
		if errors.Is(err, errDeviceGone) {
			if _, err := s.store.DeletePushDeviceForUser(ctx, userID, d.id); err != nil {
				return err
			}
			continue
		}
		kept = append(kept, d)
		if err != nil && failure == nil {
			failure = err
		}
	}
	c.devices = kept
	return failure
}

// linkFor is the page a notification opens.
func linkFor(event string) string {
	switch event {
	case "account_unreachable", "account_nearly_full", "file_problems":
		return "/storage"
	case "api_key_expiring":
		return "/account"
	}
	return "/"
}

// sendFor sends one person's waiting alerts. It stops at the first that fails, because
// the service is probably down and the rest would fail too.
func (s *Service) sendFor(ctx context.Context, userID uuid.UUID) (int, error) {
	c, err := s.channelsFor(ctx, userID)
	if err != nil || !c.any() {
		return 0, err
	}
	waiting, err := s.waiting(ctx, userID)
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, p := range waiting {
		if err := s.deliver(ctx, userID, &c, p.message); err != nil {
			return sent, err
		}
		if err := p.mark(ctx); err != nil {
			return sent, err
		}
		sent++
		if !c.any() {
			return sent, nil
		}
	}
	return sent, nil
}

func (s *Service) open(t target) (string, error) {
	address, err := s.keyring.Decrypt(t.sealed, targetContext+t.userID.String())
	if err != nil {
		return "", fmt.Errorf("open alert address: %w", err)
	}
	return string(address), nil
}

// waiting gathers what hasn't been announced to one person yet.
func (s *Service) waiting(ctx context.Context, userID uuid.UUID) ([]pending, error) {
	var out []pending
	unreachable, err := s.store.UnreachableForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, a := range unreachable {
		out = append(out, pending{
			message: Message{
				Event: "account_unreachable",
				Title: "An account can't be reached",
				Text:  fmt.Sprintf("%s can't be reached, so uploads are skipping it. Reconnect it from the Storage page.", a.Summary),
			},
			mark: func(ctx context.Context) error { return s.store.MarkUnreachable(ctx, userID, a.ID) },
		})
	}
	full, err := s.store.FullForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, a := range full {
		out = append(out, pending{
			message: Message{
				Event: "account_nearly_full",
				Title: "An account is nearly full",
				Text:  fmt.Sprintf("%s is %d%% full, with %s of %s used.", a.Summary, a.Used*100/a.Limit, formatBytes(a.Used), formatBytes(a.Limit)),
			},
			mark: func(ctx context.Context) error { return s.store.MarkFull(ctx, userID, a.ID) },
		})
	}
	problems, err := s.store.ProblemsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out = append(out, s.problemAlerts(userID, problems)...)
	keys, err := s.store.ExpiringKeysForUser(ctx, userID, keyWarning)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		out = append(out, pending{
			message: Message{
				Event: "api_key_expiring",
				Title: "An API key expires soon",
				Text:  fmt.Sprintf("Your API key %q stops working on %s. Make a new one on your Account page.", k.Name, k.ExpiresAt.UTC().Format("2 January 2006")),
			},
			mark: func(ctx context.Context) error { return s.store.MarkKeyExpiry(ctx, userID, k.ID) },
		})
	}
	return out, nil
}

// problemAlerts makes one message for each account with new file problems.
func (s *Service) problemAlerts(userID uuid.UUID, problems []problem) []pending {
	var order []uuid.UUID
	byAccount := map[uuid.UUID][]problem{}
	for _, p := range problems {
		if _, seen := byAccount[p.ConnectionID]; !seen {
			order = append(order, p.ConnectionID)
		}
		byAccount[p.ConnectionID] = append(byAccount[p.ConnectionID], p)
	}
	out := make([]pending, 0, len(order))
	for _, id := range order {
		group := byAccount[id]
		ids := make([]uuid.UUID, 0, len(group))
		counts := map[string]int{}
		names := make([]string, 0, namedFiles)
		for _, p := range group {
			ids = append(ids, p.ID)
			counts[p.Kind]++
			if len(names) < namedFiles {
				names = append(names, p.Name)
			}
		}
		var kinds []string
		for _, kind := range []string{"missing", "damaged", "changed"} {
			if counts[kind] > 0 {
				kinds = append(kinds, fmt.Sprintf("%d %s", counts[kind], kind))
			}
		}
		named := strings.Join(names, ", ")
		if extra := len(group) - len(names); extra > 0 {
			named += fmt.Sprintf(" and %d more", extra)
		}
		out = append(out, pending{
			message: Message{
				Event: "file_problems",
				Title: "Files need a look",
				Text:  fmt.Sprintf("In %s: %s (%s). See them on the Storage page.", group[0].Summary, strings.Join(kinds, ", "), named),
			},
			mark: func(ctx context.Context) error { return s.store.MarkProblems(ctx, userID, ids) },
		})
	}
	return out
}

// formatBytes writes a size the way the app does, in powers of 1024.
func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, exp := float64(n), 0
	for value >= unit && exp < 4 {
		value /= unit
		exp++
	}
	return fmt.Sprintf("%.1f %s", value, []string{"B", "KB", "MB", "GB", "TB"}[exp])
}
