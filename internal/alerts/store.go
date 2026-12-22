package alerts

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/swayam5342/tributary/internal/audit"
	"github.com/swayam5342/tributary/internal/db/dbgen"
	"github.com/swayam5342/tributary/internal/secrets"
)

type database interface {
	dbgen.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// target is where one person's alerts go, with the address still sealed.
type target struct {
	userID uuid.UUID
	kind   Kind
	host   string
	sealed secrets.Sealed
}

// Store reads and writes alert settings and the marks that say what was announced.
// Every function that loads a person's data takes their ID.
type Store struct {
	db      database
	queries *dbgen.Queries
}

// NewStore returns a Store that runs its queries on db.
func NewStore(db database) *Store {
	return &Store{db: db, queries: dbgen.New(db)}
}

// InTx runs fn with a Store bound to one transaction.
func (s *Store) InTx(ctx context.Context, fn func(tx *Store) error) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		return fn(NewStore(tx))
	})
}

// Audit returns the audit log on the same connection as this store.
func (s *Store) Audit() *audit.Store {
	return audit.NewStore(s.db)
}

// SaveTarget sets where a person's alerts go.
func (s *Store) SaveTarget(ctx context.Context, t target) error {
	err := s.queries.UpsertAlertTarget(ctx, dbgen.UpsertAlertTargetParams{
		UserID:        t.userID,
		Kind:          string(t.kind),
		UrlKeyID:      t.sealed.KeyID,
		UrlCiphertext: t.sealed.Ciphertext,
		Host:          t.host,
	})
	if err != nil {
		return fmt.Errorf("save alert target: %w", err)
	}
	return nil
}

// TargetForUser returns where a person's alerts go, or ErrNoAlerts.
func (s *Store) TargetForUser(ctx context.Context, userID uuid.UUID) (target, error) {
	row, err := s.queries.GetAlertTargetForUser(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return target{}, ErrNoAlerts
	}
	if err != nil {
		return target{}, fmt.Errorf("get alert target: %w", err)
	}
	return toTarget(row), nil
}

// DeleteTargetForUser stops a person's alerts. It reports whether there were any.
func (s *Store) DeleteTargetForUser(ctx context.Context, userID uuid.UUID) (bool, error) {
	rows, err := s.queries.DeleteAlertTargetForUser(ctx, userID)
	if err != nil {
		return false, fmt.Errorf("delete alert target: %w", err)
	}
	return rows > 0, nil
}

// ClearResolved forgets announcements whose condition has cleared.
func (s *Store) ClearResolved(ctx context.Context) error {
	if err := s.queries.ClearReachableAlerts(ctx); err != nil {
		return fmt.Errorf("clear reachable alerts: %w", err)
	}
	if err := s.queries.ClearFullAlerts(ctx, nearlyFull); err != nil {
		return fmt.Errorf("clear full alerts: %w", err)
	}
	return nil
}

// account names a linked account the way its owner knows it.
type account struct {
	ID      uuid.UUID
	Summary string
	Used    int64
	Limit   int64
}

// UnreachableForUser returns a person's accounts the last check couldn't reach that
// haven't been announced.
func (s *Store) UnreachableForUser(ctx context.Context, userID uuid.UUID) ([]account, error) {
	rows, err := s.queries.ListUnreachableToAlertForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list unreachable accounts: %w", err)
	}
	accounts := make([]account, 0, len(rows))
	for _, row := range rows {
		accounts = append(accounts, account{ID: row.ID, Summary: row.Summary})
	}
	return accounts, nil
}

// FullForUser returns a person's nearly full accounts that haven't been announced.
func (s *Store) FullForUser(ctx context.Context, userID uuid.UUID) ([]account, error) {
	rows, err := s.queries.ListFullToAlertForUser(ctx, dbgen.ListFullToAlertForUserParams{UserID: userID, NearlyFull: nearlyFull})
	if err != nil {
		return nil, fmt.Errorf("list full accounts: %w", err)
	}
	accounts := make([]account, 0, len(rows))
	for _, row := range rows {
		accounts = append(accounts, account{ID: row.ID, Summary: row.Summary, Used: row.UsedBytes, Limit: row.LimitBytes})
	}
	return accounts, nil
}

// problem is a file problem that hasn't been announced.
type problem struct {
	ID           uuid.UUID
	ConnectionID uuid.UUID
	Kind         string
	Name         string
	Summary      string
}

// ProblemsForUser returns a person's file problems that haven't been announced, oldest first.
func (s *Store) ProblemsForUser(ctx context.Context, userID uuid.UUID) ([]problem, error) {
	rows, err := s.queries.ListProblemsToAlertForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list file problems: %w", err)
	}
	problems := make([]problem, 0, len(rows))
	for _, row := range rows {
		problems = append(problems, problem{ID: row.ID, ConnectionID: row.ConnectionID, Kind: row.Kind, Name: row.Name, Summary: row.Summary})
	}
	return problems, nil
}

// expiringKey is an API key about to stop working.
type expiringKey struct {
	ID        uuid.UUID
	Name      string
	ExpiresAt time.Time
}

// ExpiringKeysForUser returns a person's keys that expire within the given time and
// haven't been announced.
func (s *Store) ExpiringKeysForUser(ctx context.Context, userID uuid.UUID, within time.Duration) ([]expiringKey, error) {
	rows, err := s.queries.ListExpiringKeysToAlertForUser(ctx, dbgen.ListExpiringKeysToAlertForUserParams{
		UserID:     userID,
		WarnWithin: pgtype.Interval{Microseconds: within.Microseconds(), Valid: true},
	})
	if err != nil {
		return nil, fmt.Errorf("list expiring keys: %w", err)
	}
	keys := make([]expiringKey, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, expiringKey{ID: row.ID, Name: row.Name, ExpiresAt: row.ExpiresAt})
	}
	return keys, nil
}

// MarkUnreachable records that an account being unreachable was announced.
func (s *Store) MarkUnreachable(ctx context.Context, userID, id uuid.UUID) error {
	if err := s.queries.MarkUnreachableAlerted(ctx, dbgen.MarkUnreachableAlertedParams{UserID: userID, ID: id}); err != nil {
		return fmt.Errorf("mark unreachable alerted: %w", err)
	}
	return nil
}

// MarkFull records that an account being nearly full was announced.
func (s *Store) MarkFull(ctx context.Context, userID, id uuid.UUID) error {
	if err := s.queries.MarkFullAlerted(ctx, dbgen.MarkFullAlertedParams{UserID: userID, ID: id}); err != nil {
		return fmt.Errorf("mark full alerted: %w", err)
	}
	return nil
}

// MarkProblems records that file problems were announced.
func (s *Store) MarkProblems(ctx context.Context, userID uuid.UUID, ids []uuid.UUID) error {
	if err := s.queries.MarkProblemsAlerted(ctx, dbgen.MarkProblemsAlertedParams{UserID: userID, Ids: ids}); err != nil {
		return fmt.Errorf("mark problems alerted: %w", err)
	}
	return nil
}

// MarkKeyExpiry records that a key's coming expiry was announced.
func (s *Store) MarkKeyExpiry(ctx context.Context, userID, id uuid.UUID) error {
	if err := s.queries.MarkKeyExpiryAlerted(ctx, dbgen.MarkKeyExpiryAlertedParams{UserID: userID, ID: id}); err != nil {
		return fmt.Errorf("mark key expiry alerted: %w", err)
	}
	return nil
}

func toTarget(row dbgen.AlertTarget) target {
	return target{
		userID: row.UserID,
		kind:   Kind(row.Kind),
		host:   row.Host,
		sealed: secrets.Sealed{KeyID: row.UrlKeyID, Ciphertext: row.UrlCiphertext},
	}
}

// Device is a browser or phone that shows alerts as notifications, as its owner sees it.
type Device struct {
	ID        uuid.UUID
	Host      string
	UserAgent string
	CreatedAt time.Time
}

// sealedDevice is a device with its subscription still sealed.
type sealedDevice struct {
	id     uuid.UUID
	hash   []byte
	sealed secrets.Sealed
}

// SavePushDevice records a device, or takes over the row of the same browser.
func (s *Store) SavePushDevice(ctx context.Context, userID uuid.UUID, hash []byte, host, userAgent string, sealed secrets.Sealed) (Device, error) {
	row, err := s.queries.UpsertPushDevice(ctx, dbgen.UpsertPushDeviceParams{
		UserID:           userID,
		EndpointHash:     hash,
		Host:             host,
		UserAgent:        userAgent,
		SealedKeyID:      sealed.KeyID,
		SealedCiphertext: sealed.Ciphertext,
	})
	if err != nil {
		return Device{}, fmt.Errorf("save push device: %w", err)
	}
	return Device{ID: row.ID, Host: host, UserAgent: userAgent, CreatedAt: row.CreatedAt}, nil
}

// CountOtherPushDevices counts a person's devices other than the browser with this hash.
func (s *Store) CountOtherPushDevices(ctx context.Context, userID uuid.UUID, hash []byte) (int64, error) {
	n, err := s.queries.CountOtherPushDevicesForUser(ctx, dbgen.CountOtherPushDevicesForUserParams{UserID: userID, EndpointHash: hash})
	if err != nil {
		return 0, fmt.Errorf("count push devices: %w", err)
	}
	return n, nil
}

// PushDevicesForUser lists a person's devices, oldest first.
func (s *Store) PushDevicesForUser(ctx context.Context, userID uuid.UUID) ([]Device, error) {
	rows, err := s.queries.ListPushDevicesForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list push devices: %w", err)
	}
	devices := make([]Device, 0, len(rows))
	for _, row := range rows {
		devices = append(devices, Device{ID: row.ID, Host: row.Host, UserAgent: row.UserAgent, CreatedAt: row.CreatedAt})
	}
	return devices, nil
}

func (s *Store) sealedDevicesForUser(ctx context.Context, userID uuid.UUID) ([]sealedDevice, error) {
	rows, err := s.queries.ListPushDeviceSecretsForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list push device secrets: %w", err)
	}
	devices := make([]sealedDevice, 0, len(rows))
	for _, row := range rows {
		devices = append(devices, sealedDevice{id: row.ID, hash: row.EndpointHash, sealed: secrets.Sealed{KeyID: row.SealedKeyID, Ciphertext: row.SealedCiphertext}})
	}
	return devices, nil
}

// DeletePushDeviceForUser removes one of a person's devices. It reports whether there was one.
func (s *Store) DeletePushDeviceForUser(ctx context.Context, userID, id uuid.UUID) (bool, error) {
	n, err := s.queries.DeletePushDeviceForUser(ctx, dbgen.DeletePushDeviceForUserParams{UserID: userID, ID: id})
	if err != nil {
		return false, fmt.Errorf("delete push device: %w", err)
	}
	return n > 0, nil
}

// AlertUsers lists everyone with an alert address or a device. Only the alerts job calls it.
func (s *Store) AlertUsers(ctx context.Context) ([]uuid.UUID, error) {
	ids, err := s.queries.ListAlertUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list alert users: %w", err)
	}
	return ids, nil
}

// setting returns a stored value, or pgx.ErrNoRows.
func (s *Store) setting(ctx context.Context, key string) ([]byte, error) {
	row, err := s.queries.GetSetting(ctx, key)
	if err != nil {
		return nil, err
	}
	return row.Value, nil
}

func (s *Store) insertSettingIfAbsent(ctx context.Context, key string, value []byte) error {
	return s.queries.InsertSettingIfAbsent(ctx, dbgen.InsertSettingIfAbsentParams{Key: key, Value: value})
}

// replacePushKey saves a new push key and forgets every device, because their
// subscriptions were made with the old key and push services refuse them now.
func (s *Store) replacePushKey(ctx context.Context, key string, value []byte) (int64, error) {
	var dropped int64
	err := s.InTx(ctx, func(tx *Store) error {
		var err error
		if dropped, err = tx.queries.DeleteAllPushDevices(ctx); err != nil {
			return err
		}
		return tx.queries.UpsertSetting(ctx, dbgen.UpsertSettingParams{Key: key, Value: value})
	})
	return dropped, err
}
