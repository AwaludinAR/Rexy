package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Flow is one captured connection. Tunnels have no URL, headers or bodies.
type Flow struct {
	ID           int64
	StartedAt    time.Time
	EndedAt      time.Time
	DurationMs   int64
	SourceIP     string
	Provider     string
	Label        string
	Mode         string
	Host         string
	Port         int
	Method       string
	URL          string
	Status       int
	SNI          string
	ALPN         string
	TLSVersion   string
	Cipher       string
	JA3          string
	JA3Hash      string
	ReqHeaders   string
	ReqBody      []byte
	ReqTruncated bool
	ResHeaders   string
	ResBody      []byte
	ResTruncated bool
	ReqBytes     int64
	ResBytes     int64
}

func (s *Store) InsertFlows(ctx context.Context, flows []Flow) error {
	if len(flows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO flows (
	started_at, ended_at, duration_ms, source_ip, provider, label, mode,
	host, port, method, url, status,
	sni, alpn, tls_version, cipher, ja3, ja3_hash,
	req_headers, req_body, req_truncated, res_headers, res_body, res_truncated,
	req_bytes, res_bytes
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, f := range flows {
		if _, err := stmt.ExecContext(ctx,
			f.StartedAt.UnixMilli(), f.EndedAt.UnixMilli(), f.DurationMs,
			f.SourceIP, f.Provider, f.Label, f.Mode,
			f.Host, f.Port, f.Method, f.URL, f.Status,
			f.SNI, f.ALPN, f.TLSVersion, f.Cipher, f.JA3, f.JA3Hash,
			f.ReqHeaders, f.ReqBody, boolInt(f.ReqTruncated),
			f.ResHeaders, f.ResBody, boolInt(f.ResTruncated),
			f.ReqBytes, f.ResBytes,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const flowColumns = `id, started_at, ended_at, duration_ms, source_ip, provider, label, mode,
	host, port, method, url, status,
	sni, alpn, tls_version, cipher, ja3, ja3_hash,
	req_headers, req_body, req_truncated, res_headers, res_body, res_truncated,
	req_bytes, res_bytes`

func scanFlow(scan func(...any) error) (Flow, error) {
	var f Flow
	var started, ended int64
	var reqTrunc, resTrunc int
	if err := scan(
		&f.ID, &started, &ended, &f.DurationMs,
		&f.SourceIP, &f.Provider, &f.Label, &f.Mode,
		&f.Host, &f.Port, &f.Method, &f.URL, &f.Status,
		&f.SNI, &f.ALPN, &f.TLSVersion, &f.Cipher, &f.JA3, &f.JA3Hash,
		&f.ReqHeaders, &f.ReqBody, &reqTrunc, &f.ResHeaders, &f.ResBody, &resTrunc,
		&f.ReqBytes, &f.ResBytes,
	); err != nil {
		return Flow{}, err
	}
	f.StartedAt = time.UnixMilli(started)
	f.EndedAt = time.UnixMilli(ended)
	f.ReqTruncated = reqTrunc != 0
	f.ResTruncated = resTrunc != 0
	return f, nil
}

// Flows returns the newest flows first, bodies included.
func (s *Store) Flows(ctx context.Context, limit int) ([]Flow, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+flowColumns+" FROM flows ORDER BY started_at DESC, id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Flow
	for rows.Next() {
		f, err := scanFlow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) Flow(ctx context.Context, id int64) (Flow, error) {
	f, err := scanFlow(s.db.QueryRowContext(ctx, "SELECT "+flowColumns+" FROM flows WHERE id = ?", id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Flow{}, fmt.Errorf("%w: flow %d", ErrNotFound, id)
	}
	return f, err
}

// FlowSummary leaves out the headers, bodies and TLS details of a flow.
type FlowSummary struct {
	ID         int64
	StartedAt  time.Time
	DurationMs int64
	SourceIP   string
	Provider   string
	Label      string
	Mode       string
	Host       string
	Port       int
	Method     string
	URL        string
	Status     int
	ReqBytes   int64
	ResBytes   int64
}

// FlowFilter matches flows on every field that is set.
type FlowFilter struct {
	SourceIP      string
	Label         string
	Host          string
	StartedBefore time.Time
}

func (f FlowFilter) where() (clause string, args []any) {
	var conds []string
	add := func(cond string, arg any) {
		conds = append(conds, cond)
		args = append(args, arg)
	}
	if f.SourceIP != "" {
		add("source_ip = ?", f.SourceIP)
	}
	if f.Label != "" {
		add("label = ?", f.Label)
	}
	if f.Host != "" {
		add("host = ?", f.Host)
	}
	if !f.StartedBefore.IsZero() {
		add("started_at < ?", f.StartedBefore.UnixMilli())
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// FlowSummaries returns the newest matching flows first.
func (s *Store) FlowSummaries(ctx context.Context, filter FlowFilter, limit int) ([]FlowSummary, error) {
	where, args := filter.where()
	rows, err := s.db.QueryContext(ctx, `
SELECT id, started_at, duration_ms, source_ip, provider, label, mode,
	host, port, method, url, status, req_bytes, res_bytes
FROM flows`+where+` ORDER BY started_at DESC, id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FlowSummary
	for rows.Next() {
		var f FlowSummary
		var started int64
		if err := rows.Scan(&f.ID, &started, &f.DurationMs, &f.SourceIP, &f.Provider, &f.Label, &f.Mode,
			&f.Host, &f.Port, &f.Method, &f.URL, &f.Status, &f.ReqBytes, &f.ResBytes); err != nil {
			return nil, err
		}
		f.StartedAt = time.UnixMilli(started)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) CountFlows(ctx context.Context, filter FlowFilter) (int64, error) {
	where, args := filter.where()
	var n int64
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM flows"+where, args...).Scan(&n)
	return n, err
}

// DeleteFlows with an empty filter deletes every flow.
func (s *Store) DeleteFlows(ctx context.Context, filter FlowFilter) (int64, error) {
	where, args := filter.where()
	res, err := s.db.ExecContext(ctx, "DELETE FROM flows"+where, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteFlowsBefore works in small steps, so that others can write in between.
func (s *Store) DeleteFlowsBefore(ctx context.Context, t time.Time) error {
	const step = 100
	for {
		res, err := s.db.ExecContext(ctx, "DELETE FROM flows WHERE id IN (SELECT id FROM flows WHERE started_at < ? LIMIT ?)", t.UnixMilli(), step)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n < step {
			return err
		}
	}
}

// Compact shrinks the database file, which deleting rows does not do. It fails
// if another process keeps the database busy.
func (s *Store) Compact(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, "VACUUM"); err != nil {
		return err
	}
	var busy, logged, checkpointed int
	if err := s.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logged, &checkpointed); err != nil {
		return err
	}
	if busy != 0 {
		return errors.New("store: database is busy")
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
