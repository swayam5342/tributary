package files

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/audit"
	"github.com/swayam5342/tributary/internal/storage"
)

const (
	// rebalanceAbove is how full an account gets before files move off it. It's the
	// same as the alert, so the alert says what rebalancing is about to fix.
	rebalanceAbove = 0.9
	// rebalanceBelow is where it stops, and how full it fills any other account. The
	// gap is what keeps files from going back and forth between two full accounts.
	rebalanceBelow = 0.8
)

// RebalanceRun says what one run of the background job did.
type RebalanceRun struct {
	Users    int
	Queued   int
	Failures []error
}

// Rebalance queues moves off accounts past rebalanceAbove, for each user who asked. One
// user's failure doesn't stop the rest. The moves themselves are the transfer job's.
func (s *Service) Rebalance(ctx context.Context) (RebalanceRun, error) {
	var run RebalanceRun
	users, err := s.providers.RebalancingUsers(ctx)
	if err != nil {
		return run, err
	}
	for _, userID := range users {
		queued, err := s.rebalanceUser(ctx, userID)
		if ctx.Err() != nil {
			return run, ctx.Err()
		}
		run.Users++
		run.Queued += queued
		if err != nil {
			run.Failures = append(run.Failures, fmt.Errorf("rebalance user %s: %w", userID, err))
		}
	}
	return run, nil
}

func (s *Service) rebalanceUser(ctx context.Context, userID uuid.UUID) (int, error) {
	pool, err := s.providers.Pool(ctx, userID)
	if err != nil {
		return 0, err
	}
	waiting, err := s.store.WaitingTransferFiles(ctx, userID)
	if err != nil {
		return 0, err
	}
	shares, err := s.store.SharesForOwner(ctx, userID)
	if err != nil {
		return 0, err
	}
	shared := make(map[uuid.UUID]bool, len(shares))
	for _, share := range shares {
		shared[share.FileID] = true
	}
	var moving []storage.TransferFile
	var from []string
	for _, account := range pool.Accounts {
		// An account being emptied is already moving everything, and one with no limit
		// can't be full.
		if !account.Available || account.Draining || account.Limit <= 0 {
			continue
		}
		objects, err := s.store.ObjectsForConnection(ctx, userID, account.ID)
		if err != nil {
			return 0, err
		}
		used := account.Used + account.Reserved
		var movable []fileRecord
		for _, record := range objects {
			switch {
			case waiting[record.ID]:
				// Already on its way out, so it doesn't count.
				used -= record.Size
			// The same files a move by hand refuses: added files are the person's own,
			// a split file has no one account, and a move would end a link.
			case !record.External && record.Parts == 0 && !shared[record.ID]:
				movable = append(movable, record)
			}
		}
		if float64(used) < rebalanceAbove*float64(account.Limit) {
			continue
		}
		picked := pickToFree(movable, used-int64(rebalanceBelow*float64(account.Limit)))
		for _, record := range picked {
			moving = append(moving, storage.TransferFile{ID: record.ID, Source: account.ID, Size: record.Size})
		}
		if len(picked) > 0 {
			from = append(from, account.ID.String())
		}
	}
	if len(moving) == 0 {
		return 0, nil
	}
	// Files that fit nowhere under rebalanceBelow are left, so this only fails when no
	// account can be asked at all.
	queued, err := s.providers.ReserveTransfers(ctx, userID, storage.TransferRequest{Files: moving, Below: rebalanceBelow})
	if err != nil || queued == 0 {
		return 0, err
	}
	return queued, s.store.Audit().Record(ctx, audit.Event{
		ActorID:  userID,
		Action:   audit.ActionStorageRebalanced,
		IP:       jobActor,
		Metadata: map[string]any{"from_connection_ids": from, "queued": queued},
	})
}

// pickToFree chooses files adding up to at least need, as few as it can without moving
// far more than it must: the largest that fit inside what's left, then, if that wasn't
// enough, the smallest of the rest, which covers it. The order is fixed, so two runs at
// once pick the same files and the queue takes each only once.
func pickToFree(files []fileRecord, need int64) []fileRecord {
	sorted := slices.SortedFunc(slices.Values(files), func(a, b fileRecord) int {
		if c := cmp.Compare(b.Size, a.Size); c != 0 {
			return c
		}
		return strings.Compare(a.ID.String(), b.ID.String())
	})
	var picked []fileRecord
	// The last file too big for what was left, the smallest such, and how many had been
	// picked when it came up. With those, it covers the rest by itself.
	var tooBig *fileRecord
	pickedBefore := 0
	for _, file := range sorted {
		if need <= 0 {
			break
		}
		switch {
		case file.Size <= 0:
		case file.Size <= need:
			picked = append(picked, file)
			need -= file.Size
		default:
			tooBig, pickedBefore = &file, len(picked)
		}
	}
	if need > 0 && tooBig != nil {
		return append(picked[:pickedBefore], *tooBig)
	}
	return picked
}
