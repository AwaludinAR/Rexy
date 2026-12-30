package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// UpstreamSID returns sid itself if the session was never rotated.
func (s *Store) UpstreamSID(ctx context.Context, provider, sid string) (string, error) {
	var upstreamSID string
	err := s.db.QueryRowContext(ctx, "SELECT upstream_sid FROM sessions WHERE provider = ? AND sid = ?", provider, sid).Scan(&upstreamSID)
	if errors.Is(err, sql.ErrNoRows) {
		return sid, nil
	}
	return upstreamSID, err
}

func (s *Store) RotateSession(ctx context.Context, provider, sid, upstreamSID string) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO sessions (provider, sid, upstream_sid, rotated_at) VALUES (?, ?, ?, ?)
ON CONFLICT(provider, sid) DO UPDATE SET
	upstream_sid = excluded.upstream_sid,
	rotated_at = excluded.rotated_at`,
		provider, sid, upstreamSID, time.Now().UnixMilli())
	return err
}
