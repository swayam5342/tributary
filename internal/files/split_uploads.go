package files

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/provider"
	"github.com/swayam5342/tributary/internal/storage"
)

// splitPieceBytes is what a browser is asked to send of a plain split upload, so a piece
// never runs past the end of a part. It's what a browser sends anyway.
const splitPieceBytes = 8 << 20

// plainAt turns a place in the stored bytes into a place in the file.
func (r uploadRecord) plainAt(stored int64) int64 {
	if !r.Encrypted {
		return stored
	}
	if stored >= storedSize(r.Size) {
		return r.Size
	}
	return plainOffset(stored)
}

// currentPart is the first part that hasn't finished, or -1.
func (r uploadRecord) currentPart() int {
	for i, part := range r.parts {
		if part.objectID == "" {
			return i
		}
	}
	return -1
}

// partEnd is where in the file the part being sent ends, or 0 if it isn't split.
func (r uploadRecord) partEnd() int64 {
	i := r.currentPart()
	if i < 0 {
		return 0
	}
	return r.plainAt(r.parts[i].offset + r.parts[i].size)
}

// pieceBytes is how long the next piece has to be, if the server cares. An encrypted
// piece is a whole number of frames, and no piece of a split upload crosses into the
// next part.
func pieceBytes(s UploadSession) (int64, bool) {
	if s.File != nil || s.Received >= s.Size {
		return 0, false
	}
	switch {
	case s.Encrypted && s.PartEnd > 0:
		return min(nextSealedPiece(s.Received, s.Size), s.PartEnd-s.Received), true
	case s.Encrypted:
		return nextSealedPiece(s.Received, s.Size), true
	case s.PartEnd > 0:
		return min(splitPieceBytes, s.PartEnd-s.Received), true
	}
	return 0, false
}

// beginParts opens a Drive session for each part of a split upload. Each part is named
// and tagged so it can be found and put back with the others after a lost database.
func (s *Service) beginParts(ctx context.Context, userID uuid.UUID, id uuid.UUID, folder *uuid.UUID, stored provider.Resumable, parts []storage.ChosenPart) error {
	type started struct {
		provider provider.Provider
		address  string
	}
	var opened []started
	err := func() error {
		for i, part := range parts {
			parent, err := s.driveFolder(ctx, userID, part.ConnectionID, part.Provider, folder)
			if err != nil {
				return err
			}
			address, err := part.Provider.BeginResumable(ctx, provider.Resumable{
				Name:        partName(stored.Name, i, len(parts)),
				ContentType: stored.ContentType,
				Size:        part.Size,
				Parent:      parent,
				Properties:  partTags(id, i, len(parts), part.Offset, stored.Size),
			})
			if err != nil {
				return err
			}
			opened = append(opened, started{part.Provider, address})
			if err := s.store.SetUploadPartSecretForOwner(ctx, userID, part.ID, s.providers.SealUploadSession(part.ID, address)); err != nil {
				return err
			}
		}
		// The session's own address marks it as started, which is what lists it.
		return s.store.SetUploadSecretForOwner(ctx, userID, id, s.providers.SealUploadSession(id, opened[0].address))
	}()
	if err != nil {
		cleanup, cancel := cleanupContext(ctx)
		defer cancel()
		for _, session := range opened {
			_ = session.provider.CancelResumable(cleanup, session.address)
		}
	}
	return err
}

// openPart reaches the account a part is going to.
func (s *Service) openPart(ctx context.Context, userID uuid.UUID, r uploadRecord, part uploadPart) (provider.Provider, string, error) {
	// A part goes with its account, and without it the upload can't finish.
	if len(r.parts) != r.partCount || part.sealed == nil {
		return nil, "", ErrUploadExpired
	}
	stored, err := s.openAccount(ctx, userID, part.connectionID)
	if err != nil {
		return nil, "", err
	}
	address, err := s.providers.OpenUploadSession(part.id, *part.sealed)
	if err != nil {
		return nil, "", err
	}
	return stored, address, nil
}

// putPartChunk sends a piece to the part it falls in. Anything past the end of that part
// isn't read: the answer says where the next piece starts, which is the next part.
func (s *Service) putPartChunk(ctx context.Context, userID uuid.UUID, r uploadRecord, offset, length int64, body io.Reader) (UploadSession, error) {
	i := r.currentPart()
	if i < 0 {
		return s.finishSplitUpload(ctx, userID, r, "")
	}
	part := r.parts[i]
	stored, address, err := s.openPart(ctx, userID, r, part)
	if errors.Is(err, ErrUploadExpired) {
		return UploadSession{}, s.expireUpload(ctx, userID, r.ID)
	}
	if err != nil {
		return UploadSession{}, err
	}
	length = min(length, r.partEnd()-offset)
	chunk := provider.Chunk{Offset: offset, Length: length, Total: r.Size, Body: io.LimitReader(body, length)}
	var hashed *pieceHash
	if r.Encrypted {
		if chunk, hashed, err = s.sealChunk(r, chunk); err != nil {
			return UploadSession{}, err
		}
	} else {
		// The account only knows its own part, so the file's hash is kept here.
		hashed = &pieceHash{sum: resumeHash(r, offset), end: offset + length}
		if hashed.sum != nil {
			chunk.Body = io.TeeReader(chunk.Body, hashed.sum)
		}
	}
	chunk.Offset -= part.offset
	chunk.Total = part.size
	state, err := stored.PutChunk(ctx, address, chunk)
	if errors.Is(err, provider.ErrSessionExpired) {
		return UploadSession{}, s.expireUpload(ctx, userID, r.ID)
	}
	if err != nil {
		return UploadSession{}, fmt.Errorf("%w: %w", ErrProviderFailed, err)
	}
	return s.settlePart(ctx, userID, r, i, state, hashed)
}

// partProgress asks the account of the part being sent how far it has got.
func (s *Service) partProgress(ctx context.Context, userID uuid.UUID, r uploadRecord) (UploadSession, error) {
	i := r.currentPart()
	if i < 0 {
		return s.finishSplitUpload(ctx, userID, r, "")
	}
	stored, address, err := s.openPart(ctx, userID, r, r.parts[i])
	if errors.Is(err, ErrUploadExpired) {
		return UploadSession{}, s.expireUpload(ctx, userID, r.ID)
	}
	if err != nil {
		return UploadSession{}, err
	}
	state, err := stored.ResumableStatus(ctx, address, r.parts[i].size)
	if errors.Is(err, provider.ErrSessionExpired) {
		return UploadSession{}, s.expireUpload(ctx, userID, r.ID)
	}
	if err != nil {
		return UploadSession{}, fmt.Errorf("%w: %w", ErrProviderFailed, err)
	}
	return s.settlePart(ctx, userID, r, i, state, nil)
}

// settlePart saves what a part's account says. A finished part is recorded straight
// away, and the last one finishes the file.
func (s *Service) settlePart(ctx context.Context, userID uuid.UUID, r uploadRecord, i int, state provider.ResumeState, hashed *pieceHash) (UploadSession, error) {
	part := r.parts[i]
	stored := part.offset + state.Received
	if state.Object != nil {
		if err := s.store.FinishUploadPartForOwner(ctx, userID, part.id, *state.Object); err != nil {
			return UploadSession{}, err
		}
		r.parts[i].objectID = state.Object.ID
		r.parts[i].checksum = state.Object.Checksum
		if i == len(r.parts)-1 {
			return s.finishSplitUpload(ctx, userID, r, hashed.contentHash())
		}
		stored = part.offset + part.size
	}
	received := r.plainAt(stored)
	hashState := hashed.stateAt(received, r)
	if err := s.store.SetUploadReceivedForOwner(ctx, userID, r.ID, received, hashState); err != nil {
		return UploadSession{}, err
	}
	session := r.UploadSession
	session.Received = received
	session.PartEnd = r.partEnd()
	return session, nil
}

// finishSplitUpload records a split file once every part has finished. If saving fails,
// the parts stay with the upload, so asking again finishes it, and abandoning it notes
// them for removal.
func (s *Service) finishSplitUpload(ctx context.Context, userID uuid.UUID, r uploadRecord, contentHash string) (UploadSession, error) {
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
		if locked.currentPart() >= 0 || len(locked.parts) != locked.partCount {
			return ErrUploadExpired
		}
		first := locked.parts[0]
		record := fileRecord{
			File: File{
				ConnectionID: first.connectionID,
				FolderID:     r.FolderID,
				Name:         r.Name,
				Size:         r.Size,
				ContentType:  r.contentType,
				Encrypted:    r.Encrypted,
			},
			objectID:    first.objectID,
			checksum:    first.checksum,
			contentHash: contentHash,
			fileKey:     r.fileKey,
		}
		file, err := tx.CreateFile(ctx, userID, record)
		if err != nil {
			return err
		}
		parts := make([]filePart, 0, len(locked.parts))
		for _, part := range locked.parts {
			parts = append(parts, filePart{Index: part.index, ConnectionID: part.connectionID, objectID: part.objectID, Offset: part.offset, Size: part.size, checksum: part.checksum})
		}
		if err := tx.SetFileParts(ctx, userID, file.ID, r.ID, parts); err != nil {
			return err
		}
		file.Parts = len(parts)
		finished = locked.UploadSession
		finished.Received = finished.Size
		finished.PartEnd = 0
		finished.File = &file
		return tx.FinishUploadSessionForOwner(ctx, userID, r.ID, file.ID)
	})
	if errors.Is(err, ErrUploadExpired) {
		return UploadSession{}, s.expireUpload(ctx, userID, r.ID)
	}
	return finished, err
}

// forgetParts tells each account to drop its part's session. Parts that finished are
// noted for removal when the upload's record goes.
func (s *Service) forgetParts(ctx context.Context, userID uuid.UUID, r uploadRecord) {
	cleanup, cancel := cleanupContext(ctx)
	defer cancel()
	for _, part := range r.parts {
		if part.objectID != "" || part.sealed == nil {
			continue
		}
		stored, address, err := s.openPart(ctx, userID, uploadRecord{parts: r.parts, partCount: len(r.parts)}, part)
		if err == nil {
			_ = stored.CancelResumable(cleanup, address)
		}
	}
}
