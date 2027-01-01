package dbopen

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/ncruces/go-sqlite3"
)

func TestOpenPlainAndPragmas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain.db")
	db, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	var journalMode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var tempStore int
	if err := db.QueryRow(`PRAGMA temp_store`).Scan(&tempStore); err != nil {
		t.Fatalf("query temp_store: %v", err)
	}
	if tempStore != 2 {
		t.Fatalf("temp_store = %d, want 2 (MEMORY)", tempStore)
	}

	var busyTimeout int
	if err := db.QueryRow(`PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatalf("query busy_timeout: %v", err)
	}
	if busyTimeout != DefaultBusyTimeoutMs {
		t.Fatalf("busy_timeout = %d, want %d", busyTimeout, DefaultBusyTimeoutMs)
	}
}

func TestErrorClassifiers(t *testing.T) {
	if IsBusy(nil) {
		t.Error("IsBusy(nil) = true, want false")
	}
	if !IsBusy(sqlite3.BUSY) {
		t.Error("IsBusy(sqlite3.BUSY) = false, want true")
	}
	if !IsBusy(errors.New("wrapped: database is locked")) {
		t.Error("IsBusy(string database is locked) = false, want true")
	}
	if !IsBusy(errors.New("SQLITE_BUSY")) {
		t.Error("IsBusy(string SQLITE_BUSY) = false, want true")
	}
	if IsBusy(errors.New("other error")) {
		t.Error("IsBusy(other) = true, want false")
	}

	if IsUniqueConstraint(nil) {
		t.Error("IsUniqueConstraint(nil) = true, want false")
	}
	if !IsUniqueConstraint(sqlite3.CONSTRAINT_UNIQUE) {
		t.Error("IsUniqueConstraint(CONSTRAINT_UNIQUE) = false, want true")
	}
	if !IsUniqueConstraint(sqlite3.CONSTRAINT_PRIMARYKEY) {
		t.Error("IsUniqueConstraint(CONSTRAINT_PRIMARYKEY) = false, want true")
	}
	if !IsUniqueConstraint(errors.New("UNIQUE constraint failed: users.email")) {
		t.Error("IsUniqueConstraint(string) = false, want true")
	}
	if IsUniqueConstraint(errors.New("other error")) {
		t.Error("IsUniqueConstraint(other) = true, want false")
	}
}

func TestOpenRealConstraintAndBusyErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.db")
	db, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`CREATE TABLE items (id TEXT PRIMARY KEY, val TEXT UNIQUE)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO items (id, val) VALUES ('a', '1')`); err != nil {
		t.Fatalf("insert 1: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO items (id, val) VALUES ('a', '2')`); !IsUniqueConstraint(err) {
		t.Fatalf("PK violation error = %v, want IsUniqueConstraint=true", err)
	}
	if _, err := db.Exec(`INSERT INTO items (id, val) VALUES ('b', '1')`); !IsUniqueConstraint(err) {
		t.Fatalf("UNIQUE violation error = %v, want IsUniqueConstraint=true", err)
	}

	// 別接続で書き込みロックを保持し、busy_timeout=0 の接続から書くと IsBusy が true になること。
	if _, err := db.Exec(`BEGIN IMMEDIATE`); err != nil {
		t.Fatalf("begin immediate: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO items (id, val) VALUES ('lock', 'lock')`); err != nil {
		t.Fatalf("insert in tx: %v", err)
	}
	defer func() { _, _ = db.Exec(`ROLLBACK`) }()

	db2, err := Open(path, Options{ZeroBusyTimeout: true})
	if err != nil {
		t.Fatalf("Open db2: %v", err)
	}
	defer db2.Close()

	if _, err := db2.Exec(`INSERT INTO items (id, val) VALUES ('c', '3')`); !IsBusy(err) {
		t.Fatalf("busy write error = %v, want IsBusy=true", err)
	}
}
