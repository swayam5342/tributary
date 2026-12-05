package files

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/provider"
	"github.com/swayam5342/tributary/internal/storage"
)

// keepsCopies says whether a folder, or one above it, asks for second copies.
func keepsCopies(path []Folder) bool {
	return slices.ContainsFunc(path, func(f Folder) bool { return f.KeepCopy })
}

// SetFileKeepCopy asks for a second copy of one file in another account, or stops
// asking. The copy itself is made in the background, and one nobody wants is deleted.
func (s *Service) SetFileKeepCopy(ctx context.Context, userID, id uuid.UUID, keep bool) (File, error) {
	record, err := liveFile(ctx, s.store, userID, id)
	if err != nil {
		return File{}, err
	}
	// It's the person's own Drive file, and Tributary has no copy of it to keep.
	if record.External && keep {
		return File{}, ErrExternalFile
	}
	// shortcut: split files can't keep copies yet; copying them part by part comes next.
	if record.Parts > 0 && keep {
		return File{}, ErrSplitFile
	}
	return s.store.SetFileKeepCopyForOwner(ctx, userID, id, keep)
}

// SetFolderKeepCopy asks for second copies of everything in a folder, at any depth,
// including files added later.
func (s *Service) SetFolderKeepCopy(ctx context.Context, userID, id uuid.UUID, keep bool) (Folder, error) {
	if _, err := requireLiveFolder(ctx, s.store, userID, &id); err != nil {
		return Folder{}, err
	}
	return s.store.SetFolderKeepCopyForOwner(ctx, userID, id, keep)
}

// planCopies lets go of copies nothing asks for and queues the ones that are wanted.
// What doesn't fit, or has no other account to go to, is tried again next run.
func (s *Service) planCopies(ctx context.Context) error {
	if err := s.store.ReleaseUnwantedCopies(ctx); err != nil {
		return err
	}
	wanted, err := s.store.FilesWantingCopies(ctx)
	if err != nil {
		return err
	}
	for userID, files := range wanted {
		_, err := s.providers.ReserveTransfers(ctx, userID, storage.TransferRequest{Copy: true, Files: files})
		if errors.Is(err, storage.ErrNoStorage) || errors.Is(err, storage.ErrStorageUnavailable) {
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// makeCopy copies a file to another account and proves it, as a move does, but leaves
// the file where it is. A copy it replaces is deleted afterwards.
func (s *Service) makeCopy(ctx context.Context, t transferRecord) error {
	record, err := s.store.FileForOwner(ctx, t.UserID, t.FileID)
	if errors.Is(err, ErrFileNotFound) {
		return errTransferGone
	}
	if err != nil {
		return err
	}
	if record.ConnectionID != t.SourceConnectionID || record.External {
		return errTransferGone
	}
	from, err := s.providers.Provider(ctx, t.UserID, t.SourceConnectionID)
	if err != nil {
		return failed(failureSource, err)
	}
	to, err := s.providers.Provider(ctx, t.UserID, t.TargetConnectionID)
	if err != nil {
		return failed(failureTarget, err)
	}
	source, err := from.Describe(ctx, record.objectID)
	if errors.Is(err, provider.ErrObjectNotFound) {
		return failed(failureSourceMissing, err)
	}
	if err != nil {
		return failed(failureSource, err)
	}
	parent, err := s.driveFolder(ctx, t.UserID, t.TargetConnectionID, to, record.FolderID)
	if err != nil {
		return failed(failureTarget, err)
	}
	copied, err := s.copyObject(ctx, t, from, to, source, provider.Resumable{
		Name:        record.Name,
		ContentType: storedType(record),
		Parent:      parent,
		Properties:  map[string]string{copyTag: record.objectID},
	})
	if err != nil {
		return err
	}
	if err := checkCopy(ctx, to, source, copied); err != nil {
		return errors.Join(err, discard(ctx, to, copied.ID))
	}
	err = s.store.FinishCopy(ctx, t, record.objectID, copied.ID)
	// As with a move, a copy is only thrown away when the answer is certain.
	if errors.Is(err, errTransferGone) {
		return errors.Join(err, discard(ctx, to, copied.ID))
	}
	return err
}

// copyOf is the record as it reads from the file's second copy, if it has one.
func copyOf(record fileRecord) (fileRecord, bool) {
	if record.CopyConnectionID == nil || record.copyObjectID == "" {
		return fileRecord{}, false
	}
	record.objectID = record.copyObjectID
	return record, true
}
