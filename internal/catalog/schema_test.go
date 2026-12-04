package catalog

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCurrentSchemaReopenPreservesCatalogue(t *testing.T) {
	root := t.TempDir()
	s, e := OpenWithDefaults(root)
	if e != nil {
		t.Fatal(e)
	}
	addTestPresets(t, s, "us-nyc", "uk-london")
	channels, e := s.Channels()
	if e != nil || len(channels) != 258 {
		t.Fatal(len(channels), e)
	}
	s.Close()
	s, e = Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	again, e := s.Channels()
	if e != nil || len(again) != len(channels) || again[0].ID != channels[0].ID {
		t.Fatal("channel identity changed", e)
	}
	var version int
	s.DB.QueryRow("PRAGMA user_version").Scan(&version)
	if version != 9 {
		t.Fatal(version)
	}
}
func TestOlderAndUnversionedDatabasesArePreserved(t *testing.T) {
	for _, v := range []int{0, 1, 7, 10} {
		t.Run(fmt.Sprint(v), func(t *testing.T) {
			root := t.TempDir()
			os.MkdirAll(filepath.Join(root, "database"), 0700)
			db, e := sql.Open("sqlite", filepath.Join(root, "database/antennarr.db"))
			if e != nil {
				t.Fatal(e)
			}
			db.Exec("CREATE TABLE preserved(value TEXT); INSERT INTO preserved VALUES('keep')")
			db.Exec(fmt.Sprintf("PRAGMA user_version=%d", v))
			db.Close()
			s, e := Open(root)
			if e == nil {
				s.Close()
				t.Fatal("unsupported database accepted")
			}
			if v > 0 && v < 8 && !strings.Contains(e.Error(), "Beta 2") {
				t.Fatal(e)
			}
			db, _ = sql.Open("sqlite", filepath.Join(root, "database/antennarr.db"))
			defer db.Close()
			var value string
			if e = db.QueryRow("SELECT value FROM preserved").Scan(&value); e != nil || value != "keep" {
				t.Fatal("existing data changed", value, e)
			}
		})
	}
}

func TestCatalogueUsesItsOwnDatabaseDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "database")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if s, err := Open(root); err == nil {
		s.Close()
		t.Fatal("opened a database outside the appdata root")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatal("unexpected external files", entries, err)
	}
}

func TestNonRegularSQLiteEntriesRejectedBeforeOpeningDatabase(t *testing.T) {
	for _, name := range []string{"antennarr.db", "antennarr.db-wal", "antennarr.db-shm", "antennarr.db-journal"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dbDir := filepath.Join(root, "database")
			if err := os.MkdirAll(filepath.Join(dbDir, name), 0700); err != nil {
				t.Fatal(err)
			}
			if s, err := Open(root); err == nil {
				s.Close()
				t.Fatal("accepted a directory where a SQLite file belongs")
			} else {
				var issue *StartupError
				if !errors.As(err, &issue) || issue.Stage != "inspect database file" {
					t.Fatalf("SQLite entry was not rejected by preflight: %v", err)
				}
			}
			entries, err := os.ReadDir(dbDir)
			if err != nil || len(entries) != 1 || entries[0].Name() != name {
				t.Fatalf("database files changed during failed preflight: %v, %v", entries, err)
			}
		})
	}
}

func TestSQLiteFilenameCannotBeALink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "database")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "archive"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("archive", filepath.Join(dir, "antennarr.db")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	s, err := Open(root)
	if s != nil {
		s.Close()
	}
	var issue *StartupError
	if !errors.As(err, &issue) || issue.Stage != "inspect database file" {
		t.Fatal("linked filename was not rejected by preflight")
	}
}
