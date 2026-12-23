package storage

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
	"github.com/swayam5342/tributary/internal/provider"
	"github.com/swayam5342/tributary/internal/secrets"
)

// database is a pool or a transaction.
type database interface {
	dbgen.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// record is a stored connection with its settings and sealed credentials.
type record struct {
	Connection
	userID   uuid.UUID
	settings []byte
	sealed   secrets.Sealed
}

// Store reads and writes storage connections. Every function that loads one
// takes the owner's ID.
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

// CreateConnection saves a new connection.
func (s *Store) CreateConnection(ctx context.Context, r record) (record, error) {
	row, err := s.queries.CreateConnection(ctx, dbgen.CreateConnectionParams{
		ID:               r.ID,
		UserID:           r.userID,
		Provider:         string(r.Provider),
		Name:             r.Name,
		Settings:         r.settings,
		SecretKeyID:      r.sealed.KeyID,
		SecretCiphertext: r.sealed.Ciphertext,
	})
	if err != nil {
		return record{}, fmt.Errorf("create connection: %w", err)
	}
	return toRecord(row), nil
}

// ListConnectionsForOwner returns a user's connections, oldest first.
func (s *Store) ListConnectionsForOwner(ctx context.Context, userID uuid.UUID) ([]record, error) {
	rows, err := s.queries.ListConnectionsForOwner(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list connections: %w", err)
	}
	records := make([]record, 0, len(rows))
	for _, row := range rows {
		records = append(records, toRecord(row))
	}
	return records, nil
}

// GetConnectionForOwner returns one of a user's connections.
func (s *Store) GetConnectionForOwner(ctx context.Context, userID, id uuid.UUID) (record, error) {
	row, err := s.queries.GetConnectionForOwner(ctx, dbgen.GetConnectionForOwnerParams{UserID: userID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return record{}, ErrConnectionNotFound
	}
	if err != nil {
		return record{}, fmt.Errorf("get connection: %w", err)
	}
	return toRecord(row), nil
}

// GetConnectionByNameForOwner finds one of a user's connections by name.
func (s *Store) GetConnectionByNameForOwner(ctx context.Context, userID uuid.UUID, name string) (record, error) {
	row, err := s.queries.GetConnectionByNameForOwner(ctx, dbgen.GetConnectionByNameForOwnerParams{UserID: userID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return record{}, ErrConnectionNotFound
	}
	if err != nil {
		return record{}, fmt.Errorf("find connection: %w", err)
	}
	return toRecord(row), nil
}

// UpdateConnectionForOwner replaces a connection's settings and credentials.
func (s *Store) UpdateConnectionForOwner(ctx context.Context, r record) (record, error) {
	row, err := s.queries.UpdateConnectionForOwner(ctx, dbgen.UpdateConnectionForOwnerParams{
		UserID:           r.userID,
		ID:               r.ID,
		Settings:         r.settings,
		SecretKeyID:      r.sealed.KeyID,
		SecretCiphertext: r.sealed.Ciphertext,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return record{}, ErrConnectionNotFound
	}
	if err != nil {
		return record{}, fmt.Errorf("update connection: %w", err)
	}
	return toRecord(row), nil
}

// DeleteSplitFilesOnConnection removes the split files with a part in an account, which
// can't be read without it, and says how many there were.
func (s *Store) DeleteSplitFilesOnConnection(ctx context.Context, userID, id uuid.UUID) (int64, error) {
	lost, err := s.queries.DeleteSplitFilesOnConnectionForOwner(ctx, dbgen.DeleteSplitFilesOnConnectionForOwnerParams{UserID: userID, ConnectionID: id})
	if err != nil {
		return 0, fmt.Errorf("delete split files: %w", err)
	}
	return lost, nil
}

// KeepFilesFromCopies runs just before an account is removed. Files in it that have a
// copy elsewhere become that copy, so they stay, and so do parts of split files, and
// copies kept in it are forgotten. It returns how many files were kept.
func (s *Store) KeepFilesFromCopies(ctx context.Context, userID, id uuid.UUID) (int64, error) {
	err := s.queries.DeleteSharesOfPromotedFilesForOwner(ctx, dbgen.DeleteSharesOfPromotedFilesForOwnerParams{UserID: userID, ConnectionID: id})
	if err != nil {
		return 0, fmt.Errorf("let go of links: %w", err)
	}
	kept, err := s.queries.PromoteCopiesFromConnectionForOwner(ctx, dbgen.PromoteCopiesFromConnectionForOwnerParams{UserID: userID, ConnectionID: id})
	if err != nil {
		return 0, fmt.Errorf("keep files from copies: %w", err)
	}
	keptSplit, err := s.queries.PromotePartCopiesFromConnectionForOwner(ctx, dbgen.PromotePartCopiesFromConnectionForOwnerParams{UserID: userID, ConnectionID: id})
	if err != nil {
		return 0, fmt.Errorf("keep parts from copies: %w", err)
	}
	held := uuid.NullUUID{UUID: id, Valid: true}
	if err := s.queries.ClearCopiesOnConnectionForOwner(ctx, dbgen.ClearCopiesOnConnectionForOwnerParams{UserID: userID, CopyConnectionID: held}); err != nil {
		return 0, fmt.Errorf("forget copies: %w", err)
	}
	if err := s.queries.ClearPartCopiesOnConnectionForOwner(ctx, dbgen.ClearPartCopiesOnConnectionForOwnerParams{UserID: userID, CopyConnectionID: held}); err != nil {
		return 0, fmt.Errorf("forget part copies: %w", err)
	}
	return kept + keptSplit, nil
}

// DeleteConnectionForOwner removes one of a user's connections.
func (s *Store) DeleteConnectionForOwner(ctx context.Context, userID, id uuid.UUID) error {
	rows, err := s.queries.DeleteConnectionForOwner(ctx, dbgen.DeleteConnectionForOwnerParams{UserID: userID, ID: id})
	if err != nil {
		return fmt.Errorf("delete connection: %w", err)
	}
	if rows == 0 {
		return ErrConnectionNotFound
	}
	return nil
}

func toRecord(row dbgen.StorageConnection) record {
	return record{
		Connection: Connection{
			ID:        row.ID,
			Name:      row.Name,
			Provider:  ProviderKind(row.Provider),
			CreatedAt: row.CreatedAt,
			Draining:  row.Draining,
		},
		userID:   row.UserID,
		settings: row.Settings,
		sealed:   secrets.Sealed{KeyID: row.SecretKeyID, Ciphertext: row.SecretCiphertext},
	}
}

// ListAllConnectionsForJobs returns every user's connections. It is unscoped on
// purpose and is for the background jobs only.
func (s *Store) ListAllConnectionsForJobs(ctx context.Context) ([]record, error) {
	rows, err := s.queries.ListAllConnectionsForJobs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list connections: %w", err)
	}
	records := make([]record, 0, len(rows))
	for _, row := range rows {
		records = append(records, toRecord(row))
	}
	return records, nil
}

// RecordConnectionCheck saves what the background sync saw of one account. The limit is 0
// for an account without one.
func (s *Store) RecordConnectionCheck(ctx context.Context, id uuid.UUID, ok bool, quota provider.Quota) error {
	err := s.queries.RecordConnectionCheck(ctx, dbgen.RecordConnectionCheckParams{ID: id, CheckOk: ok, UsedBytes: quota.Used, LimitBytes: quota.Limit})
	if err != nil {
		return fmt.Errorf("record connection check: %w", err)
	}
	return nil
}

// ConnectionTotals adds up every user's accounts, for the admin's status page.
func (s *Store) ConnectionTotals(ctx context.Context) (Health, error) {
	row, err := s.queries.GetConnectionTotals(ctx)
	if err != nil {
		return Health{}, fmt.Errorf("total connections: %w", err)
	}
	return Health{Accounts: row.Accounts, UsedBytes: row.UsedBytes}, nil
}

// unreachableRow is an account the last sync couldn't reach.
type unreachableRow struct {
	Settings   []byte
	CheckedAt  time.Time
	OwnerEmail string
}

// ListUnreachableConnections returns accounts the last sync couldn't reach, for
// the admin's status page.
func (s *Store) ListUnreachableConnections(ctx context.Context) ([]unreachableRow, error) {
	rows, err := s.queries.ListUnreachableConnections(ctx)
	if err != nil {
		return nil, fmt.Errorf("list unreachable connections: %w", err)
	}
	unreachable := make([]unreachableRow, 0, len(rows))
	for _, row := range rows {
		unreachable = append(unreachable, unreachableRow{Settings: row.Settings, CheckedAt: row.CheckedAt, OwnerEmail: row.OwnerEmail})
	}
	return unreachable, nil
}

// LockUploadReservations holds until the transaction ends, so that a user's uploads
// take turns choosing an account.
func (s *Store) LockUploadReservations(ctx context.Context, userID uuid.UUID) error {
	if err := s.queries.LockUploadReservationsForOwner(ctx, userID.String()); err != nil {
		return fmt.Errorf("lock upload reservations: %w", err)
	}
	return nil
}

// ReservedBytes returns what a user's unfinished uploads and waiting moves hold, by account.
func (s *Store) ReservedBytes(ctx context.Context, userID uuid.UUID) (map[uuid.UUID]int64, error) {
	rows, err := s.queries.ListReservedBytesForOwner(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("read reservations: %w", err)
	}
	reserved := make(map[uuid.UUID]int64, len(rows))
	for _, row := range rows {
		reserved[row.ConnectionID] = row.Reserved
	}
	return reserved, nil
}

// UploadRouting returns how a user's uploads choose an account. Someone who has never
// set it gets the most free space.
func (s *Store) UploadRouting(ctx context.Context, userID uuid.UUID) (Routing, error) {
	row, err := s.queries.GetUploadRoutingForOwner(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Routing{Mode: RouteMostSpace}, nil
	}
	if err != nil {
		return Routing{}, fmt.Errorf("get upload routing: %w", err)
	}
	routing := Routing{Mode: RoutingMode(row.Mode), Order: row.AccountOrder, Rebalance: row.Rebalance}
	if row.LastConnectionID.Valid {
		routing.Last = &row.LastConnectionID.UUID
	}
	return routing, nil
}

// SetUploadRouting saves how a user's uploads choose an account.
func (s *Store) SetUploadRouting(ctx context.Context, userID uuid.UUID, mode RoutingMode, order []uuid.UUID) error {
	if order == nil {
		order = []uuid.UUID{} // A nil slice would be saved as NULL.
	}
	err := s.queries.SetUploadRoutingForOwner(ctx, dbgen.SetUploadRoutingForOwnerParams{
		UserID:       userID,
		Mode:         string(mode),
		AccountOrder: order,
	})
	if err != nil {
		return fmt.Errorf("set upload routing: %w", err)
	}
	return nil
}

// SetUploadRebalance saves whether a user's nearly full accounts are emptied a little by themselves.
func (s *Store) SetUploadRebalance(ctx context.Context, userID uuid.UUID, on bool) error {
	err := s.queries.SetUploadRebalanceForOwner(ctx, dbgen.SetUploadRebalanceForOwnerParams{UserID: userID, Rebalance: on})
	if err != nil {
		return fmt.Errorf("set upload rebalance: %w", err)
	}
	return nil
}

// RebalancingUsers lists the users who have rebalancing on. Only the background job calls it.
func (s *Store) RebalancingUsers(ctx context.Context) ([]uuid.UUID, error) {
	ids, err := s.queries.ListRebalancingUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list rebalancing users: %w", err)
	}
	return ids, nil
}

// SetLastUploadConnection records the account round robin just used.
func (s *Store) SetLastUploadConnection(ctx context.Context, userID, connectionID uuid.UUID) error {
	err := s.queries.SetLastUploadConnectionForOwner(ctx, dbgen.SetLastUploadConnectionForOwnerParams{
		UserID:           userID,
		LastConnectionID: uuid.NullUUID{UUID: connectionID, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("set last upload connection: %w", err)
	}
	return nil
}

// CreateUploadSession saves an upload, which is what holds its space.
func fileKeyID(r Reservation) string {
	if r.FileKey == nil {
		return ""
	}
	return r.FileKey.KeyID
}

func fileKeyCiphertext(r Reservation) []byte {
	if r.FileKey == nil {
		return nil
	}
	return r.FileKey.Ciphertext
}

func (s *Store) CreateUploadSession(ctx context.Context, userID, connectionID uuid.UUID, r Reservation) error {
	folder := uuid.NullUUID{}
	if r.FolderID != nil {
		folder = uuid.NullUUID{UUID: *r.FolderID, Valid: true}
	}
	err := s.queries.CreateUploadSession(ctx, dbgen.CreateUploadSessionParams{
		ID:            r.ID,
		UserID:        userID,
		ConnectionID:  connectionID,
		FolderID:      folder,
		Name:          r.Name,
		ContentType:   r.ContentType,
		Size:          r.Size,
		LastModified:  r.LastModified,
		Encrypted:     r.FileKey != nil,
		KeyID:         pgtype.Text{String: fileKeyID(r), Valid: r.FileKey != nil},
		KeyCiphertext: fileKeyCiphertext(r),
	})
	if err != nil {
		return fmt.Errorf("create upload: %w", err)
	}
	return nil
}

// partIndex is how a part is stored on a transfer, where -1 is the whole file.
func partIndex(part *int32) int32 {
	if part == nil {
		return -1
	}
	return *part
}

// CreateUploadParts saves where each part of a split upload goes.
func (s *Store) CreateUploadParts(ctx context.Context, userID, uploadID uuid.UUID, parts []ChosenPart) error {
	for i, part := range parts {
		err := s.queries.CreateUploadPart(ctx, dbgen.CreateUploadPartParams{
			ID:           part.ID,
			UploadID:     uploadID,
			PartIndex:    int32(i), //nolint:gosec // A handful of parts.
			UserID:       userID,
			ConnectionID: part.ConnectionID,
			StartOffset:  part.Offset,
			Size:         part.Size,
		})
		if err != nil {
			return fmt.Errorf("create upload part: %w", err)
		}
	}
	err := s.queries.SetUploadSessionPartsForOwner(ctx, dbgen.SetUploadSessionPartsForOwnerParams{UserID: userID, ID: uploadID, Parts: int32(len(parts))}) //nolint:gosec // A handful of parts.
	if err != nil {
		return fmt.Errorf("count upload parts: %w", err)
	}
	return nil
}

// CreateFileTransfer queues a file to move, and reports whether it was. A file that's
// already waiting keeps its place.
func (s *Store) CreateFileTransfer(ctx context.Context, userID, targetID uuid.UUID, file TransferFile, kind string) (bool, error) {
	rows, err := s.queries.CreateFileTransfer(ctx, dbgen.CreateFileTransferParams{
		UserID:             userID,
		FileID:             file.ID,
		SourceConnectionID: file.Source,
		TargetConnectionID: targetID,
		Size:               file.Size,
		Kind:               kind,
		PartIndex:          partIndex(file.Part),
	})
	if err != nil {
		return false, fmt.Errorf("create file transfer: %w", err)
	}
	return rows > 0, nil
}

// DeleteCopyTransfers drops copies queued for these files.
func (s *Store) DeleteCopyTransfers(ctx context.Context, userID uuid.UUID, files []TransferFile) error {
	ids := make([]uuid.UUID, 0, len(files))
	for _, file := range files {
		ids = append(ids, file.ID)
	}
	if err := s.queries.DeleteCopyTransfersForFiles(ctx, dbgen.DeleteCopyTransfersForFilesParams{UserID: userID, FileIds: ids}); err != nil {
		return fmt.Errorf("delete copy transfers: %w", err)
	}
	return nil
}

// SetConnectionDrainingForOwner marks an account as being emptied, or not.
func (s *Store) SetConnectionDrainingForOwner(ctx context.Context, userID, id uuid.UUID, draining bool) error {
	rows, err := s.queries.SetConnectionDrainingForOwner(ctx, dbgen.SetConnectionDrainingForOwnerParams{
		UserID:   userID,
		ID:       id,
		Draining: draining,
	})
	if err != nil {
		return fmt.Errorf("set connection draining: %w", err)
	}
	if rows == 0 {
		return ErrConnectionNotFound
	}
	return nil
}

// CountSharesForConnection counts the public links on files in an account.
func (s *Store) CountSharesForConnection(ctx context.Context, userID, id uuid.UUID) (int64, error) {
	count, err := s.queries.CountSharesForConnection(ctx, dbgen.CountSharesForConnectionParams{UserID: userID, ConnectionID: id})
	if err != nil {
		return 0, fmt.Errorf("count shares: %w", err)
	}
	return count, nil
}
