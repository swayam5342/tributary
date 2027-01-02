package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/swayam5342/tributary/internal/audit"
	"github.com/swayam5342/tributary/internal/db/dbgen"
	"github.com/swayam5342/tributary/internal/httpx"
)

const (
	apiKeyTokenPrefix = "dxt_"
	// apiKeyVisibleChars is how much of a key its owner sees again later: enough
	// to tell keys apart, and useless for guessing the 256 random bits behind it.
	apiKeyVisibleChars = 12
	maxAPIKeyNameRunes = 100
	maxAPIKeyDays      = 3650
)

var knownScopes = []string{httpx.ScopeFilesRead, httpx.ScopeFilesWrite, httpx.ScopeFilesEncryption, httpx.ScopeStatsRead}

// Errors the handlers turn into stable API error codes.
var (
	ErrInvalidAPIKey  = errors.New("invalid api key details")
	ErrAPIKeyNotFound = errors.New("api key not found")
)

// APIKey is a key as its owner sees it, without the secret.
type APIKey struct {
	ID     uuid.UUID
	Name   string
	Prefix string
	Scopes []string
	// FolderID limits the key to one folder and what's inside it. Nil means everything.
	FolderID   *uuid.UUID
	FolderName *string
	ExpiresAt  *time.Time
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

// APIKeyInput is what a new key is made from.
type APIKeyInput struct {
	Name     string
	Scopes   []string
	FolderID *uuid.UUID
	// ExpiresInDays is how long the key works. Nil means it never expires.
	ExpiresInDays *int
}

// CreateAPIKey makes a key and returns its secret, which exists only in this
// return value: the database keeps just its hash.
func (s *Service) CreateAPIKey(ctx context.Context, userID uuid.UUID, in APIKeyInput, c Client) (APIKey, string, error) {
	name, err := validateAPIKey(in.Name, in.Scopes)
	if err != nil {
		return APIKey{}, "", err
	}
	// Totals cover the whole account, which would show what's outside the folder.
	if in.FolderID != nil && slices.Contains(in.Scopes, httpx.ScopeStatsRead) {
		return APIKey{}, "", ErrInvalidAPIKey
	}
	var expires *time.Time
	if in.ExpiresInDays != nil {
		if *in.ExpiresInDays < 1 || *in.ExpiresInDays > maxAPIKeyDays {
			return APIKey{}, "", ErrInvalidAPIKey
		}
		at := time.Now().AddDate(0, 0, *in.ExpiresInDays)
		expires = &at
	}
	token := apiKeyTokenPrefix + newSecret()
	unique := slices.Clone(in.Scopes)
	slices.Sort(unique)
	unique = slices.Compact(unique)

	var created APIKey
	err = s.store.InTx(ctx, func(tx *Store) error {
		var folderName *string
		if in.FolderID != nil {
			name, err := tx.LiveFolderName(ctx, userID, *in.FolderID)
			if err != nil {
				return err
			}
			folderName = &name
		}
		var err error
		created, err = tx.CreateAPIKey(ctx, userID, name, hashToken(token), token[:apiKeyVisibleChars], unique, in.FolderID, expires)
		if err != nil {
			return err
		}
		created.FolderName = folderName
		metadata := map[string]any{"key_id": created.ID, "scopes": unique}
		if in.FolderID != nil {
			metadata["folder_id"] = *in.FolderID
		}
		if expires != nil {
			metadata["expires_at"] = *expires
		}
		return tx.Audit().Record(ctx, audit.Event{
			ActorID:  userID,
			Action:   audit.ActionAPIKeyCreated,
			IP:       c.IP,
			Metadata: metadata,
		})
	})
	if err != nil {
		return APIKey{}, "", err
	}
	return created, token, nil
}

func validateAPIKey(rawName string, scopes []string) (string, error) {
	name := strings.TrimSpace(rawName)
	if name == "" || utf8.RuneCountInString(name) > maxAPIKeyNameRunes || strings.ContainsFunc(name, unicode.IsControl) {
		return "", ErrInvalidAPIKey
	}
	if len(scopes) == 0 {
		return "", ErrInvalidAPIKey
	}
	for _, scope := range scopes {
		if !slices.Contains(knownScopes, scope) {
			return "", ErrInvalidAPIKey
		}
	}
	return name, nil
}

// ListAPIKeys returns a user's keys.
func (s *Service) ListAPIKeys(ctx context.Context, userID uuid.UUID) ([]APIKey, error) {
	return s.store.ListAPIKeysForUser(ctx, userID)
}

// RevokeAPIKey ends one of a user's own keys.
func (s *Service) RevokeAPIKey(ctx context.Context, userID, keyID uuid.UUID, c Client) error {
	return s.store.InTx(ctx, func(tx *Store) error {
		if err := tx.DeleteAPIKeyForUser(ctx, userID, keyID); err != nil {
			return err
		}
		return tx.Audit().Record(ctx, audit.Event{
			ActorID:  userID,
			Action:   audit.ActionAPIKeyRevoked,
			IP:       c.IP,
			Metadata: map[string]any{"key_id": keyID},
		})
	})
}

// ResolveAPIKey implements httpx.APIKeyResolver. The principal never carries the
// admin role, even for an admin's key: keys are for files, not for running the
// server.
func (s *Service) ResolveAPIKey(ctx context.Context, token string) (httpx.Principal, error) {
	key, err := s.store.APIKeyByTokenHash(ctx, hashToken(token))
	if errors.Is(err, ErrAPIKeyNotFound) {
		return httpx.Principal{}, httpx.ErrNoSession
	}
	if err != nil {
		return httpx.Principal{}, err
	}
	if key.LastUsedAt == nil || time.Since(*key.LastUsedAt) > sessionTouchInterval {
		if err := s.store.TouchAPIKey(ctx, key.ID); err != nil {
			return httpx.Principal{}, err
		}
	}
	return httpx.Principal{
		UserID:             key.UserID,
		Key:                &httpx.KeyAccess{ID: key.ID, Scopes: key.Scopes, FolderID: key.FolderID},
		MustChangePassword: key.MustChangePassword,
	}, nil
}

// CreateAPIKey saves a key.
func (s *Store) CreateAPIKey(ctx context.Context, userID uuid.UUID, name string, tokenHash []byte, prefix string, scopes []string, folderID *uuid.UUID, expires *time.Time) (APIKey, error) {
	row, err := s.queries.CreateAPIKey(ctx, dbgen.CreateAPIKeyParams{
		UserID:    userID,
		Name:      name,
		TokenHash: tokenHash,
		Prefix:    prefix,
		Scopes:    scopes,
		FolderID:  nullUUID(folderID),
		ExpiresAt: expires,
	})
	if err != nil {
		return APIKey{}, fmt.Errorf("create api key: %w", err)
	}
	return APIKey{
		ID:        row.ID,
		Name:      row.Name,
		Prefix:    row.Prefix,
		Scopes:    row.Scopes,
		FolderID:  folderID,
		ExpiresAt: row.ExpiresAt,
		CreatedAt: row.CreatedAt,
	}, nil
}

// LiveFolderName returns the name of a folder the user has that isn't in the trash.
func (s *Store) LiveFolderName(ctx context.Context, userID, folderID uuid.UUID) (string, error) {
	name, err := s.queries.GetLiveFolderNameForOwner(ctx, dbgen.GetLiveFolderNameForOwnerParams{UserID: userID, ID: folderID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrInvalidAPIKey
	}
	if err != nil {
		return "", fmt.Errorf("find key folder: %w", err)
	}
	return name, nil
}

func nullUUID(id *uuid.UUID) uuid.NullUUID {
	if id == nil {
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: *id, Valid: true}
}

func optionalUUID(id uuid.NullUUID) *uuid.UUID {
	if !id.Valid {
		return nil
	}
	return &id.UUID
}

// ListAPIKeysForUser returns a user's keys, newest first.
func (s *Store) ListAPIKeysForUser(ctx context.Context, userID uuid.UUID) ([]APIKey, error) {
	rows, err := s.queries.ListAPIKeysForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	keys := make([]APIKey, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, toAPIKey(row))
	}
	return keys, nil
}

// DeleteAPIKeyForUser removes one of a user's keys.
func (s *Store) DeleteAPIKeyForUser(ctx context.Context, userID, keyID uuid.UUID) error {
	rows, err := s.queries.DeleteAPIKeyForUser(ctx, dbgen.DeleteAPIKeyForUserParams{UserID: userID, ID: keyID})
	if err != nil {
		return fmt.Errorf("delete api key: %w", err)
	}
	if rows == 0 {
		return ErrAPIKeyNotFound
	}
	return nil
}

// liveKey is what an API key resolves to.
type liveKey struct {
	ID                 uuid.UUID
	UserID             uuid.UUID
	Scopes             []string
	FolderID           *uuid.UUID
	LastUsedAt         *time.Time
	MustChangePassword bool
}

// APIKeyByTokenHash finds a key from its hashed secret.
func (s *Store) APIKeyByTokenHash(ctx context.Context, tokenHash []byte) (liveKey, error) {
	row, err := s.queries.GetAPIKeyByTokenHash(ctx, tokenHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return liveKey{}, ErrAPIKeyNotFound
	}
	if err != nil {
		return liveKey{}, fmt.Errorf("find api key: %w", err)
	}
	return liveKey{
		ID:                 row.ID,
		UserID:             row.UserID,
		Scopes:             row.Scopes,
		FolderID:           optionalUUID(row.FolderID),
		LastUsedAt:         row.LastUsedAt,
		MustChangePassword: row.MustChangePassword,
	}, nil
}

// TouchAPIKey records that a key was just used.
func (s *Store) TouchAPIKey(ctx context.Context, keyID uuid.UUID) error {
	if err := s.queries.TouchAPIKey(ctx, keyID); err != nil {
		return fmt.Errorf("touch api key: %w", err)
	}
	return nil
}

func toAPIKey(row dbgen.ListAPIKeysForUserRow) APIKey {
	key := APIKey{
		ID:         row.ID,
		Name:       row.Name,
		Prefix:     row.Prefix,
		Scopes:     row.Scopes,
		FolderID:   optionalUUID(row.FolderID),
		ExpiresAt:  row.ExpiresAt,
		CreatedAt:  row.CreatedAt,
		LastUsedAt: row.LastUsedAt,
	}
	if row.FolderName.Valid {
		key.FolderName = &row.FolderName.String
	}
	return key
}
