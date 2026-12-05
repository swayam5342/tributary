package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/provider"
	"github.com/swayam5342/tributary/internal/secrets"
	"github.com/swayam5342/tributary/internal/storage"
)

const (
	// maxChunkBytes bounds one request. Chunks stream, so this isn't about memory:
	// it keeps the work lost to a dropped connection small.
	maxChunkBytes = 64 << 20
	// uploadAbandonedAfter is how long an upload can sit idle. It holds its space on
	// the account until then, so this is shorter than Drive's week.
	uploadAbandonedAfter = 24 * time.Hour
)

// Errors for uploads sent in chunks.
var (
	ErrUploadNotFound = errors.New("upload not found")
	ErrUploadExpired  = errors.New("upload expired")
	ErrInvalidUpload  = errors.New("invalid upload")
	ErrInvalidChunk   = errors.New("invalid chunk")
	ErrOffsetMismatch = errors.New("chunk doesn't start where the upload is")
)

// BeginUploadInput describes a file about to be sent in chunks. An empty file has
// nothing to resume, so it goes through Upload instead.
type BeginUploadInput struct {
	ConnectionID *uuid.UUID
	FolderID     *uuid.UUID
	Name         string
	ContentType  string
	Size         int64
	LastModified int64
	// Busy is the accounts this client already has enough uploads going to.
	Busy []uuid.UUID
}

// UploadSession is an upload sent in chunks, as its owner sees it. File is set once
// it has finished.
type UploadSession struct {
	ID           uuid.UUID
	ConnectionID uuid.UUID
	FolderID     *uuid.UUID
	Name         string
	Size         int64
	Received     int64
	LastModified int64
	CreatedAt    time.Time
	File         *File
	// Encrypted means each piece has to be the length the session says.
	Encrypted bool
	// PartEnd is where the part being sent ends, for a file split across accounts. A
	// piece can't cross it.
	PartEnd int64
}

// BeginUpload chooses an account, holds the space on it, and opens a session.
func (s *Service) BeginUpload(ctx context.Context, userID uuid.UUID, in BeginUploadInput) (UploadSession, error) {
	name, err := cleanName(in.Name)
	if err != nil {
		return UploadSession{}, err
	}
	if in.Size <= 0 {
		return UploadSession{}, ErrInvalidUpload
	}
	path, err := requireLiveFolder(ctx, s.store, userID, in.FolderID)
	if err != nil {
		return UploadSession{}, err
	}
	limit, err := s.store.Settings().MaxUploadBytes(ctx)
	if err != nil {
		return UploadSession{}, err
	}
	if in.Size > limit {
		return UploadSession{}, ErrFileTooLarge
	}

	id := uuid.New()
	contentType := cleanContentType(in.ContentType)
	// The account hears about the stored object, not the file.
	stored := provider.Resumable{Name: name, ContentType: contentType, Size: in.Size}
	var fileKey *secrets.Sealed
	if encryptsNewFiles(path) {
		sealed := s.providers.SealFileKey(newFileKey(), fileKeyContext)
		fileKey = &sealed
		stored.ContentType = sealedContentType
		stored.Size = storedSize(in.Size)
	}
	split, err := s.store.Settings().SplitFilesEnabled(ctx)
	if err != nil {
		return UploadSession{}, err
	}
	chosen, err := s.providers.Reserve(ctx, userID, in.ConnectionID, storage.Reservation{
		ID:           id,
		FolderID:     in.FolderID,
		Name:         name,
		ContentType:  contentType,
		Size:         in.Size,
		LastModified: in.LastModified,
		Busy:         in.Busy,
		FileKey:      fileKey,
		Split:        split,
		StoredSize:   stored.Size,
	})
	if err != nil {
		return UploadSession{}, err
	}
	var partEnd int64
	if len(chosen.Parts) > 0 {
		err = s.beginParts(ctx, userID, id, in.FolderID, stored, chosen.Parts)
		first := chosen.Parts[0]
		partEnd = uploadRecord{UploadSession: UploadSession{Size: in.Size, Encrypted: fileKey != nil}}.plainAt(first.Offset + first.Size)
	} else {
		err = s.beginWhole(ctx, userID, id, in.FolderID, stored, chosen)
	}
	if err != nil {
		// Without an address the reservation only wastes space.
		cleanup, cancel := cleanupContext(ctx)
		defer cancel()
		return UploadSession{}, errors.Join(fmt.Errorf("%w: %w", ErrProviderFailed, err), s.store.DeleteUnfinishedUploadForOwner(cleanup, userID, id))
	}
	return UploadSession{
		ID:           id,
		ConnectionID: chosen.ConnectionID,
		FolderID:     in.FolderID,
		Name:         name,
		Size:         in.Size,
		LastModified: in.LastModified,
		CreatedAt:    time.Now(),
		Encrypted:    fileKey != nil,
		PartEnd:      partEnd,
	}, nil
}

// beginWhole opens the Drive session of an upload stored whole.
func (s *Service) beginWhole(ctx context.Context, userID, id uuid.UUID, folder *uuid.UUID, stored provider.Resumable, chosen storage.Chosen) error {
	parent, err := s.driveFolder(ctx, userID, chosen.ConnectionID, chosen.Provider, folder)
	if err != nil {
		return err
	}
	stored.Parent = parent
	address, err := chosen.Provider.BeginResumable(ctx, stored)
	if err != nil {
		return err
	}
	return s.store.SetUploadSecretForOwner(ctx, userID, id, s.providers.SealUploadSession(id, address))
}

// ListUploads returns a user's unfinished uploads, for picking up after a reload.
func (s *Service) ListUploads(ctx context.Context, userID uuid.UUID) ([]UploadSession, error) {
	records, err := s.store.ListUploadSessionsForOwner(ctx, userID)
	if err != nil {
		return nil, err
	}
	sessions := make([]UploadSession, 0, len(records))
	for _, r := range records {
		sessions = append(sessions, r.UploadSession)
	}
	return sessions, nil
}

// open reaches the account an upload is going to.
func (s *Service) openUpload(ctx context.Context, userID uuid.UUID, r uploadRecord) (provider.Provider, string, error) {
	if r.sealed == nil {
		return nil, "", ErrUploadExpired
	}
	stored, err := s.openAccount(ctx, userID, r.ConnectionID)
	if err != nil {
		return nil, "", err
	}
	address, err := s.providers.OpenUploadSession(r.ID, *r.sealed)
	if err != nil {
		return nil, "", err
	}
	return stored, address, nil
}

// settle saves what the account says about an upload. The account is the only
// one who knows how much it kept, and it may have finished the file even if the
// browser never heard.
func (s *Service) settle(ctx context.Context, userID uuid.UUID, r uploadRecord, stored provider.Provider, state provider.ResumeState, hashed *pieceHash) (UploadSession, error) {
	if state.Object != nil {
		return s.finishUpload(ctx, userID, r, stored, *state.Object, hashed.contentHash())
	}
	received := state.Received
	var hashState []byte
	if r.Encrypted {
		received = plainOffset(state.Received)
		hashState = hashed.stateAt(received, r)
	}
	if err := s.store.SetUploadReceivedForOwner(ctx, userID, r.ID, received, hashState); err != nil {
		return UploadSession{}, err
	}
	session := r.UploadSession
	session.Received = received
	return session, nil
}

func (s *Service) expireUpload(ctx context.Context, userID uuid.UUID, id uuid.UUID) error {
	cleanup, cancel := cleanupContext(ctx)
	defer cancel()
	return errors.Join(ErrUploadExpired, s.store.DeleteUnfinishedUploadForOwner(cleanup, userID, id))
}

// UploadProgress asks the account how far an upload has really got.
func (s *Service) UploadProgress(ctx context.Context, userID, id uuid.UUID) (UploadSession, error) {
	r, err := s.store.UploadSessionForOwner(ctx, userID, id)
	if err != nil {
		return UploadSession{}, err
	}
	if r.File != nil {
		return r.UploadSession, nil
	}
	if r.partCount > 0 {
		return s.partProgress(ctx, userID, r)
	}
	stored, address, err := s.openUpload(ctx, userID, r)
	if errors.Is(err, ErrUploadExpired) {
		return UploadSession{}, s.expireUpload(ctx, userID, id)
	}
	if err != nil {
		return UploadSession{}, err
	}
	total := r.Size
	if r.Encrypted {
		total = storedSize(r.Size)
	}
	state, err := stored.ResumableStatus(ctx, address, total)
	if errors.Is(err, provider.ErrSessionExpired) {
		return UploadSession{}, s.expireUpload(ctx, userID, id)
	}
	if err != nil {
		return UploadSession{}, fmt.Errorf("%w: %w", ErrProviderFailed, err)
	}
	return s.settle(ctx, userID, r, stored, state, nil)
}

func checkChunk(r uploadRecord, offset, length int64) error {
	if offset < 0 || length <= 0 || length > maxChunkBytes || offset+length > r.Size {
		return ErrInvalidChunk
	}
	if r.Encrypted {
		if piece, _ := pieceBytes(r.UploadSession); offset == r.Received && length != piece {
			return ErrInvalidChunk
		}
	} else if offset+length < r.Size && length%provider.ChunkAlignment != 0 {
		return ErrInvalidChunk
	}
	if offset != r.Received {
		return ErrOffsetMismatch
	}
	return nil
}

// PutUploadChunk streams one piece to the account. The result says how much the
// account kept, which is where the next piece has to start.
func (s *Service) PutUploadChunk(ctx context.Context, userID, id uuid.UUID, offset, length int64, body io.Reader) (UploadSession, error) {
	r, err := s.store.UploadSessionForOwner(ctx, userID, id)
	if err != nil {
		return UploadSession{}, err
	}
	if r.File != nil {
		return r.UploadSession, nil
	}
	if err := checkChunk(r, offset, length); err != nil {
		return UploadSession{}, err
	}
	if r.partCount > 0 {
		return s.putPartChunk(ctx, userID, r, offset, length, body)
	}
	stored, address, err := s.openUpload(ctx, userID, r)
	if errors.Is(err, ErrUploadExpired) {
		return UploadSession{}, s.expireUpload(ctx, userID, id)
	}
	if err != nil {
		return UploadSession{}, err
	}
	chunk := provider.Chunk{Offset: offset, Length: length, Total: r.Size, Body: io.LimitReader(body, length)}
	var hashed *pieceHash
	if r.Encrypted {
		if chunk, hashed, err = s.sealChunk(r, chunk); err != nil {
			return UploadSession{}, err
		}
	}
	state, err := stored.PutChunk(ctx, address, chunk)
	if errors.Is(err, provider.ErrSessionExpired) {
		return UploadSession{}, s.expireUpload(ctx, userID, id)
	}
	if err != nil {
		return UploadSession{}, fmt.Errorf("%w: %w", ErrProviderFailed, err)
	}
	return s.settle(ctx, userID, r, stored, state, hashed)
}

// finishUpload records the file. A browser can ask about an upload while its last
// chunk is finishing, so the row is locked and the first one in wins.
func (s *Service) finishUpload(ctx context.Context, userID uuid.UUID, r uploadRecord, stored provider.Provider, object provider.Object, sealedHash string) (UploadSession, error) {
	var finished UploadSession
	err := s.store.InTx(ctx, func(tx *Store) error {
		locked, err := tx.LockUploadSessionForOwner(ctx, userID, r.ID)
		if err != nil {
			return err
		}
		if locked.File != nil {
			finished = locked.UploadSession
			return nil
		}
		record := fileRecord{
			File: File{
				ConnectionID: r.ConnectionID,
				FolderID:     r.FolderID,
				Name:         r.Name,
				Size:         object.Size,
				ContentType:  r.contentType,
			},
			objectID:    object.ID,
			checksum:    object.Checksum,
			contentHash: object.Checksum,
		}
		if r.Encrypted {
			record.Size = r.Size
			record.Encrypted = true
			record.fileKey = r.fileKey
			record.contentHash = sealedHash
		}
		file, err := tx.CreateFile(ctx, userID, record)
		if err != nil {
			return err
		}
		finished = locked.UploadSession
		finished.Received = finished.Size
		finished.File = &file
		return tx.FinishUploadSessionForOwner(ctx, userID, r.ID, file.ID)
	})
	if err != nil {
		// Without a record nothing could ever find this object again.
		cleanup, cancel := cleanupContext(ctx)
		defer cancel()
		return UploadSession{}, errors.Join(err, stored.Delete(cleanup, object.ID))
	}
	return finished, nil
}

// CancelUpload abandons an upload and gives its space back. The account forgets
// the bytes in a week regardless, so a failure to tell it doesn't stop the cancel.
func (s *Service) CancelUpload(ctx context.Context, userID, id uuid.UUID) error {
	r, err := s.store.UploadSessionForOwner(ctx, userID, id)
	if err != nil {
		return err
	}
	if err := s.store.DeleteUnfinishedUploadForOwner(ctx, userID, id); err != nil {
		return err
	}
	s.tellAccountToForget(ctx, userID, r)
	return nil
}

func (s *Service) tellAccountToForget(ctx context.Context, userID uuid.UUID, r uploadRecord) {
	if r.partCount > 0 {
		s.forgetParts(ctx, userID, r)
		return
	}
	stored, address, err := s.openUpload(ctx, userID, r)
	if err != nil {
		return
	}
	cleanup, cancel := cleanupContext(ctx)
	defer cancel()
	_ = stored.CancelResumable(cleanup, address)
}

// CleanupUploads clears uploads nobody has touched for a while, which frees the
// space they held, along with the records of finished ones. The record has to go
// first: it only goes if the upload is still idle, so one that just came back to
// life is left alone.
func (s *Service) CleanupUploads(ctx context.Context) (int, error) {
	cutoff := time.Now().Add(-uploadAbandonedAfter)
	stale, err := s.store.ListStaleUploadSessions(ctx, cutoff)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, r := range stale {
		gone, err := s.store.DeleteStaleUploadSession(ctx, r.ID, cutoff)
		if err != nil {
			return removed, err
		}
		if !gone {
			continue
		}
		removed++
		if r.File == nil {
			s.tellAccountToForget(ctx, r.userID, r)
		}
	}
	return removed, nil
}
