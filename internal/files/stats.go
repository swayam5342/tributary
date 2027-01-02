package files

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/httpx"
	"github.com/swayam5342/tributary/internal/httpx/apigen"
)

// FileTotal is how many files there are of some kind, and their size.
type FileTotal struct {
	Count, Bytes int64
}

// AccountStats is a linked account as its last quota check found it. Nil is not known yet.
type AccountStats struct {
	ID         uuid.UUID
	Name       string
	UsedBytes  *int64
	LimitBytes *int64
	Reachable  *bool
	CheckedAt  *time.Time
	Draining   bool
}

// Stats are a user's totals. They hold no file names.
type Stats struct {
	Files, Photos, Videos, Documents, Trash, LastDay, LastWeek, Duplicates, Copied FileTotal
	UnfinishedUploads, WaitingTransfers, FailedTransfers, Links, ProblemCount      int64
	Accounts                                                                       []AccountStats
}

// StatsForOwner adds up what a user has.
func (s *Store) StatsForOwner(ctx context.Context, userID uuid.UUID) (Stats, error) {
	f, err := s.queries.GetFileStatsForOwner(ctx, userID)
	if err != nil {
		return Stats{}, fmt.Errorf("get file stats: %w", err)
	}
	a, err := s.queries.GetActivityStatsForOwner(ctx, userID)
	if err != nil {
		return Stats{}, fmt.Errorf("get activity stats: %w", err)
	}
	rows, err := s.queries.ListAccountStatsForOwner(ctx, userID)
	if err != nil {
		return Stats{}, fmt.Errorf("list account stats: %w", err)
	}
	accounts := make([]AccountStats, 0, len(rows))
	for _, row := range rows {
		account := AccountStats{ID: row.ID, Name: row.Name, CheckedAt: row.CheckedAt, Draining: row.Draining}
		if row.UsedBytes.Valid {
			account.UsedBytes = &row.UsedBytes.Int64
		}
		if row.LimitBytes.Valid {
			account.LimitBytes = &row.LimitBytes.Int64
		}
		if row.CheckOk.Valid {
			account.Reachable = &row.CheckOk.Bool
		}
		accounts = append(accounts, account)
	}
	return Stats{
		Files:             FileTotal{f.LiveCount, f.LiveBytes},
		Photos:            FileTotal{f.PhotoCount, f.PhotoBytes},
		Videos:            FileTotal{f.VideoCount, f.VideoBytes},
		Documents:         FileTotal{f.DocumentCount, f.DocumentBytes},
		Trash:             FileTotal{f.TrashCount, f.TrashBytes},
		LastDay:           FileTotal{f.DayCount, f.DayBytes},
		LastWeek:          FileTotal{f.WeekCount, f.WeekBytes},
		Duplicates:        FileTotal{f.DuplicateCount, f.DuplicateBytes},
		Copied:            FileTotal{f.CopiedCount, f.CopiedBytes},
		UnfinishedUploads: a.UnfinishedUploads,
		WaitingTransfers:  a.WaitingTransfers,
		FailedTransfers:   a.FailedTransfers,
		Links:             a.Links,
		ProblemCount:      a.Problems,
		Accounts:          accounts,
	}, nil
}

// Stats returns a user's totals. They cover the whole account, so a key limited to a
// folder, whose root isn't nil, can't have them.
func (s *Service) Stats(ctx context.Context, userID uuid.UUID, root *uuid.UUID) (Stats, error) {
	if root != nil {
		return Stats{}, ErrFolderNotFound
	}
	return s.store.StatsForOwner(ctx, userID)
}

// GetStats implements apigen.ServerInterface.
func (h *Handler) GetStats(w http.ResponseWriter, r *http.Request) {
	stats, err := h.service.Stats(r.Context(), userID(r), keyFolder(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	accounts := make([]apigen.AccountStats, 0, len(stats.Accounts))
	for _, a := range stats.Accounts {
		accounts = append(accounts, apigen.AccountStats{
			Id:         a.ID,
			Name:       a.Name,
			UsedBytes:  a.UsedBytes,
			LimitBytes: a.LimitBytes,
			Reachable:  a.Reachable,
			CheckedAt:  a.CheckedAt,
			Draining:   a.Draining,
		})
	}
	total := func(t FileTotal) apigen.FileTotal { return apigen.FileTotal{Count: t.Count, Bytes: t.Bytes} }
	httpx.WriteJSON(w, http.StatusOK, apigen.Stats{
		Files:             total(stats.Files),
		Photos:            total(stats.Photos),
		Videos:            total(stats.Videos),
		Documents:         total(stats.Documents),
		Trash:             total(stats.Trash),
		AddedLastDay:      total(stats.LastDay),
		AddedLastWeek:     total(stats.LastWeek),
		Duplicates:        total(stats.Duplicates),
		Copied:            total(stats.Copied),
		UnfinishedUploads: stats.UnfinishedUploads,
		WaitingTransfers:  stats.WaitingTransfers,
		FailedTransfers:   stats.FailedTransfers,
		Links:             stats.Links,
		Problems:          stats.ProblemCount,
		Accounts:          accounts,
	})
}
