package store

import (
	"context"
	"database/sql"
	"time"
)

// ProviderEndpoint is one proxy in a provider's pool. Everything from CheckedAt
// on comes from the last check.
type ProviderEndpoint struct {
	ID        int64
	Protocol  string
	Addr      string
	Account   string
	Password  string
	CheckedAt time.Time
	EndpointCheck
}

// EndpointCheck is the outcome of checking one endpoint.
type EndpointCheck struct {
	Alive     bool
	LatencyMs int64
	Error     string
	Exit      Exit
}

// Exit describes the address a proxy connects from. Empty fields are unknown.
type Exit struct {
	IP      string
	Country string
	Region  string
	City    string
	ASN     uint32
}

type EndpointCounts struct {
	Alive     int64
	Dead      int64
	Unchecked int64
}

func (c EndpointCounts) Total() int64 { return c.Alive + c.Dead + c.Unchecked }

type ImportOptions struct {
	// SourceID is the source the list came from, or 0 if the user imported it.
	SourceID int64
	// Replace removes the user's own endpoints that are missing from the list. An
	// import from a source always does that for its endpoints that are not alive.
	Replace bool
}

type ImportResult struct {
	Added   int64
	Removed int64
}

// ImportEndpoints adds endpoints to a provider and keeps the check results of
// the ones it already has. One that the user imported never becomes a source's.
func (s *Store) ImportEndpoints(ctx context.Context, provider string, endpoints []ProviderEndpoint, opts ImportOptions) (ImportResult, error) {
	var result ImportResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	var before, lastImport int64
	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(MAX(imported_at), 0) FROM provider_endpoints WHERE provider = ?`, provider).
		Scan(&before, &lastImport); err != nil {
		return result, err
	}
	source := sql.NullInt64{Int64: opts.SourceID, Valid: opts.SourceID != 0}
	// Each import needs its own time, because replace tells old rows apart by it.
	importedAt := max(time.Now().UnixMilli(), lastImport+1)

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO provider_endpoints (provider, protocol, addr, account, password, imported_at, source_id)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(provider, protocol, addr, account) DO UPDATE SET
	password = excluded.password,
	imported_at = excluded.imported_at,
	source_id = CASE WHEN excluded.source_id IS NULL THEN NULL ELSE source_id END`)
	if err != nil {
		return result, err
	}
	defer stmt.Close()
	for _, e := range endpoints {
		if _, err := stmt.ExecContext(ctx, provider, e.Protocol, e.Addr, e.Account, e.Password, importedAt, source); err != nil {
			return result, err
		}
	}

	if opts.Replace || source.Valid {
		res, err := tx.ExecContext(ctx, `
DELETE FROM provider_endpoints
WHERE provider = ? AND source_id IS ? AND imported_at < ? AND (source_id IS NULL OR alive = 0)`, provider, source, importedAt)
		if err != nil {
			return result, err
		}
		if result.Removed, err = res.RowsAffected(); err != nil {
			return result, err
		}
	}
	var after int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM provider_endpoints WHERE provider = ?", provider).Scan(&after); err != nil {
		return result, err
	}
	result.Added = after - before + result.Removed
	return result, tx.Commit()
}

// ProviderEndpoints lists the whole pool, the ones checked longest ago first.
func (s *Store) ProviderEndpoints(ctx context.Context, provider string) ([]ProviderEndpoint, error) {
	return s.queryEndpoints(ctx, "provider = ? ORDER BY checked_at, id", provider)
}

// AliveEndpoints lists the endpoints that passed their last check, fastest first.
func (s *Store) AliveEndpoints(ctx context.Context, provider string) ([]ProviderEndpoint, error) {
	return s.queryEndpoints(ctx, "provider = ? AND alive = 1 ORDER BY latency_ms", provider)
}

// StaleAliveEndpoints lists up to limit live endpoints last checked before a time.
func (s *Store) StaleAliveEndpoints(ctx context.Context, provider string, before time.Time, limit int) ([]ProviderEndpoint, error) {
	return s.queryEndpoints(ctx, "provider = ? AND alive = 1 AND checked_at < ? ORDER BY checked_at LIMIT ?", provider, before.UnixMilli(), limit)
}

// StaleDeadEndpoints does the same for dead endpoints. Unchecked ones come first.
func (s *Store) StaleDeadEndpoints(ctx context.Context, provider string, before time.Time, limit int) ([]ProviderEndpoint, error) {
	return s.queryEndpoints(ctx, "provider = ? AND alive = 0 AND checked_at < ? ORDER BY checked_at LIMIT ?", provider, before.UnixMilli(), limit)
}

func (s *Store) queryEndpoints(ctx context.Context, where string, args ...any) ([]ProviderEndpoint, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, protocol, addr, account, password, checked_at, alive, latency_ms, check_error,
	exit_ip, country, region, city, asn
FROM provider_endpoints WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProviderEndpoint
	for rows.Next() {
		var e ProviderEndpoint
		var checked int64
		if err := rows.Scan(&e.ID, &e.Protocol, &e.Addr, &e.Account, &e.Password, &checked, &e.Alive, &e.LatencyMs, &e.Error,
			&e.Exit.IP, &e.Exit.Country, &e.Exit.Region, &e.Exit.City, &e.Exit.ASN); err != nil {
			return nil, err
		}
		if checked > 0 {
			e.CheckedAt = time.UnixMilli(checked)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) CountEndpoints(ctx context.Context, provider string) (EndpointCounts, error) {
	var c EndpointCounts
	err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FILTER (WHERE alive = 1),
	COUNT(*) FILTER (WHERE alive = 0 AND checked_at > 0),
	COUNT(*) FILTER (WHERE checked_at = 0)
FROM provider_endpoints WHERE provider = ?`, provider).Scan(&c.Alive, &c.Dead, &c.Unchecked)
	return c, err
}

// SaveEndpointChecks stores the CheckedAt and EndpointCheck of each endpoint.
func (s *Store) SaveEndpointChecks(ctx context.Context, checked []ProviderEndpoint) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
UPDATE provider_endpoints SET checked_at = ?, alive = ?, latency_ms = ?, check_error = ?,
	exit_ip = ?, country = ?, region = ?, city = ?, asn = ?
WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range checked {
		if _, err := stmt.ExecContext(ctx, e.CheckedAt.UnixMilli(), e.Alive, e.LatencyMs, e.Error,
			e.Exit.IP, e.Exit.Country, e.Exit.Region, e.Exit.City, e.Exit.ASN, e.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
