package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var ErrNotFound = errors.New("store: not found")

const busyTimeout = 5 * time.Second

type Provider struct {
	Name      string
	Adapter   string
	Account   string
	Endpoint  string
	Password  string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dataSource(filepath.ToSlash(path)))
	if err != nil {
		return nil, err
	}
	if err := connect(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := backupBeforeMigrate(db, path); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// connect retries by itself, because SQLite ignores the busy timeout while
// another process turns on WAL in a new database.
func connect(db *sql.DB) error {
	for deadline := time.Now().Add(busyTimeout); ; time.Sleep(10 * time.Millisecond) {
		err := db.Ping()
		var busy *sqlite.Error
		if !errors.As(err, &busy) || busy.Code()&0xff != sqlite3.SQLITE_BUSY || time.Now().After(deadline) {
			return err
		}
	}
}

// dataSource expects an absolute path with forward slashes. A Windows drive
// needs a slash in front, or SQLite reads "C:" as a host name.
func dataSource(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	q := url.Values{
		"_pragma": {
			fmt.Sprintf("busy_timeout(%d)", busyTimeout.Milliseconds()),
			"journal_mode(WAL)",
			"synchronous(NORMAL)",
			"foreign_keys(1)",
		},
		// A transaction that reads before it writes fails at once, without the
		// busy timeout, if another one wrote in between.
		"_txlock": {"immediate"},
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}
	return u.String()
}

func (s *Store) Close() error { return s.db.Close() }

func backupBeforeMigrate(db *sql.DB, path string) error {
	return backupBeforeMigrateFS(db, path, migrationsFS)
}

func backupBeforeMigrateFS(db *sql.DB, path string, fsys fs.FS) error {
	var current int
	if err := db.QueryRow("PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	if current == 0 {
		return nil
	}
	migs, err := loadMigrations(fsys)
	if err != nil {
		return err
	}
	if current >= migs[len(migs)-1].version {
		return nil
	}
	backup := fmt.Sprintf("%s.v%d.bak", path, current)
	if _, err := os.Stat(backup); err == nil {
		return nil
	}
	// Another process may be doing the same, so each writes its own file first.
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(backup)+".*")
	if err != nil {
		return fmt.Errorf("store: backup before migrate: %w", err)
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	quoted := strings.ReplaceAll(tmp.Name(), "'", "''")
	if _, err := db.Exec("VACUUM INTO '" + quoted + "'"); err != nil {
		return fmt.Errorf("store: backup before migrate: %w", err)
	}
	var after int
	if err := db.QueryRow("PRAGMA user_version").Scan(&after); err != nil {
		return err
	}
	if after != current {
		// The other process has migrated, and made its backup before that.
		return nil
	}
	if err := os.Rename(tmp.Name(), backup); err != nil {
		// Windows can refuse to replace the backup that another process has just
		// made. That one is just as good.
		if _, statErr := os.Stat(backup); statErr == nil {
			return nil
		}
		return fmt.Errorf("store: backup before migrate: %w", err)
	}
	return nil
}

func (s *Store) UpsertProvider(ctx context.Context, p Provider) error {
	now := time.Now().UnixMilli()
	created := p.CreatedAt.UnixMilli()
	if p.CreatedAt.IsZero() {
		created = now
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO providers (name, adapter, account, endpoint, password, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(name) DO UPDATE SET
	adapter = excluded.adapter,
	account = excluded.account,
	endpoint = excluded.endpoint,
	password = excluded.password,
	updated_at = excluded.updated_at`,
		p.Name, p.Adapter, p.Account, p.Endpoint, p.Password, created, now)
	return err
}

func (s *Store) Provider(ctx context.Context, name string) (Provider, error) {
	var p Provider
	var created, updated int64
	err := s.db.QueryRowContext(ctx, `
SELECT name, adapter, account, endpoint, password, created_at, updated_at
FROM providers WHERE name = ?`, name).
		Scan(&p.Name, &p.Adapter, &p.Account, &p.Endpoint, &p.Password, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Provider{}, fmt.Errorf("%w: provider %q", ErrNotFound, name)
	}
	if err != nil {
		return Provider{}, err
	}
	p.CreatedAt = time.UnixMilli(created)
	p.UpdatedAt = time.UnixMilli(updated)
	return p, nil
}

func (s *Store) Providers(ctx context.Context) ([]Provider, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT name, adapter, account, endpoint, password, created_at, updated_at
FROM providers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Provider
	for rows.Next() {
		var p Provider
		var created, updated int64
		if err := rows.Scan(&p.Name, &p.Adapter, &p.Account, &p.Endpoint, &p.Password, &created, &updated); err != nil {
			return nil, err
		}
		p.CreatedAt = time.UnixMilli(created)
		p.UpdatedAt = time.UnixMilli(updated)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) RemoveProvider(ctx context.Context, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "DELETE FROM providers WHERE name = ?", name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: provider %q", ErrNotFound, name)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM meta WHERE key = 'default_provider' AND value = ?", name); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DefaultProvider(ctx context.Context) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'default_provider'").Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

func (s *Store) SetDefaultProvider(ctx context.Context, name string) error {
	if _, err := s.Provider(ctx, name); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO meta (key, value) VALUES ('default_provider', ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, name)
	return err
}
