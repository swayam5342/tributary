package files

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/provider"
)

// Private tags in Drive for what a sync can't tell from where an object is, which is all
// it has to go on after a lost database. Split parts have their own, partTag.
const (
	// addedTag marks someone's own Drive file as being in Tributary. It's outside
	// Tributary's folder, so nothing else says it belongs.
	addedTag = "tributary_added"
	// copyTag marks a second copy, and holds the object it's a copy of, so a sync puts
	// it back with its file rather than showing a duplicate.
	copyTag = "tributary_copy_of"
)

// strayCopyWait is how long a copy whose file is in none of the linked accounts waits
// before it becomes a file of its own. After a lost database, accounts come back one at
// a time, and each is synced as it's linked.
const strayCopyWait = 24 * time.Hour

// heldCopy is a second copy in the account being synced: its file, and that file's own
// object, which is what the copy's tag should say.
type heldCopy struct {
	fileID uuid.UUID
	of     string
	// part is the part it copies, or -1 for a file stored whole.
	part int
}

// strayCopy is a tagged copy a sync found with no record.
type strayCopy struct {
	object   provider.Object
	original string
	folder   *uuid.UUID
}

// settleCopies saves the copies this account holds with no record, which go back with
// their files once those are found, and lets one that has waited long enough with no
// file anywhere become the file. A copy of a part becomes that part, among the strays.
func (r *syncRun) settleCopies(ctx context.Context, result *SyncResult) error {
	if err := r.s.store.ReplaceStrayCopies(ctx, r.userID, r.connectionID, r.strayCopies); err != nil {
		return err
	}
	waited, err := r.s.store.WaitedStrayCopies(ctx, r.userID, r.connectionID, time.Now().Add(-strayCopyWait))
	if err != nil {
		return err
	}
	for _, stray := range r.strayCopies {
		if !waited[stray.object.ID] {
			continue
		}
		gone, err := r.s.goneEverywhere(ctx, r.userID, stray.original)
		if err != nil || !gone {
			// An account that doesn't answer may hold the file, so it waits for the next sync.
			continue
		}
		// It stays a stray copy until its file is back, or it would wait a day again.
		if info, ok := parsePartTag(stray.object.Properties); ok {
			r.strays = append(r.strays, strayPart{connectionID: r.connectionID, objectID: stray.object.ID, info: info, size: stray.object.Size, name: stray.object.Name, contentType: stray.object.ContentType, checksum: stray.object.Checksum, folderID: stray.folder})
			continue
		}
		added, err := r.importFile(ctx, stray.object, stray.folder)
		if err != nil {
			return err
		}
		if added {
			result.Added++
		}
		if err := r.s.store.DeleteStrayCopy(ctx, r.userID, r.connectionID, stray.object.ID); err != nil {
			return err
		}
	}
	return nil
}

// goneEverywhere asks every one of a user's accounts for an object. Only the account
// that made it can see it, so the others say no.
func (s *Service) goneEverywhere(ctx context.Context, userID uuid.UUID, objectID string) (bool, error) {
	accounts, err := s.providers.AccountsFor(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, account := range accounts {
		stored, err := s.providers.Provider(ctx, userID, account.ID)
		if err != nil {
			return false, err
		}
		exists, err := stored.Exists(ctx, objectID)
		if err != nil || exists {
			return false, err
		}
	}
	return true, nil
}

// fixTags makes the tags in this account say what the records do. It catches what was
// added before tags existed, copies whose files have moved since, and copies that became
// their files' own objects. It's only a help to recovery, so a tag that can't be set
// costs nothing now and is tried again next sync.
//
// shortcut: a file someone can only view can never be tagged, so it costs a call every
// sync; remember the failure if that shows up in quota use.
func (r *syncRun) fixTags(ctx context.Context, known map[string]fileRecord) {
	for objectID, record := range known {
		object, ok := r.found.files[objectID]
		if !ok {
			continue
		}
		if record.External && object.Properties[addedTag] == "" {
			_ = r.stored.Tag(ctx, objectID, addedTag, "1")
		}
		if object.Properties[copyTag] != "" {
			_ = r.stored.Tag(ctx, objectID, copyTag, "")
		}
	}
	// A part that carries on from its copy stops saying it's one.
	for objectID := range r.parts {
		if object, ok := r.found.files[objectID]; ok && object.Properties[copyTag] != "" {
			_ = r.stored.Tag(ctx, objectID, copyTag, "")
		}
	}
	for objectID, held := range r.copies {
		if object, ok := r.found.files[objectID]; ok && object.Properties[copyTag] != held.of {
			_ = r.stored.Tag(ctx, objectID, copyTag, held.of)
		}
	}
}

// tagAdded marks someone's own file as being in Tributary. Only a file that's gone is an
// error: one Tributary may read but not change stays untagged, and a sync tries again.
func tagAdded(ctx context.Context, stored provider.Provider, objectID string) error {
	if err := stored.Tag(ctx, objectID, addedTag, "1"); errors.Is(err, provider.ErrObjectNotFound) {
		return err
	}
	return nil
}

// untagAdded takes the mark off someone's own file as it leaves Tributary, before its
// record goes, or the next sync would bring it back.
func (s *Service) untagAdded(ctx context.Context, userID uuid.UUID, record fileRecord) error {
	stored, err := s.openAccount(ctx, userID, record.ConnectionID)
	if err != nil {
		return err
	}
	object, err := stored.Describe(ctx, record.objectID)
	if errors.Is(err, provider.ErrObjectNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrProviderFailed, err)
	}
	if object.Properties[addedTag] == "" {
		return nil
	}
	if err := stored.Tag(ctx, record.objectID, addedTag, ""); err != nil && !errors.Is(err, provider.ErrObjectNotFound) {
		return fmt.Errorf("%w: %w", ErrProviderFailed, err)
	}
	return nil
}
