package files

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/db/dbgen"
)

// FilePartsForOwner lists a split file's parts in order.
func (s *Store) FilePartsForOwner(ctx context.Context, userID, fileID uuid.UUID) ([]filePart, error) {
	rows, err := s.queries.ListFilePartsForOwner(ctx, dbgen.ListFilePartsForOwnerParams{UserID: userID, FileID: fileID})
	if err != nil {
		return nil, fmt.Errorf("list file parts: %w", err)
	}
	parts := make([]filePart, 0, len(rows))
	for _, row := range rows {
		parts = append(parts, filePart{
			Index:        int(row.PartIndex),
			ConnectionID: row.ConnectionID,
			objectID:     row.ObjectID,
			Offset:       row.StartOffset,
			Size:         row.Size,
			checksum:     row.Checksum,

			copyConnectionID: row.CopyConnectionID,
			copyObjectID:     row.CopyObjectID.String,
		})
	}
	return parts, nil
}

// SetFileParts records a new file's parts, in the same transaction as the file.
func (s *Store) SetFileParts(ctx context.Context, userID, fileID, splitID uuid.UUID, parts []filePart) error {
	err := s.queries.SetFileSplitForOwner(ctx, dbgen.SetFileSplitForOwnerParams{
		UserID:  userID,
		ID:      fileID,
		Parts:   int32(len(parts)), //nolint:gosec // A handful of parts.
		SplitID: uuid.NullUUID{UUID: splitID, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("mark file split: %w", err)
	}
	for _, part := range parts {
		err := s.queries.CreateFilePart(ctx, dbgen.CreateFilePartParams{
			FileID:       fileID,
			PartIndex:    int32(part.Index), //nolint:gosec // A handful of parts.
			UserID:       userID,
			ConnectionID: part.ConnectionID,
			ObjectID:     part.objectID,
			StartOffset:  part.Offset,
			Size:         part.Size,
			Checksum:     part.checksum,
		})
		if err != nil {
			return fmt.Errorf("record file part: %w", err)
		}
	}
	return nil
}

// partOnConnection is a part of a split file that's in one account.
type partOnConnection struct {
	fileID   uuid.UUID
	index    int
	objectID string
	size     int64
	record   fileRecord
}

// PartsOnConnectionForOwner lists the parts of split files in one account.
func (s *Store) PartsOnConnectionForOwner(ctx context.Context, userID, connectionID uuid.UUID) ([]partOnConnection, error) {
	rows, err := s.queries.ListPartsOnConnectionForOwner(ctx, dbgen.ListPartsOnConnectionForOwnerParams{UserID: userID, ConnectionID: connectionID})
	if err != nil {
		return nil, fmt.Errorf("list parts: %w", err)
	}
	parts := make([]partOnConnection, 0, len(rows))
	for _, row := range rows {
		parts = append(parts, partOnConnection{
			fileID:   row.FileID,
			index:    int(row.PartIndex),
			objectID: row.ObjectID,
			size:     row.Size,
			record:   fileRecord{File: File{ID: row.FileID, Name: row.Name, Size: row.FileSize, TrashedAt: row.TrashedAt}},
		})
	}
	return parts, nil
}

// DeleteFileForPart removes a split file whose part this object was, if it still is.
func (s *Store) DeleteFileForPart(ctx context.Context, userID, fileID, connectionID uuid.UUID, objectID string) error {
	rows, err := s.queries.DeleteFileForPartObjectForOwner(ctx, dbgen.DeleteFileForPartObjectForOwnerParams{
		UserID:       userID,
		ID:           fileID,
		ConnectionID: connectionID,
		ObjectID:     objectID,
	})
	if err != nil {
		return fmt.Errorf("delete split file: %w", err)
	}
	if rows == 0 {
		return ErrFileNotFound
	}
	return nil
}

// strayPart is a part a sync found with no record.
type strayPart struct {
	connectionID uuid.UUID
	objectID     string
	info         partInfo
	size         int64
	name         string
	contentType  string
	checksum     string
	folderID     *uuid.UUID
}

// ReplaceStrayParts sets what a sync of one account found, in place of what the last
// one did.
func (s *Store) ReplaceStrayParts(ctx context.Context, userID, connectionID uuid.UUID, strays []strayPart) error {
	return s.InTx(ctx, func(tx *Store) error {
		err := tx.queries.DeleteStrayPartsForConnection(ctx, dbgen.DeleteStrayPartsForConnectionParams{UserID: userID, ConnectionID: connectionID})
		if err != nil {
			return fmt.Errorf("clear stray parts: %w", err)
		}
		for _, stray := range strays {
			err := tx.queries.AddStrayPart(ctx, dbgen.AddStrayPartParams{
				UserID:       userID,
				ConnectionID: connectionID,
				ObjectID:     stray.objectID,
				SplitID:      stray.info.splitID,
				PartIndex:    int32(stray.info.index), //nolint:gosec // Checked against the count.
				PartCount:    int32(stray.info.count), //nolint:gosec // From a tag Tributary wrote.
				StartOffset:  stray.info.offset,
				Size:         stray.size,
				TotalSize:    stray.info.total,
				Name:         stray.name,
				ContentType:  stray.contentType,
				Checksum:     stray.checksum,
				FolderID:     nullable(stray.folderID),
			})
			if err != nil {
				return fmt.Errorf("save stray part: %w", err)
			}
		}
		return nil
	})
}

// CompleteStrayGroups lists the split files whose every part has been found.
func (s *Store) CompleteStrayGroups(ctx context.Context, userID uuid.UUID) ([]uuid.UUID, error) {
	ids, err := s.queries.ListCompleteStrayGroupsForOwner(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list stray groups: %w", err)
	}
	return ids, nil
}

// StrayGroup lists the parts found of one split file, one for each place.
func (s *Store) StrayGroup(ctx context.Context, userID, splitID uuid.UUID) ([]strayPart, error) {
	rows, err := s.queries.ListStrayPartsForOwner(ctx, dbgen.ListStrayPartsForOwnerParams{UserID: userID, SplitID: splitID})
	if err != nil {
		return nil, fmt.Errorf("list stray parts: %w", err)
	}
	parts := make([]strayPart, 0, len(rows))
	for _, row := range rows {
		parts = append(parts, strayPart{
			connectionID: row.ConnectionID,
			objectID:     row.ObjectID,
			info:         partInfo{splitID: row.SplitID, index: int(row.PartIndex), count: int(row.PartCount), offset: row.StartOffset, total: row.TotalSize},
			size:         row.Size,
			name:         row.Name,
			contentType:  row.ContentType,
			checksum:     row.Checksum,
			folderID:     pointer(row.FolderID),
		})
	}
	return parts, nil
}

// DeleteStrayGroup forgets the parts found of one split file.
func (s *Store) DeleteStrayGroup(ctx context.Context, userID, splitID uuid.UUID) error {
	if err := s.queries.DeleteStrayGroupForOwner(ctx, dbgen.DeleteStrayGroupForOwnerParams{UserID: userID, SplitID: splitID}); err != nil {
		return fmt.Errorf("delete stray parts: %w", err)
	}
	return nil
}
