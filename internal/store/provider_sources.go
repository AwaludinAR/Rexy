package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ProviderSource is a URL that a provider's pool is filled from.
type ProviderSource struct {
	ID        int64
	Provider  string
	URL       string
	Protocol  string
	FetchedAt time.Time
	// FetchError is empty if the last fetch worked.
	FetchError string
	// Endpoints counts the proxies in the pool that came from here.
	Endpoints int64
}

// UpsertSource returns the saved source's id.
func (s *Store) UpsertSource(ctx context.Context, provider, url, protocol string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `
INSERT INTO provider_sources (provider, url, protocol, added_at) VALUES (?, ?, ?, ?)
ON CONFLICT(provider, url) DO UPDATE SET protocol = excluded.protocol
RETURNING id`, provider, url, protocol, time.Now().UnixMilli()).Scan(&id)
	return id, err
}

func (s *Store) ProviderSources(ctx context.Context, provider string) ([]ProviderSource, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, provider, url, protocol, fetched_at, fetch_error,
	(SELECT COUNT(*) FROM provider_endpoints WHERE source_id = provider_sources.id)
FROM provider_sources WHERE provider = ? ORDER BY id`, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProviderSource
	for rows.Next() {
		var src ProviderSource
		var fetched int64
		if err := rows.Scan(&src.ID, &src.Provider, &src.URL, &src.Protocol, &fetched, &src.FetchError, &src.Endpoints); err != nil {
			return nil, err
		}
		if fetched > 0 {
			src.FetchedAt = time.UnixMilli(fetched)
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// SaveSourceFetch records a fetch. A failed one keeps the time of the last that worked.
func (s *Store) SaveSourceFetch(ctx context.Context, id int64, fetchError string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE provider_sources SET fetch_error = ?1,
	fetched_at = CASE WHEN ?1 = '' THEN ?2 ELSE fetched_at END
WHERE id = ?3`, fetchError, time.Now().UnixMilli(), id)
	return err
}

// RemoveSource also removes the proxies that came from the source.
func (s *Store) RemoveSource(ctx context.Context, provider string, id int64) (removed int64, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `
SELECT (SELECT COUNT(*) FROM provider_endpoints WHERE source_id = provider_sources.id)
FROM provider_sources WHERE provider = ? AND id = ?`, provider, id).Scan(&removed)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: source %d", ErrNotFound, id)
	}
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM provider_sources WHERE id = ?", id); err != nil {
		return 0, err
	}
	return removed, tx.Commit()
}
