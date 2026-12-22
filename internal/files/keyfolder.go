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

// KeyReachesUpload says whether a limited key may carry on with an unfinished upload.
func (s *Service) KeyReachesUpload(ctx context.Context, userID uuid.UUID, root *uuid.UUID, id uuid.UUID) error {
	if root == nil {
		return nil
	}
	record, err := s.store.UploadSessionForOwner(ctx, userID, id)
	if err != nil {
		return err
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
// top level.
func KeyPath(path []Folder, root *uuid.UUID) []Folder {
	if root == nil {
		return path
	}
	i := slices.IndexFunc(path, func(f Folder) bool { return f.ID == *root })
	return path[i+1:]
}

// insideKeyFolder says whether folder id is root or inside it, with root and the folders
// above it out of the trash.
func (s *Service) insideKeyFolder(ctx context.Context, userID, root, id uuid.UUID) error {
	path, err := s.store.FolderPathForOwner(ctx, userID, id)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(path, func(f Folder) bool { return f.ID == root })
	if i < 0 || slices.ContainsFunc(path[:i+1], func(f Folder) bool { return f.TrashedAt != nil }) {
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
