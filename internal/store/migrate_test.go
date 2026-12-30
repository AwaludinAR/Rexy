package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/fstest"
)

func openRaw(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func userVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestMigrateFromV1KeepsData(t *testing.T) {
	v1 := fstest.MapFS{
		"migrations/0001_init.sql": &fstest.MapFile{Data: []byte(
			"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL);")},
	}
	v2 := fstest.MapFS{
		"migrations/0001_init.sql": v1["migrations/0001_init.sql"],
		"migrations/0002_add_note.sql": &fstest.MapFile{Data: []byte(
			"ALTER TABLE items ADD COLUMN note TEXT NOT NULL DEFAULT 'x';\nUPDATE items SET note = 'backfilled';")},
	}
	db := openRaw(t)

	if err := migrateFS(db, v1); err != nil {
		t.Fatalf("migrate v1: %v", err)
	}
	if got := userVersion(t, db); got != 1 {
		t.Fatalf("version = %d, want 1", got)
	}
	if _, err := db.Exec("INSERT INTO items (name) VALUES ('keep')"); err != nil {
		t.Fatal(err)
	}

	if err := migrateFS(db, v2); err != nil {
		t.Fatalf("migrate v2: %v", err)
	}
	if got := userVersion(t, db); got != 2 {
		t.Fatalf("version = %d, want 2", got)
	}
	var name, note string
	if err := db.QueryRow("SELECT name, note FROM items WHERE id = 1").Scan(&name, &note); err != nil {
		t.Fatal(err)
	}
	if name != "keep" || note != "backfilled" {
		t.Fatalf("row = %q, %q; want keep, backfilled", name, note)
	}

	if err := migrateFS(db, v2); err != nil {
		t.Fatalf("rerun v2: %v", err)
	}
}

func TestBackupBeforeMigrate(t *testing.T) {
	v1 := fstest.MapFS{
		"migrations/0001_init.sql": &fstest.MapFile{Data: []byte(
			"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL);")},
	}
	v2 := fstest.MapFS{
		"migrations/0001_init.sql": v1["migrations/0001_init.sql"],
		"migrations/0002_add_note.sql": &fstest.MapFile{Data: []byte(
			"ALTER TABLE items ADD COLUMN note TEXT NOT NULL DEFAULT '';")},
	}
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrateFS(db, v1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO items (name) VALUES ('keep')"); err != nil {
		t.Fatal(err)
	}

	if err := backupBeforeMigrateFS(db, path, v2); err != nil {
		t.Fatalf("backupBeforeMigrateFS: %v", err)
	}
	backup := path + ".v1.bak"
	info, err := os.Stat(backup)
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("backup perms = %o, want 600", perm)
	}
	if err := backupBeforeMigrateFS(db, path, v2); err != nil {
		t.Fatalf("second backupBeforeMigrateFS: %v", err)
	}

	bdb, err := sql.Open("sqlite", backup)
	if err != nil {
		t.Fatal(err)
	}
	defer bdb.Close()
	var name string
	if err := bdb.QueryRow("SELECT name FROM items WHERE id = 1").Scan(&name); err != nil {
		t.Fatalf("backup content: %v", err)
	}
	if name != "keep" {
		t.Fatalf("backup row = %q", name)
	}

	if err := migrateFS(db, v2); err != nil {
		t.Fatal(err)
	}
	if got := userVersion(t, db); got != 2 {
		t.Fatalf("version after migrate = %d, want 2", got)
	}
}

func TestMigrateRefusesNewerSchema(t *testing.T) {
	fsys := fstest.MapFS{
		"migrations/0001_init.sql": &fstest.MapFile{Data: []byte("CREATE TABLE t (id INTEGER);")},
	}
	db := openRaw(t)
	if _, err := db.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	if err := migrateFS(db, fsys); err == nil {
		t.Fatal("migrateFS accepted a newer schema version")
	}
}

func TestEmbeddedSchemaIsCurrent(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "rexy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var v int
	if err := st.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	migs, err := loadMigrations(migrationsFS)
	if err != nil {
		t.Fatal(err)
	}
	if v != migs[len(migs)-1].version {
		t.Fatalf("schema version %d, latest migration %d", v, migs[len(migs)-1].version)
	}
}
