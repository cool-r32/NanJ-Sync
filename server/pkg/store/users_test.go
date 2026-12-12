package store

// WishList 06: ユーザーテーブル・認証・移行のテストや。

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func openUsersTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestCreateAndVerifyUser(t *testing.T) {
	st := openUsersTestStore(t)
	ctx := context.Background()

	if err := st.CreateUser(ctx, "alice", "alice-pass", false); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	user, ok, err := st.VerifyUserPassword(ctx, "alice", "alice-pass")
	if err != nil || !ok {
		t.Fatalf("VerifyUserPassword(correct) = %+v, %v, %v; want ok", user, ok, err)
	}
	if user.Username != "alice" || user.IsAdmin {
		t.Fatalf("user = %+v, want alice non-admin", user)
	}
	if _, ok, err := st.VerifyUserPassword(ctx, "alice", "wrong"); err != nil || ok {
		t.Fatalf("VerifyUserPassword(wrong) = ok %v, err %v; want not ok", ok, err)
	}
	if _, ok, err := st.VerifyUserPassword(ctx, "nobody", "alice-pass"); err != nil || ok {
		t.Fatalf("VerifyUserPassword(unknown) = ok %v, err %v; want not ok", ok, err)
	}
	if err := st.CreateUser(ctx, "alice", "other", true); !errors.Is(err, ErrUserExists) {
		t.Fatalf("CreateUser(duplicate) err = %v, want ErrUserExists", err)
	}
	// 同じパスワードでもソルトはユーザーごとに違うんや。
	if err := st.CreateUser(ctx, "bob", "alice-pass", false); err != nil {
		t.Fatalf("CreateUser(bob): %v", err)
	}
	var aliceHash, bobHash, aliceSalt, bobSalt []byte
	if err := st.db.QueryRowContext(ctx,
		`SELECT password_hash, salt FROM users WHERE username = 'alice'`).Scan(&aliceHash, &aliceSalt); err != nil {
		t.Fatalf("read alice row: %v", err)
	}
	if err := st.db.QueryRowContext(ctx,
		`SELECT password_hash, salt FROM users WHERE username = 'bob'`).Scan(&bobHash, &bobSalt); err != nil {
		t.Fatalf("read bob row: %v", err)
	}
	if string(aliceSalt) == string(bobSalt) || string(aliceHash) == string(bobHash) {
		t.Fatalf("same password produced same salt/hash; want per-user random salt")
	}
}

func TestCreateUserRejectsBadNames(t *testing.T) {
	st := openUsersTestStore(t)
	ctx := context.Background()
	for _, name := range []string{"", "-alice", "_alice", "alice bob", "alice/bob", "alice.bob", "あリス",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if err := st.CreateUser(ctx, name, "pass", false); !errors.Is(err, ErrInvalidUsername) {
			t.Errorf("CreateUser(%q) err = %v, want ErrInvalidUsername", name, err)
		}
	}
	for _, name := range []string{"a", "alice-1_2", "A9"} {
		if err := st.CreateUser(ctx, name, "pass", false); err != nil {
			t.Errorf("CreateUser(%q): %v, want ok", name, err)
		}
	}
	if err := st.CreateUser(ctx, "carol", "", false); err == nil {
		t.Errorf("CreateUser(empty password) = nil, want error")
	}
}

func TestLastAdminGuards(t *testing.T) {
	st := openUsersTestStore(t)
	ctx := context.Background()
	if err := st.CreateUser(ctx, "admin1", "pass", true); err != nil {
		t.Fatalf("CreateUser(admin1): %v", err)
	}
	if err := st.CreateUser(ctx, "alice", "pass", false); err != nil {
		t.Fatalf("CreateUser(alice): %v", err)
	}
	if err := st.DeleteUser(ctx, "admin1"); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("DeleteUser(last admin) err = %v, want ErrLastAdmin", err)
	}
	if err := st.SetUserAdmin(ctx, "admin1", false); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("SetUserAdmin(demote last admin) err = %v, want ErrLastAdmin", err)
	}
	// 2人目の管理者がおったら降格も削除もできるんや。
	if err := st.SetUserAdmin(ctx, "alice", true); err != nil {
		t.Fatalf("SetUserAdmin(promote alice): %v", err)
	}
	if err := st.SetUserAdmin(ctx, "admin1", false); err != nil {
		t.Fatalf("SetUserAdmin(demote admin1 with second admin): %v", err)
	}
	if err := st.DeleteUser(ctx, "admin1"); err != nil {
		t.Fatalf("DeleteUser(admin1 now normal): %v", err)
	}
	if err := st.DeleteUser(ctx, "ghost"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("DeleteUser(unknown) err = %v, want ErrUserNotFound", err)
	}
	if err := st.SetUserPassword(ctx, "ghost", "pass"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("SetUserPassword(unknown) err = %v, want ErrUserNotFound", err)
	}
}

func TestDeleteUserCascadesData(t *testing.T) {
	st := openUsersTestStore(t)
	ctx := context.Background()
	if err := st.CreateUser(ctx, "admin1", "pass", true); err != nil {
		t.Fatalf("CreateUser(admin1): %v", err)
	}
	if err := st.CreateUser(ctx, "alice", "pass", false); err != nil {
		t.Fatalf("CreateUser(alice): %v", err)
	}
	if _, err := st.AddThread(ctx, "alice", "https://egg.5ch.io/test/read.cgi/software/1234567890/", "t", "", 1); err != nil {
		t.Fatalf("AddThread(alice): %v", err)
	}
	if _, err := st.AddThread(ctx, "admin1", "https://egg.5ch.io/test/read.cgi/software/1234567890/", "t", "", 1); err != nil {
		t.Fatalf("AddThread(admin1): %v", err)
	}
	if err := st.SetFontSizePercent(ctx, "alice", 80); err != nil {
		t.Fatalf("SetFontSizePercent(alice): %v", err)
	}
	if err := st.DeleteUser(ctx, "alice"); err != nil {
		t.Fatalf("DeleteUser(alice): %v", err)
	}
	threads, err := st.ListThreads(ctx, "alice")
	if err != nil || len(threads) != 0 {
		t.Fatalf("alice threads after delete = %v, %v; want none", threads, err)
	}
	threads, err = st.ListThreads(ctx, "admin1")
	if err != nil || len(threads) != 1 {
		t.Fatalf("admin1 threads after alice delete = %v, %v; want 1 kept", threads, err)
	}
	if percent, err := st.FontSizePercent(ctx, "alice"); err != nil || percent != 100 {
		t.Fatalf("alice font after delete = %d, %v; want default 100", percent, err)
	}
}

// 設定はユーザー別や: 片方の変更がもう片方に漏れたらあかん。
func TestSettingsIsolatedPerUser(t *testing.T) {
	st := openUsersTestStore(t)
	ctx := context.Background()

	if err := st.SetDeletionSyncEnabled(ctx, "alice", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled(alice): %v", err)
	}
	if enabled, err := st.DeletionSyncEnabled(ctx, "bob"); err != nil || enabled {
		t.Fatalf("bob deletion sync = %v, %v; want OFF (new-user default)", enabled, err)
	}
	if err := st.SetDefaultViewTree(ctx, "alice", true); err != nil {
		t.Fatalf("SetDefaultViewTree(alice): %v", err)
	}
	if tree, err := st.DefaultViewTree(ctx, "bob"); err != nil || tree {
		t.Fatalf("bob view tree = %v, %v; want normal", tree, err)
	}
	if err := st.SetFontSizePercent(ctx, "alice", 70); err != nil {
		t.Fatalf("SetFontSizePercent(alice): %v", err)
	}
	if percent, err := st.FontSizePercent(ctx, "bob"); err != nil || percent != 100 {
		t.Fatalf("bob font = %d, %v; want 100", percent, err)
	}
	if err := st.SetBBSMenuURLs(ctx, "alice", "https://menu.example/bbsmenu.html"); err != nil {
		t.Fatalf("SetBBSMenuURLs(alice): %v", err)
	}
	if urls, err := st.BBSMenuURLs(ctx, "bob"); err != nil || urls != "" {
		t.Fatalf("bob menu urls = %q, %v; want empty", urls, err)
	}
}

// 旧形式 (全体で1つ) の settings を持つ DB を開いたら、現在の
// ユーザーへ割り当てられて、削除同期 ON が消えへんことや。
// 2回開いても (冪等) 壊れへんことも見るで。
func TestMigrationFromLegacySettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		INSERT INTO settings (key, value) VALUES
			('deletion_sync_enabled', '1'),
			('default_view_mode', 'tree'),
			('font_size_percent', '80'),
			('bbsmenu_urls', 'https://menu.example/bbsmenu.html')`); err != nil {
		t.Fatalf("seed legacy settings: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close seed db: %v", err)
	}

	for round := 0; round < 2; round++ {
		st, err := Open(path)
		if err != nil {
			t.Fatalf("round %d Open: %v", round, err)
		}
		ctx := context.Background()
		if err := st.BootstrapLegacyAdmin(ctx, "yasu", "yasu-pass"); err != nil {
			t.Fatalf("round %d BootstrapLegacyAdmin: %v", round, err)
		}
		if enabled, err := st.DeletionSyncEnabled(ctx, "yasu"); err != nil || !enabled {
			t.Fatalf("round %d yasu deletion sync = %v, %v; want ON preserved", round, enabled, err)
		}
		if tree, err := st.DefaultViewTree(ctx, "yasu"); err != nil || !tree {
			t.Fatalf("round %d yasu view tree = %v, %v; want tree preserved", round, tree, err)
		}
		if percent, err := st.FontSizePercent(ctx, "yasu"); err != nil || percent != 80 {
			t.Fatalf("round %d yasu font = %d, %v; want 80 preserved", round, percent, err)
		}
		if urls, err := st.BBSMenuURLs(ctx, "yasu"); err != nil || urls != "https://menu.example/bbsmenu.html" {
			t.Fatalf("round %d yasu menu urls = %q, %v; want preserved", round, urls, err)
		}
		// 他のユーザーには旧設定が漏れへんのや。
		if enabled, err := st.DeletionSyncEnabled(ctx, "alice"); err != nil || enabled {
			t.Fatalf("round %d alice deletion sync = %v, %v; want OFF", round, enabled, err)
		}
		user, ok, err := st.VerifyUserPassword(ctx, "yasu", "yasu-pass")
		if err != nil || !ok || !user.IsAdmin {
			t.Fatalf("round %d yasu = %+v, ok %v, err %v; want admin", round, user, ok, err)
		}
		if err := st.Close(); err != nil {
			t.Fatalf("round %d Close: %v", round, err)
		}
	}
}

// Bootstrap は既存ユーザーのパスワードも管理者フラグも
// 上書きせえへんのや (環境変数はフォールバックやからな)。
func TestBootstrapDoesNotOverwrite(t *testing.T) {
	st := openUsersTestStore(t)
	ctx := context.Background()
	if err := st.BootstrapLegacyAdmin(ctx, "yasu", "first-pass"); err != nil {
		t.Fatalf("BootstrapLegacyAdmin: %v", err)
	}
	if err := st.SetUserPassword(ctx, "yasu", "changed-pass"); err != nil {
		t.Fatalf("SetUserPassword: %v", err)
	}
	if err := st.BootstrapLegacyAdmin(ctx, "yasu", "first-pass"); err != nil {
		t.Fatalf("BootstrapLegacyAdmin again: %v", err)
	}
	if _, ok, err := st.VerifyUserPassword(ctx, "yasu", "changed-pass"); err != nil || !ok {
		t.Fatalf("changed password no longer works: ok %v, err %v", ok, err)
	}
	if _, ok, err := st.VerifyUserPassword(ctx, "yasu", "first-pass"); err != nil || ok {
		t.Fatalf("old env password works against DB: ok %v, err %v; want not ok", ok, err)
	}
	users, err := st.ListUsers(ctx)
	if err != nil || len(users) != 1 {
		t.Fatalf("users = %v, %v; want exactly yasu", users, err)
	}
}

// WishList 06 二周目レビュー指摘2: 正規化 (大文字化 + "-"→"_")
// でぶつかるユーザー名は作れへんのや。接尾辞付き環境変数と
// jar ファイル名の衝突を両方防ぐためやで。
func TestCreateUserRejectsNormalizedCollision(t *testing.T) {
	st := openUsersTestStore(t)
	ctx := context.Background()
	if err := st.CreateUser(ctx, "a-b", "pass", false); err != nil {
		t.Fatalf("CreateUser(a-b): %v", err)
	}
	if err := st.CreateUser(ctx, "a_b", "pass", false); !errors.Is(err, ErrUsernameCollision) {
		t.Fatalf("CreateUser(a_b) err = %v, want ErrUsernameCollision", err)
	}
	if err := st.CreateUser(ctx, "A-B", "pass", false); !errors.Is(err, ErrUsernameCollision) {
		t.Fatalf("CreateUser(A-B) err = %v, want ErrUsernameCollision", err)
	}
	if err := st.CreateUser(ctx, "alice", "pass", false); err != nil {
		t.Fatalf("CreateUser(alice): %v", err)
	}
	if err := st.CreateUser(ctx, "Alice", "pass", false); !errors.Is(err, ErrUsernameCollision) {
		t.Fatalf("CreateUser(Alice) err = %v, want ErrUsernameCollision", err)
	}
	// ぶつからん名前は普通に作れるんや。
	if err := st.CreateUser(ctx, "a-c", "pass", false); err != nil {
		t.Fatalf("CreateUser(a-c): %v", err)
	}
}

// 指摘7: 管理者2人を並行に降格・削除しても管理者ゼロには
// ならへんのや (条件付き UPDATE/DELETE の原子性や)。
func TestLastAdminGuardConcurrent(t *testing.T) {
	for attempt := 0; attempt < 20; attempt++ {
		st := openUsersTestStore(t)
		ctx := context.Background()
		if err := st.CreateUser(ctx, "admin1", "pass", true); err != nil {
			t.Fatalf("CreateUser(admin1): %v", err)
		}
		if err := st.CreateUser(ctx, "admin2", "pass", true); err != nil {
			t.Fatalf("CreateUser(admin2): %v", err)
		}
		done := make(chan error, 2)
		go func() { done <- st.SetUserAdmin(ctx, "admin1", false) }()
		go func() { done <- st.DeleteUser(ctx, "admin2") }()
		<-done
		<-done
		users, err := st.ListUsers(ctx)
		if err != nil {
			t.Fatalf("ListUsers: %v", err)
		}
		admins := 0
		for _, u := range users {
			if u.IsAdmin {
				admins++
			}
		}
		if admins == 0 {
			t.Fatalf("attempt %d: zero admins left (users=%+v)", attempt, users)
		}
		_ = st.Close()
	}
}
