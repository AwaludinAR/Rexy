package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestImportWhileAnotherProcessWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rexy.db")
	var stores [2]*Store
	for i := range stores {
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		stores[i] = st
	}
	serve, cli := stores[0], stores[1]
	ctx := context.Background()
	if err := cli.UpsertProvider(ctx, Provider{Name: "free", Adapter: "static"}); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var writer sync.WaitGroup
	writer.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
			if err := serve.InsertFlows(ctx, []Flow{{Host: "example.com"}}); err != nil {
				t.Error(err)
				return
			}
		}
	})
	for i := range 100 {
		if _, err := cli.ImportEndpoints(ctx, "free", []ProviderEndpoint{{Protocol: "http", Addr: strconv.Itoa(i)}}, ImportOptions{}); err != nil {
			t.Errorf("import %d: %v", i, err)
			break
		}
	}
	close(stop)
	writer.Wait()
}

func TestOpenNewDatabaseAtTheSameTime(t *testing.T) {
	for range 10 {
		path := filepath.Join(t.TempDir(), "rexy.db")
		var openers sync.WaitGroup
		for range 4 {
			openers.Go(func() {
				st, err := Open(path)
				if err != nil {
					t.Error(err)
					return
				}
				st.Close()
			})
		}
		openers.Wait()
	}
}

func TestUpgradeDatabaseAtTheSameTime(t *testing.T) {
	migs, err := loadMigrations(migrationsFS)
	if err != nil {
		t.Fatal(err)
	}
	current := migs[len(migs)-1].version
	next := fstest.MapFS{
		fmt.Sprintf("migrations/%04d_next.sql", current+1): {Data: []byte("CREATE TABLE next (id INTEGER)")},
	}
	for _, m := range migs {
		next["migrations/"+m.name] = &fstest.MapFile{Data: []byte(m.sql)}
	}
	for range 10 {
		dir := t.TempDir()
		path := filepath.Join(dir, "rexy.db")
		var stores [4]*Store
		for i := range stores {
			if stores[i], err = Open(path); err != nil {
				t.Fatal(err)
			}
			defer stores[i].Close()
		}
		var upgrades sync.WaitGroup
		for _, st := range stores {
			upgrades.Go(func() {
				if err := backupBeforeMigrateFS(st.db, path, next); err != nil {
					t.Error(err)
					return
				}
				if err := migrateFS(st.db, next); err != nil {
					t.Error(err)
				}
			})
		}
		upgrades.Wait()

		backups, err := filepath.Glob(path + ".v*")
		if err != nil || len(backups) != 1 {
			t.Fatalf("backups = %v, %v; want one", backups, err)
		}
		if info, err := os.Stat(backups[0]); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
			t.Fatalf("backup = %v, %v", info, err)
		}
		saved, err := sql.Open("sqlite", backups[0])
		if err != nil {
			t.Fatal(err)
		}
		var version int
		if err := saved.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != current {
			t.Errorf("backup version = %d, %v; want %d", version, err, current)
		}
		saved.Close()
	}
}
