package files

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/swayam5342/tributary/internal/db/dbgen"
	"github.com/swayam5342/tributary/internal/storage"
)

// SetFileKeepCopyForOwner marks a file as wanting a second copy, or not.
func (s *Store) SetFileKeepCopyForOwner(ctx context.Context, userID, id uuid.UUID, keep bool) (File, error) {
	row, err := s.queries.SetFileKeepCopyForOwner(ctx, dbgen.SetFileKeepCopyForOwnerParams{UserID: userID, ID: id, KeepCopy: keep})
	if errors.Is(err, pgx.ErrNoRows) {
		return File{}, ErrFileNotFound
	}
	if err != nil {
		return File{}, fmt.Errorf("set keep copy: %w", err)
	}
	return toRecord(row).File, nil
}

// SetFolderKeepCopyForOwner marks a folder as wanting second copies, or not.
func (s *Store) SetFolderKeepCopyForOwner(ctx context.Context, userID, id uuid.UUID, keep bool) (Folder, error) {
	row, err := s.queries.SetFolderKeepCopyForOwner(ctx, dbgen.SetFolderKeepCopyForOwnerParams{UserID: userID, ID: id, KeepCopy: keep})
	if errors.Is(err, pgx.ErrNoRows) {
		return Folder{}, ErrFolderNotFound
	}
	if err != nil {
		return Folder{}, fmt.Errorf("set folder keep copy: %w", err)
	}
	return toFolder(row), nil
}

// ReleaseUnwantedCopies notes copies nothing asks for any more as owed a delete. It is
// unscoped on purpose and is for the background job only.
func (s *Store) ReleaseUnwantedCopies(ctx context.Context) error {
	if _, err := s.queries.ReleaseUnwantedCopies(ctx); err != nil {
		return fmt.Errorf("release copies: %w", err)
	}
	return nil
}

// FilesWantingCopies returns, by owner, files that want a copy and have no good one. It
// is unscoped on purpose and is for the background job only.
func (s *Store) FilesWantingCopies(ctx context.Context) (map[uuid.UUID][]storage.TransferFile, error) {
	rows, err := s.queries.ListFilesWantingCopies(ctx)
	if err != nil {
		return nil, fmt.Errorf("list files wanting copies: %w", err)
	}
	wanted := make(map[uuid.UUID][]storage.TransferFile)
	for _, row := range rows {
		wanted[row.UserID] = append(wanted[row.UserID], storage.TransferFile{ID: row.ID, Source: row.ConnectionID, Size: row.Size})
	}
	return wanted, nil
}

// FinishCopy points a file at its new copy, in one step with noting that any copy it
// replaces is owed a delete.
func (s *Store) FinishCopy(ctx context.Context, t transferRecord, object, copyObject string) error {
	return s.InTx(ctx, func(tx *Store) error {
		rows, err := tx.queries.DeleteFileTransfer(ctx, t.ID)
		if err != nil {
			return fmt.Errorf("finish copy: %w", err)
		}
		if rows == 0 {
			return errTransferGone
		}
		old, err := tx.queries.SetFileCopyForOwner(ctx, dbgen.SetFileCopyForOwnerParams{
			UserID:           t.UserID,
			ID:               t.FileID,
			ConnectionID:     t.SourceConnectionID,
			ObjectID:         object,
			CopyConnectionID: t.TargetConnectionID,
			CopyObjectID:     copyObject,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errTransferGone
		}
		if err != nil {
			return fmt.Errorf("save copy: %w", err)
		}
		if !old.OldConnectionID.Valid || !old.OldObjectID.Valid {
			return nil
		}
		err = tx.queries.CreatePendingRemoval(ctx, dbgen.CreatePendingRemovalParams{
			UserID:       t.UserID,
			ConnectionID: old.OldConnectionID.UUID,
			ObjectID:     old.OldObjectID.String,
		})
		if err != nil {
			return fmt.Errorf("note old copy: %w", err)
		}
		return nil
	})
}

// releaseFileCopy lets a file's copy go and notes it for deletion. With connectionID
// set, only a copy in that account goes.
func (s *Store) releaseFileCopy(ctx context.Context, userID, id uuid.UUID, connectionID *uuid.UUID) error {
	params := dbgen.ReleaseFileCopyForOwnerParams{UserID: userID, ID: id}
	if connectionID != nil {
		params.ConnectionID = uuid.NullUUID{UUID: *connectionID, Valid: true}
	}
	if err := s.queries.ReleaseFileCopyForOwner(ctx, params); err != nil {
		return fmt.Errorf("release copy: %w", err)
	}
	return nil
}

// CopiesForConnection lists the copies an account holds, by object, which a sync must
// neither import nor treat as files.
func (s *Store) CopiesForConnection(ctx context.Context, userID, connectionID uuid.UUID) (map[string]heldCopy, error) {
	rows, err := s.queries.ListCopiesForConnection(ctx, dbgen.ListCopiesForConnectionParams{
		UserID:           userID,
		CopyConnectionID: uuid.NullUUID{UUID: connectionID, Valid: true},
	})
	if err != nil {
		return nil, fmt.Errorf("list copies: %w", err)
	}
	copies := make(map[string]heldCopy, len(rows))
	for _, row := range rows {
		copies[row.CopyObjectID] = heldCopy{fileID: row.ID, of: row.ObjectID}
	}
	return copies, nil
}

// ForgetFileCopy drops a copy that's gone from its account, if the file still points at
// that one.
func (s *Store) ForgetFileCopy(ctx context.Context, userID, id, connectionID uuid.UUID, objectID string) error {
	_, err := s.queries.ForgetFileCopyForOwner(ctx, dbgen.ForgetFileCopyForOwnerParams{
		UserID:           userID,
		ID:               id,
		CopyConnectionID: uuid.NullUUID{UUID: connectionID, Valid: true},
		CopyObjectID:     pgtype.Text{String: objectID, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("forget copy: %w", err)
	}
	return nil
}

// CountFilesWithoutCopies says how many of a user's files want a copy and have none yet.
func (s *Store) CountFilesWithoutCopies(ctx context.Context, userID uuid.UUID) (int64, error) {
	count, err := s.queries.CountFilesWantingCopiesForOwner(ctx, userID)
	if err != nil {
		return 0, fmt.Errorf("count files without copies: %w", err)
	}
	return count, nil
}

// PromoteFileCopy makes a file's copy the file, if the file still points at an object
// that's gone. False means there was no copy to carry on from.
func (s *Store) PromoteFileCopy(ctx context.Context, userID, id, connectionID uuid.UUID, objectID string) (bool, error) {
	promoted, err := s.queries.PromoteFileCopyForObjectForOwner(ctx, dbgen.PromoteFileCopyForObjectForOwnerParams{
		UserID:       userID,
		ID:           id,
		ConnectionID: connectionID,
		ObjectID:     objectID,
	})
	if err != nil {
		return false, fmt.Errorf("promote copy: %w", err)
	}
	return promoted > 0, nil
}
