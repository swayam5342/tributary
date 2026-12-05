package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/provider"
)

// A file no one account has room for can be split into parts, each stored whole in one
// account, when the admin allows it. Each part is tagged in Drive with which file it
// belongs to and where it goes, which is how a sync puts a file back together after the
// database is lost.

// partTag is the private Drive tag on every part.
const partTag = "tributary_part"

// ErrSplitFile means a split file can't do something a file stored whole can, such as
// get a Google link, which needs one object.
var ErrSplitFile = errors.New("file is split across accounts")

// filePart is one part of a split file. Offset and Size are of the stored bytes.
type filePart struct {
	Index        int
	ConnectionID uuid.UUID
	objectID     string
	Offset       int64
	Size         int64
	checksum     string
	// copyConnectionID and copyObjectID are the part's second copy, if it has one.
	copyConnectionID uuid.NullUUID
	copyObjectID     string
}

// partInfo is what a part's tag says.
type partInfo struct {
	splitID uuid.UUID
	index   int
	count   int
	offset  int64
	total   int64
}

// partTags is what a part is tagged with: its file, its place, the number of parts,
// where it starts, and the size of the whole.
func partTags(splitID uuid.UUID, index, count int, offset, total int64) map[string]string {
	return map[string]string{partTag: fmt.Sprintf("%s/%d/%d/%d/%d", splitID, index, count, offset, total)}
}

func parsePartTag(properties map[string]string) (partInfo, bool) {
	fields := strings.Split(properties[partTag], "/")
	if len(fields) != 5 {
		return partInfo{}, false
	}
	splitID, err := uuid.Parse(fields[0])
	if err != nil {
		return partInfo{}, false
	}
	numbers := make([]int64, 4)
	for i, field := range fields[1:] {
		// The index and count become ints, so they're held to 32 bits, which an int always fits.
		bits := 64
		if i < 2 {
			bits = 32
		}
		if numbers[i], err = strconv.ParseInt(field, 10, bits); err != nil || numbers[i] < 0 {
			return partInfo{}, false
		}
	}
	info := partInfo{splitID: splitID, index: int(numbers[0]), count: int(numbers[1]), offset: numbers[2], total: numbers[3]}
	if info.index >= info.count || info.offset >= info.total {
		return partInfo{}, false
	}
	return info, true
}

// partName is what a part is called in Drive, so a person looking there can tell.
func partName(name string, index, count int) string {
	return fmt.Sprintf("%s (part %d of %d)", name, index+1, count)
}

// wholeName undoes partName.
func wholeName(stored string, index, count int) string {
	return strings.TrimSuffix(stored, fmt.Sprintf(" (part %d of %d)", index+1, count))
}

// driveObject is one object of a file in Drive: the whole file, or one of its parts.
type driveObject struct {
	connectionID uuid.UUID
	id           string
	// part is the part's index, or -1 for a file stored whole.
	part int
}

// name is what this object of a file called name is called in Drive.
func (o driveObject) name(name string, parts int) string {
	if o.part < 0 {
		return name
	}
	return partName(name, o.part, parts)
}

// objectsOf lists a file's objects in Drive.
func (s *Service) objectsOf(ctx context.Context, userID uuid.UUID, record fileRecord) ([]driveObject, error) {
	if record.Parts == 0 {
		return []driveObject{{connectionID: record.ConnectionID, id: record.objectID, part: -1}}, nil
	}
	parts, err := s.store.FilePartsForOwner(ctx, userID, record.ID)
	if err != nil {
		return nil, err
	}
	objects := make([]driveObject, 0, len(parts))
	for _, part := range parts {
		objects = append(objects, driveObject{connectionID: part.ConnectionID, id: part.objectID, part: part.Index})
	}
	return objects, nil
}

// getter reads a file's stored bytes, or the span of them in rng.
type getter func(ctx context.Context, rng *provider.ByteRange) (io.ReadCloser, error)

// partsGetter reads a split file's stored bytes as one stream. Only the parts a range
// touches are opened, one at a time, so memory stays flat however many there are.
func (s *Service) partsGetter(ctx context.Context, userID uuid.UUID, record fileRecord) (getter, error) {
	parts, err := s.store.FilePartsForOwner(ctx, userID, record.ID)
	if err != nil {
		return nil, err
	}
	if len(parts) != record.Parts {
		return nil, ErrObjectMissing
	}
	return func(ctx context.Context, rng *provider.ByteRange) (io.ReadCloser, error) {
		last := parts[len(parts)-1]
		span := provider.ByteRange{Start: 0, End: last.Offset + last.Size - 1}
		if rng != nil {
			span = *rng
		}
		reader := &partsReader{ctx: ctx, open: s.providers.Provider, userID: userID}
		for _, part := range parts {
			start, end := max(span.Start, part.Offset), min(span.End, part.Offset+part.Size-1)
			if start > end {
				continue
			}
			reader.pending = append(reader.pending, partSpan{part: part, rng: provider.ByteRange{Start: start - part.Offset, End: end - part.Offset}})
		}
		// The first is opened now, so that a part that's gone is an error to answer with
		// rather than a stream that breaks.
		if err := reader.next(); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return reader, nil
	}, nil
}

type partSpan struct {
	part filePart
	rng  provider.ByteRange
}

// partsReader reads one part after another.
type partsReader struct {
	ctx     context.Context
	open    func(ctx context.Context, userID, connectionID uuid.UUID) (provider.Provider, error)
	userID  uuid.UUID
	pending []partSpan
	current io.ReadCloser
}

func (r *partsReader) next() error {
	if len(r.pending) == 0 {
		return io.EOF
	}
	span := r.pending[0]
	r.pending = r.pending[1:]
	var err error
	r.current, err = r.get(span.part.ConnectionID, span.part.objectID, span.rng)
	// A part whose account fails or has lost it is read from its copy, as a whole file is.
	if err != nil && span.part.copyConnectionID.Valid && span.part.copyObjectID != "" {
		if copied, copyErr := r.get(span.part.copyConnectionID.UUID, span.part.copyObjectID, span.rng); copyErr == nil {
			r.current, err = copied, nil
		}
	}
	return err
}

func (r *partsReader) get(connectionID uuid.UUID, objectID string, rng provider.ByteRange) (io.ReadCloser, error) {
	stored, err := r.open(r.ctx, r.userID, connectionID)
	if err != nil {
		return nil, err
	}
	return stored.Get(r.ctx, objectID, &rng)
}

func (r *partsReader) Read(p []byte) (int, error) {
	for {
		if r.current == nil {
			if err := r.next(); err != nil {
				return 0, err
			}
		}
		n, err := r.current.Read(p)
		if errors.Is(err, io.EOF) {
			_ = r.current.Close()
			r.current = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (r *partsReader) Close() error {
	if r.current == nil {
		return nil
	}
	return r.current.Close()
}

// movePart copies one part of a split file to another account, proves it, and only then
// points the file at it, as a move of a whole file does.
func (s *Service) movePart(ctx context.Context, t transferRecord) error {
	record, err := s.store.FileForOwner(ctx, t.UserID, t.FileID)
	if errors.Is(err, ErrFileNotFound) {
		return errTransferGone
	}
	if err != nil {
		return err
	}
	parts, err := s.store.FilePartsForOwner(ctx, t.UserID, t.FileID)
	if err != nil {
		return err
	}
	if t.Part >= len(parts) || parts[t.Part].ConnectionID != t.SourceConnectionID {
		return errTransferGone
	}
	part, last := parts[t.Part], parts[len(parts)-1]
	from, err := s.providers.Provider(ctx, t.UserID, t.SourceConnectionID)
	if err != nil {
		return failed(failureSource, err)
	}
	to, err := s.providers.Provider(ctx, t.UserID, t.TargetConnectionID)
	if err != nil {
		return failed(failureTarget, err)
	}
	source, err := from.Describe(ctx, part.objectID)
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
		Name:        partName(record.Name, part.Index, len(parts)),
		ContentType: storedType(record),
		Parent:      parent,
		Properties:  partTags(record.splitID, part.Index, len(parts), part.Offset, last.Offset+last.Size),
	})
	if err != nil {
		return err
	}
	if err := checkCopy(ctx, to, source, copied); err != nil {
		return errors.Join(err, discard(ctx, to, copied.ID))
	}
	err = s.store.FinishPartTransfer(ctx, t, part.objectID, copied.ID)
	if errors.Is(err, errTransferGone) {
		return errors.Join(err, discard(ctx, to, copied.ID))
	}
	return err
}

// makePartCopy copies one part of a split file to an account other than the part's own,
// and proves it, as a copy of a whole file is made. The copy carries the part's own tag
// as well as the copy's, so after a lost database it can stand in for a part that's gone.
func (s *Service) makePartCopy(ctx context.Context, t transferRecord) error {
	record, err := s.store.FileForOwner(ctx, t.UserID, t.FileID)
	if errors.Is(err, ErrFileNotFound) {
		return errTransferGone
	}
	if err != nil {
		return err
	}
	parts, err := s.store.FilePartsForOwner(ctx, t.UserID, t.FileID)
	if err != nil {
		return err
	}
	if t.Part >= len(parts) || parts[t.Part].ConnectionID != t.SourceConnectionID {
		return errTransferGone
	}
	part, last := parts[t.Part], parts[len(parts)-1]
	from, err := s.providers.Provider(ctx, t.UserID, t.SourceConnectionID)
	if err != nil {
		return failed(failureSource, err)
	}
	to, err := s.providers.Provider(ctx, t.UserID, t.TargetConnectionID)
	if err != nil {
		return failed(failureTarget, err)
	}
	source, err := from.Describe(ctx, part.objectID)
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
	tags := partTags(record.splitID, part.Index, len(parts), part.Offset, last.Offset+last.Size)
	tags[copyTag] = part.objectID
	copied, err := s.copyObject(ctx, t, from, to, source, provider.Resumable{
		Name:        partName(record.Name, part.Index, len(parts)),
		ContentType: storedType(record),
		Parent:      parent,
		Properties:  tags,
	})
	if err != nil {
		return err
	}
	if err := checkCopy(ctx, to, source, copied); err != nil {
		return errors.Join(err, discard(ctx, to, copied.ID))
	}
	err = s.store.FinishPartCopy(ctx, t, part.objectID, copied.ID)
	if errors.Is(err, errTransferGone) {
		return errors.Join(err, discard(ctx, to, copied.ID))
	}
	return err
}

// assembleStrays brings back every split file whose parts have all been found, from
// whichever accounts they're in, and says how many it brought back.
func (s *Service) assembleStrays(ctx context.Context, userID uuid.UUID) (int, error) {
	groups, err := s.store.CompleteStrayGroups(ctx, userID)
	if err != nil {
		return 0, err
	}
	added := 0
	for _, splitID := range groups {
		parts, err := s.store.StrayGroup(ctx, userID, splitID)
		if err != nil {
			return added, err
		}
		record, ok, err := s.strayRecord(ctx, userID, parts)
		if err != nil {
			return added, err
		}
		err = s.store.InTx(ctx, func(tx *Store) error {
			if ok {
				file, err := tx.CreateFile(ctx, userID, record)
				if err != nil {
					return err
				}
				recorded := make([]filePart, 0, len(parts))
				for _, part := range parts {
					recorded = append(recorded, filePart{Index: part.info.index, ConnectionID: part.connectionID, objectID: part.objectID, Offset: part.info.offset, Size: part.size, checksum: part.checksum})
				}
				if err := tx.SetFileParts(ctx, userID, file.ID, splitID, recorded); err != nil {
					return err
				}
				added++
			}
			return tx.DeleteStrayGroup(ctx, userID, splitID)
		})
		if err != nil {
			return added, err
		}
	}
	return added, nil
}

// strayRecord works out the file a set of parts makes. False means they don't make one:
// they don't join up, or one of them is already recorded.
func (s *Service) strayRecord(ctx context.Context, userID uuid.UUID, parts []strayPart) (fileRecord, bool, error) {
	first := parts[0]
	offset := int64(0)
	for i, part := range parts {
		if part.info.index != i || part.info.offset != offset || part.info.total != first.info.total {
			return fileRecord{}, false, nil
		}
		recorded, err := s.store.IsObjectRecorded(ctx, part.connectionID, part.objectID)
		if err != nil || recorded {
			return fileRecord{}, false, err
		}
		offset += part.size
	}
	if offset != first.info.total {
		return fileRecord{}, false, nil
	}
	record := fileRecord{
		File: File{
			ConnectionID: first.connectionID,
			FolderID:     first.folderID,
			Name:         importedName(wholeName(first.name, 0, first.info.count)),
			Size:         first.info.total,
			ContentType:  cleanContentType(first.contentType),
		},
		objectID: first.objectID,
		checksum: first.checksum,
	}
	if first.contentType != sealedContentType {
		return record, true, nil
	}
	// The key is in the first part's header, as it is at the start of any encrypted file.
	stored, err := s.providers.Provider(ctx, userID, first.connectionID)
	if err != nil {
		return fileRecord{}, false, fmt.Errorf("%w: %w", ErrProviderFailed, err)
	}
	key, contentType, err := readSealedHeader(ctx, stored, first.objectID)
	if errors.Is(err, errNotSealed) {
		return record, true, nil
	}
	if err != nil {
		return fileRecord{}, false, fmt.Errorf("%w: %w", ErrProviderFailed, err)
	}
	record.Encrypted = true
	record.ContentType = cleanContentType(contentType)
	record.Size = plainSize(first.info.total)
	record.fileKey = &key
	return record, true, nil
}

// removeGoneParts removes split files with a part that's gone from this account, and
// says so, as for a file stored whole. The first part is the file's own object, so the
// usual check finds that one.
func (r *syncRun) removeGoneParts(ctx context.Context, result *SyncResult) error {
	for objectID, part := range r.parts {
		if _, seen := r.found.files[objectID]; seen {
			continue
		}
		exists, err := r.stored.Exists(ctx, objectID)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrProviderFailed, err)
		}
		if exists {
			continue
		}
		promoted := false
		err = r.s.store.InTx(ctx, func(tx *Store) error {
			// A part with a copy carries on from it, as a whole file does.
			if promoted, err = tx.PromotePartCopy(ctx, r.userID, part.fileID, r.connectionID, objectID); err != nil || promoted {
				return err
			}
			if err := tx.DeleteFileForPart(ctx, r.userID, part.fileID, r.connectionID, objectID); err != nil {
				return err
			}
			if part.record.TrashedAt != nil {
				return nil
			}
			return tx.RecordFileProblem(ctx, r.userID, FileProblem{ConnectionID: r.connectionID, Name: part.record.Name, Size: part.record.Size, Kind: ProblemMissing}, "")
		})
		if errors.Is(err, ErrFileNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if !promoted {
			result.Removed++
		}
	}
	return nil
}
