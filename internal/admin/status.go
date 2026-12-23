package admin

import (
	"context"

	"github.com/swayam5342/tributary/internal/audit"
	"github.com/swayam5342/tributary/internal/storage"
	"github.com/swayam5342/tributary/internal/version"
)

// auditPageSize is how many events one page of the log shows.
const auditPageSize = 50

// Status is how the server's background work is doing.
type Status struct {
	Jobs   []JobRun
	Health storage.Health
	// Update is a newer release, if there is one.
	Update *Release
	// UpdateErr is why the latest release couldn't be found. It doesn't stop the page.
	UpdateErr error
}

// Status reports on the background jobs and on linked accounts across the server.
func (s *Service) Status(ctx context.Context) (Status, error) {
	jobs, err := s.store.ListJobRuns(ctx)
	if err != nil {
		return Status{}, err
	}
	health, err := s.health.Health(ctx)
	if err != nil {
		return Status{}, err
	}
	status := Status{Jobs: jobs, Health: health}
	status.Update, status.UpdateErr = s.update(ctx)
	return status, nil
}

// update returns a newer release than this server, if the check is on and there is one.
func (s *Service) update(ctx context.Context) (*Release, error) {
	// A build without a version can't say whether it's behind.
	if s.releases == nil || version.Version == "dev" {
		return nil, nil
	}
	on, err := s.store.UpdateCheckEnabled(ctx)
	if err != nil || !on {
		return nil, err
	}
	latest, err := s.releases.Latest(ctx)
	if err != nil || !newer(latest.Version, version.Version) {
		return nil, err
	}
	return &latest, nil
}

// AuditPage is one page of the audit log. NextBefore is zero on the last page.
type AuditPage struct {
	Events     []audit.Entry
	NextBefore int64
}

// AuditLog returns a page of events, newest first.
func (s *Service) AuditLog(ctx context.Context, filter audit.Filter) (AuditPage, error) {
	// One extra shows whether there's another page, without a second query.
	entries, err := s.store.Audit().List(ctx, filter, auditPageSize+1)
	if err != nil {
		return AuditPage{}, err
	}
	if len(entries) <= auditPageSize {
		return AuditPage{Events: entries}, nil
	}
	entries = entries[:auditPageSize]
	return AuditPage{Events: entries, NextBefore: entries[auditPageSize-1].ID}, nil
}
