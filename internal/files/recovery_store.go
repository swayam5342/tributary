package files

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/db/dbgen"
)

// ReplaceStrayCopies saves the copies one account's sync found with no record. Ones seen
// before keep the time they were first found.
func (s *Store) ReplaceStrayCopies(ctx context.Context, userID, connectionID uuid.UUID, strays []strayCopy) error {
	return s.InTx(ctx, func(tx *Store) error {
		listed := make([]string, 0, len(strays))
		for _, stray := range strays {
			listed = append(listed, stray.object.ID)
		}
		if err := tx.queries.DeleteStrayCopiesNotListed(ctx, dbgen.DeleteStrayCopiesNotListedParams{UserID: userID, ConnectionID: connectionID, Listed: listed}); err != nil {
			return fmt.Errorf("delete stray copies: %w", err)
		}
		for _, stray := range strays {
			err := tx.queries.AddStrayCopy(ctx, dbgen.AddStrayCopyParams{UserID: userID, ConnectionID: connectionID, ObjectID: stray.object.ID, OriginalObjectID: stray.original})
			if err != nil {
				return fmt.Errorf("add stray copy: %w", err)
			}
		}
		return nil
	})
}

// AttachStrayCopies puts copies back with their files, whichever accounts those are in.
func (s *Store) AttachStrayCopies(ctx context.Context, userID uuid.UUID) error {
	if _, err := s.queries.AttachStrayCopiesForOwner(ctx, userID); err != nil {
		return fmt.Errorf("attach stray copies: %w", err)
	}
	return nil
}

// WaitedStrayCopies lists an account's copies with no file that were found before a time.
func (s *Store) WaitedStrayCopies(ctx context.Context, userID, connectionID uuid.UUID, before time.Time) (map[string]bool, error) {
	rows, err := s.queries.ListWaitedStrayCopiesForConnection(ctx, dbgen.ListWaitedStrayCopiesForConnectionParams{UserID: userID, ConnectionID: connectionID, Before: before})
	if err != nil {
		return nil, fmt.Errorf("list stray copies: %w", err)
	}
	waited := make(map[string]bool, len(rows))
	for _, row := range rows {
		waited[row.ObjectID] = true
	}
	return waited, nil
}

// DeleteStrayCopy forgets a copy that became a file of its own.
func (s *Store) DeleteStrayCopy(ctx context.Context, userID, connectionID uuid.UUID, objectID string) error {
	if err := s.queries.DeleteStrayCopyForOwner(ctx, dbgen.DeleteStrayCopyForOwnerParams{UserID: userID, ConnectionID: connectionID, ObjectID: objectID}); err != nil {
		return fmt.Errorf("delete stray copy: %w", err)
	}
	return nil
}
