package database

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func legacyCatalog(t *testing.T, ddl string, version int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "catalog.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl + fmt.Sprintf("; PRAGMA user_version = %d", version)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenRejectsNewerCatalogWithoutWrites(t *testing.T) {
	path := legacyCatalog(t, "CREATE TABLE future_only(id INTEGER); INSERT INTO future_only VALUES (7)", schemaVersion+1)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err == nil {
		db.Close()
		t.Fatal("accepted newer schema")
	}
	if !strings.Contains(err.Error(), "newer than supported") {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("rejected database changed (including its journal mode): %v", err)
	}
}

func TestMigratePreservesPhotosAndAssociations(t *testing.T) {
	for _, version := range []int{0, 1} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			path := legacyCatalog(t, Schema+`
				ALTER TABLE photos DROP COLUMN revision;
				ALTER TABLE photos DROP COLUMN preview_status;
				ALTER TABLE photos DROP COLUMN preview_reason;
				INSERT INTO photos (id,file_path,file_hash,file_size,last_modified)
				VALUES (42, 'legacy.jpg','old',5,CURRENT_TIMESTAMP);
				INSERT INTO tags VALUES (1,'saved');
				INSERT INTO photo_tags VALUES (42,1)`, version)
			for range 2 {
				db, err := Open(path)
				if err != nil {
					t.Fatal(err)
				}
				var status, reason, name, hash, mode string
				var revision int
				err = db.QueryRow(`SELECT preview_status,preview_reason,revision,name,file_hash
					FROM photos p JOIN photo_tags pt ON p.id=pt.photo_id JOIN tags t ON t.id=pt.tag_id
					WHERE p.id=42`).Scan(&status, &reason, &revision, &name, &hash)
				if err != nil || status != "unknown" || reason != "" || revision != 0 || name != "saved" || hash != "old" {
					t.Fatalf("unexpected migrated photo %q %q %d %q %q: %v", status, reason, revision, name, hash, err)
				}
				if err = db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
					t.Fatalf("expected WAL, got %q: %v", mode, err)
				}
				db.Close()
			}
		})
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	// Seed insertion fails after schema creation. No partial tables, version
	// bump or journal change should survive.
	path := legacyCatalog(t, "CREATE TABLE facet_metadata (wrong_shape INTEGER)", 1)
	if db, err := Open(path); err == nil {
		db.Close()
		t.Fatal("expected seed failure")
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count, version int
	var journal string
	if err = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type='table'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("partial migration: %d tables, %v", count, err)
	}
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatal(version, err)
	}
	if err = db.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil || journal != "delete" {
		t.Fatal(journal, err)
	}
}
