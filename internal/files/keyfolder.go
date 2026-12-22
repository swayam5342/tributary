package files

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
)

// An API key can be limited to one folder. It reaches what's inside that folder at any
// depth and treats the folder as its top level, so a request that names no folder means
// that one. Anything else is not found, the same as another person's file, and so is
// everything once the folder or one above it is in the trash. The folder itself can't be
// renamed, moved, trashed or changed by the key. Every route a key can reach goes
// through here before it does anything; keyfolder_test.go tries each one from outside.
// A nil root, for a session or a key that isn't limited, passes everything.

// KeyPlace turns a folder a limited key named into one it may use: nil, the top level,
// becomes the key's folder, and a folder outside it is not found.
func (s *Service) KeyPlace(ctx context.Context, userID uuid.UUID, root, folder *uuid.UUID) (*uuid.UUID, error) {
	if root == nil {
		return folder, nil
	}
	if folder == nil {
		folder = root
	}
	if err := s.insideKeyFolder(ctx, userID, *root, *folder); err != nil {
		return nil, err
	}
	return folder, nil
}

// KeyReachesFolder says whether a limited key may act on a folder: one inside its
// folder, not the folder itself.
func (s *Service) KeyReachesFolder(ctx context.Context, userID uuid.UUID, root *uuid.UUID, id uuid.UUID) error {
	if root == nil {
		return nil
	}
	if id == *root {
		return ErrFolderNotFound
	}
	return s.insideKeyFolder(ctx, userID, *root, id)
}

// KeyReachesFile says whether a limited key may act on a file.
func (s *Service) KeyReachesFile(ctx context.Context, userID uuid.UUID, root *uuid.UUID, id uuid.UUID) error {
	if root == nil {
		return nil
	}
	record, err := s.store.FileForOwner(ctx, userID, id)
	if err != nil {
		return err
	}
	if record.FolderID == nil {
		return ErrFileNotFound
	}
	if err := s.insideKeyFolder(ctx, userID, *root, *record.FolderID); errors.Is(err, ErrFolderNotFound) {
		return ErrFileNotFound
	} else if err != nil {
		return err
	}
	return nil
}

// KeyReachesUpload says whether a limited key may carry on with an unfinished upload, or
// see a finished one, whose file may have moved since.
func (s *Service) KeyReachesUpload(ctx context.Context, userID uuid.UUID, root *uuid.UUID, id uuid.UUID) error {
	if root == nil {
		return nil
	}
	record, err := s.store.UploadSessionForOwner(ctx, userID, id)
	if err != nil {
		return err
	}
	if record.File != nil {
		if err := s.KeyReachesFile(ctx, userID, root, record.File.ID); errors.Is(err, ErrFileNotFound) {
			return ErrUploadNotFound
		} else if err != nil {
			return err
		}
		return nil
	}
	if record.FolderID == nil {
		return ErrUploadNotFound
	}
	if err := s.insideKeyFolder(ctx, userID, *root, *record.FolderID); errors.Is(err, ErrFolderNotFound) {
		return ErrUploadNotFound
	} else if err != nil {
		return err
	}
	return nil
}

// KeyListing keeps what a limited key can see of a search or the trash: what's inside its
// folder, without the folder itself.
func (s *Service) KeyListing(ctx context.Context, userID uuid.UUID, root *uuid.UUID, listing Listing) (Listing, error) {
	if root == nil {
		return listing, nil
	}
	tree, err := s.keyTree(ctx, userID, *root)
	if err != nil {
		return Listing{}, err
	}
	listing.Folders = slices.DeleteFunc(listing.Folders, func(f Folder) bool { return f.ID == *root || !tree[f.ID] })
	listing.Files = slices.DeleteFunc(listing.Files, func(f File) bool { return f.FolderID == nil || !tree[*f.FolderID] })
	return listing, nil
}

// KeyUploads keeps the unfinished uploads a limited key can see.
func (s *Service) KeyUploads(ctx context.Context, userID uuid.UUID, root *uuid.UUID, sessions []UploadSession) ([]UploadSession, error) {
	if root == nil {
		return sessions, nil
	}
	tree, err := s.keyTree(ctx, userID, *root)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(sessions, func(u UploadSession) bool { return u.FolderID == nil || !tree[*u.FolderID] }), nil
}

// KeyPath cuts a folder's path down to what's below a limited key's folder, which is its
// top level. False means the folder isn't inside it any more, because it moved after the
// key was checked, and the whole answer has to be refused.
func KeyPath(path []Folder, root *uuid.UUID) ([]Folder, bool) {
	if root == nil {
		return path, true
	}
	i := slices.IndexFunc(path, func(f Folder) bool { return f.ID == *root })
	if i < 0 {
		return nil, false
	}
	return path[i+1:], true
}

// KeyRestoresFile says whether a limited key may restore a file. A restore whose folder
// is in the trash goes to the account's top level, outside the key's folder, so the key
// has to restore that folder first.
func (s *Service) KeyRestoresFile(ctx context.Context, userID uuid.UUID, root *uuid.UUID, id uuid.UUID) error {
	if err := s.KeyReachesFile(ctx, userID, root, id); err != nil || root == nil {
		return err
	}
	record, err := s.store.FileForOwner(ctx, userID, id)
	if err != nil {
		return err
	}
	return s.keyParentLive(ctx, userID, record.FolderID)
}

// KeyRestoresFolder is KeyRestoresFile for a folder.
func (s *Service) KeyRestoresFolder(ctx context.Context, userID uuid.UUID, root *uuid.UUID, id uuid.UUID) error {
	if err := s.KeyReachesFolder(ctx, userID, root, id); err != nil || root == nil {
		return err
	}
	folder, err := s.store.FolderForOwner(ctx, userID, id)
	if err != nil {
		return err
	}
	return s.keyParentLive(ctx, userID, folder.ParentID)
}

func (s *Service) keyParentLive(ctx context.Context, userID uuid.UUID, parent *uuid.UUID) error {
	if _, err := requireLiveFolder(ctx, s.store, userID, parent); errors.Is(err, ErrFolderNotFound) {
		return ErrParentTrashed
	} else if err != nil {
		return err
	}
	return nil
}

// insideKeyFolder says whether folder id is root or inside it, with root and the folders
// above it out of the trash.
func (s *Service) insideKeyFolder(ctx context.Context, userID, root, id uuid.UUID) error {
	path, err := s.store.FolderPathForOwner(ctx, userID, id)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(path, func(f Folder) bool { return f.ID == root })
	// A path whose top still has a parent was cut short, so a trashed folder above may be missing.
	if i < 0 || path[0].ParentID != nil || slices.ContainsFunc(path[:i+1], func(f Folder) bool { return f.TrashedAt != nil }) {
		return ErrFolderNotFound
	}
	return nil
}

// keyTree returns root and every folder inside it, after checking root is out of the trash.
func (s *Service) keyTree(ctx context.Context, userID, root uuid.UUID) (map[uuid.UUID]bool, error) {
	if err := s.insideKeyFolder(ctx, userID, root, root); err != nil {
		return nil, err
	}
	ids, err := s.store.FolderTreeForOwner(ctx, userID, root)
	if err != nil {
		return nil, err
	}
	tree := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		tree[id] = true
	}
	return tree, nil
}
