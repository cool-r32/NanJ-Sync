package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

func TestPerUserTablesCoversAllUsernameTables(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	listed := make(map[string]bool, len(perUserTables))
	for _, tbl := range perUserTables {
		listed[tbl] = true
	}
	// users テーブル自体は DeleteUser が条件付き DELETE で個別に消すため対象外。
	// email_codes は createUser 時の事前掃除でサインアップ完了直前の行を消したら
	// あかんため perUserTables から外し、DeleteUser 側で明示的に掃除するで。
	excluded := map[string]bool{
		"users":       true,
		"email_codes": true,
	}

	rows, err := st.db.QueryContext(ctx, `
		SELECT name FROM sqlite_master
		WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
		ORDER BY name
	`)
	if err != nil {
		t.Fatalf("query tables: %v", err)
	}
	defer rows.Close()

	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table: %v", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate tables: %v", err)
	}

	for _, tbl := range tables {
		hasUser, err := tableHasColumn(ctx, st.db, tbl, "username")
		if err != nil {
			t.Fatalf("tableHasColumn(%s): %v", tbl, err)
		}
		if hasUser && !listed[tbl] && !excluded[tbl] {
			t.Errorf("table %q has username column but is missing from perUserTables", tbl)
		}
	}
	for _, tbl := range perUserTables {
		exists, err := tableExists(ctx, st.db, tbl)
		if err != nil {
			t.Fatalf("tableExists(%s): %v", tbl, err)
		}
		if !exists {
			t.Errorf("perUserTables entry %q does not exist in schema", tbl)
		}
	}
}

func TestUsernameValidationAndCollisionParityWithConfig(t *testing.T) {
	cases := []string{
		"alice", "Alice-1", "a_b", "0user", "", "-bad", "_bad",
		"has space", "a/b", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	for _, c := range cases {
		if got, want := ValidUsername(c), config.ValidUsername(c); got != want {
			t.Errorf("ValidUsername(%q) = %v, config = %v", c, got, want)
		}
		if got, want := UsernameCollisionKey(c), config.EnvSuffix(c); got != want {
			t.Errorf("UsernameCollisionKey(%q) = %q, config.EnvSuffix = %q", c, got, want)
		}
	}
}
