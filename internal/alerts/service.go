// Package alerts tells people outside the app when something needs them: an account
// that can't be reached or is nearly full, files that are missing, changed or damaged,
// and an API key about to expire. Each person sends their own to ntfy, Discord or any
// service that takes JSON.
package alerts

import (
	"context"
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
)

// Errors the handler turns into stable codes.
var (
	ErrInvalidKind = errors.New("invalid alert kind")
	ErrNoAlerts    = errors.New("no alert target")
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
}

// NewService returns a Service.
func NewService(store *Store, keyring *secrets.Keyring, sender *Sender) *Service {
	return &Service{store: store, keyring: keyring, sender: sender}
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

// Remove stops a person's alerts.
func (s *Service) Remove(ctx context.Context, userID uuid.UUID, ip string) error {
	return s.store.InTx(ctx, func(tx *Store) error {
		removed, err := tx.DeleteTargetForUser(ctx, userID)
		if err != nil || !removed {
			return err
		}
		return tx.Audit().Record(ctx, audit.Event{ActorID: userID, Action: audit.ActionAlertsRemoved, IP: ip})
	})
}

// Test sends a test alert to a person's saved address.
func (s *Service) Test(ctx context.Context, userID uuid.UUID) error {
	t, err := s.store.TargetForUser(ctx, userID)
	if err != nil {
		return err
	}
	address, err := s.open(t)
	if err != nil {
		return err
	}
	return s.sender.Send(ctx, t.kind, address, Message{
		Event: "test",
		Title: "Tributary alerts work",
		Text:  "This is a test from your Tributary server. Alerts like this say when an account can't be reached or is nearly full, when files need a look, and when an API key is about to expire.",
	})
}

// SendAlerts announces everything that needs it, once each, to everyone with alerts set.
// A condition that has cleared is forgotten first, so it's announced again if it comes
// back. A message is marked as sent only after its service took it.
func (s *Service) SendAlerts(ctx context.Context) (Run, error) {
	if err := s.store.ClearResolved(ctx); err != nil {
		return Run{}, err
	}
	targets, err := s.store.AllTargets(ctx)
	if err != nil {
		return Run{}, err
	}
	var run Run
	for _, t := range targets {
		sent, err := s.sendFor(ctx, t)
		run.Sent += sent
		if ctx.Err() != nil {
			return run, ctx.Err()
		}
		if err != nil {
			run.Failures = append(run.Failures, fmt.Errorf("alerts for user %s: %w", t.userID, err))
		}
	}
	return run, nil
}

// pending is one message waiting to go, and how to remember it went.
type pending struct {
	message Message
	mark    func(ctx context.Context) error
}

// sendFor sends one person's waiting alerts. It stops at the first that fails, because
// the service is probably down and the rest would fail too.
func (s *Service) sendFor(ctx context.Context, t target) (int, error) {
	address, err := s.open(t)
	if err != nil {
		return 0, err
	}
	waiting, err := s.waiting(ctx, t.userID)
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, p := range waiting {
		if err := s.sender.Send(ctx, t.kind, address, p.message); err != nil {
			return sent, err
		}
		if err := p.mark(ctx); err != nil {
			return sent, err
		}
		sent++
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
