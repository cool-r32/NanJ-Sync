package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

func assertTablesMatchPerUserList(t *testing.T, ctx context.Context, db *sql.DB, label string, perUser []string, excluded map[string]bool) {
	t.Helper()
	listed := make(map[string]bool, len(perUser))
	for _, tbl := range perUser {
		listed[tbl] = true
	}

	rows, err := db.QueryContext(ctx, `
		SELECT name FROM sqlite_master
		WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
		ORDER BY name
	`)
	if err != nil {
		t.Fatalf("%s query tables: %v", label, err)
	}
	defer rows.Close()

	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("%s scan table: %v", label, err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s iterate tables: %v", label, err)
	}

	for _, tbl := range tables {
		hasUser, err := tableHasColumn(ctx, db, tbl, "username")
		if err != nil {
			t.Fatalf("%s tableHasColumn(%s): %v", label, tbl, err)
		}
		if hasUser && !listed[tbl] && !excluded[tbl] {
			t.Errorf("%s table %q has username column but is missing from per-user list", label, tbl)
		}
	}
	for _, tbl := range perUser {
		exists, err := tableExists(ctx, db, tbl)
		if err != nil {
			t.Fatalf("%s tableExists(%s): %v", label, tbl, err)
		}
		if !exists {
			t.Errorf("%s per-user entry %q does not exist in schema", label, tbl)
		}
	}
}

func TestPerUserTablesCoversAllUsernameTables(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// users テーブル自体は DeleteUser が条件付き DELETE で個別に消すため対象外。
	// email_codes は createUser 時の事前掃除でサインアップ完了直前の行を消しては
	// いけないため perUserTables から外し、DeleteUser / WithdrawUser 側で明示的に掃除する。
	// withdrawn_users は退会済みユーザー名の再取得を防ぐ恒久予約テーブルのため対象外。
	excluded := map[string]bool{
		"users":           true,
		"email_codes":     true,
		"withdrawn_users": true,
	}
	assertTablesMatchPerUserList(t, ctx, st.db, "userDB", perUserTables, excluded)

	// 旧 3 テーブルはユーザー DB に存在しないこと。
	for _, legacy := range []string{"read_history", "post_history", "sync_logs"} {
		exists, err := tableExists(ctx, st.db, legacy)
		if err != nil {
			t.Fatalf("tableExists(%s): %v", legacy, err)
		}
		if exists {
			t.Errorf("legacy table %q must not exist in user DB", legacy)
		}
	}

	// 読み込み DB と書き込み DB を作成してテーブル一覧を検査する。
	if err := st.RecordRead(ctx, "alice", "https://example.invalid/t/1/", "スレ1"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}
	if err := st.RecordPost(ctx, "alice", "https://example.invalid/t/1/", "スレ1", "本文"); err != nil {
		t.Fatalf("RecordPost: %v", err)
	}
	day := dayForTime(nowFunc())
	if _, err := st.readPool.withExistingReadDB(ctx, day, func(db *sql.DB) error {
		assertTablesMatchPerUserList(t, ctx, db, "readDB", perUserReadTables, nil)
		return nil
	}); err != nil {
		t.Fatalf("inspect readDB: %v", err)
	}
	if _, err := st.postPool.withExistingReadDB(ctx, day, func(db *sql.DB) error {
		assertTablesMatchPerUserList(t, ctx, db, "postDB", perUserPostTables, nil)
		return nil
	}); err != nil {
		t.Fatalf("inspect postDB: %v", err)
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
