package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/dbopen"
)

func TestUserPostEnabledDefaultToggleAndCacheInvalidation(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "post_access.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.CreateUserWithEmail(ctx, "alice", "K9#mP2$vL7@q", "alice@example.invalid"); err != nil {
		t.Fatalf("CreateUserWithEmail: %v", err)
	}
	u, found, err := st.GetUser(ctx, "alice")
	if err != nil || !found {
		t.Fatalf("GetUser: found=%v err=%v", found, err)
	}
	if u.PostEnabled {
		t.Fatalf("new DB user PostEnabled = true, want false")
	}

	// 認証キャッシュを温めてからトグルし、即時反映されることを確認する。
	vu, ok, err := st.VerifyUserPassword(ctx, "alice", "K9#mP2$vL7@q")
	if err != nil || !ok || vu.PostEnabled {
		t.Fatalf("VerifyUserPassword before enable: ok=%v post=%v err=%v", ok, vu.PostEnabled, err)
	}

	if err := st.SetUserPostEnabled(ctx, "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled(true): %v", err)
	}
	if u, _, _ := st.GetUser(ctx, "alice"); !u.PostEnabled {
		t.Fatalf("GetUser after enable: PostEnabled = false, want true")
	}
	if u, _, _ := st.GetUserByEmail(ctx, "alice@example.invalid"); !u.PostEnabled {
		t.Fatalf("GetUserByEmail after enable: PostEnabled = false, want true")
	}
	if users, err := st.ListUsers(ctx); err != nil || len(users) != 1 || !users[0].PostEnabled {
		t.Fatalf("ListUsers after enable = %+v err=%v", users, err)
	}
	if vu, ok, err := st.VerifyUserPassword(ctx, "alice", "K9#mP2$vL7@q"); err != nil || !ok || !vu.PostEnabled {
		t.Fatalf("VerifyUserPassword after enable: ok=%v post=%v err=%v", ok, vu.PostEnabled, err)
	}

	if err := st.SetUserPostEnabled(ctx, "alice", false); err != nil {
		t.Fatalf("SetUserPostEnabled(false): %v", err)
	}
	if vu, ok, err := st.VerifyUserPassword(ctx, "alice", "K9#mP2$vL7@q"); err != nil || !ok || vu.PostEnabled {
		t.Fatalf("VerifyUserPassword after disable: ok=%v post=%v err=%v", ok, vu.PostEnabled, err)
	}
	if err := st.SetUserPostEnabled(ctx, "nobody", true); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("SetUserPostEnabled(nobody) = %v, want ErrUserNotFound", err)
	}
}

func TestPostHistoryIPMigrationCountAndWithdrawRetention(t *testing.T) {
	origNow := nowFunc
	day1 := time.Date(2026, 12, 29, 12, 0, 0, 0, time.Local)
	day2 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)
	now := day1
	nowFunc = func() time.Time { return now }
	defer func() { nowFunc = origNow }()

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "post_ip.db")

	// 既存形式（ip 列なし）の日次書き込み DB を事前作成して自動移行を検証する。
	day1Str := dayForTime(day1)
	postDir := PostDBDir(dbPath)
	if err := os.MkdirAll(postDir, 0o755); err != nil {
		t.Fatalf("mkdir post dir: %v", err)
	}
	legacyDB, err := dbopen.Open(filepath.Join(postDir, day1Str+".db"), dbopen.Options{DisableWAL: true})
	if err != nil {
		t.Fatalf("open legacy post db: %v", err)
	}
	if _, err := legacyDB.Exec(`
		CREATE TABLE post_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			title TEXT NOT NULL,
			excerpt TEXT NOT NULL,
			posted_at TEXT NOT NULL,
			posted_ns INTEGER NOT NULL DEFAULT 0,
			legacy_id INTEGER
		)
	`); err != nil {
		_ = legacyDB.Close()
		t.Fatalf("create legacy post db table: %v", err)
	}
	if _, err := legacyDB.Exec(`
		INSERT INTO post_history (username, url, title, excerpt, posted_at, posted_ns)
		VALUES ('legacyuser', 'https://example.invalid/t/1/', '旧スレ', '旧本文', ?, ?)
	`, day1.UTC().Format(time.RFC3339Nano), day1.UnixNano()); err != nil {
		_ = legacyDB.Close()
		t.Fatalf("seed legacy post db: %v", err)
	}
	_ = legacyDB.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.CreateUserWithEmail(ctx, "alice", "K9#mP2$vL7@q", "alice@example.invalid"); err != nil {
		t.Fatalf("CreateUserWithEmail: %v", err)
	}

	// 既存 DB が存在しない日のカウントはファイルを作らず 0 を返す。
	day2Str := dayForTime(day2)
	if n, err := st.CountPostHistoryForDay(ctx, "alice", day2Str); err != nil || n != 0 {
		t.Fatalf("CountPostHistoryForDay missing day = (%d, %v), want (0, nil)", n, err)
	}
	if _, err := os.Stat(filepath.Join(postDir, day2Str+".db")); !os.IsNotExist(err) {
		t.Fatalf("CountPostHistoryForDay must not create db file")
	}

	// day1 への追記で自動移行され、既存行 ip='' と新行 ip が共存する。
	if err := st.RecordPostWithIP(ctx, "alice", "https://example.invalid/t/2/", "新スレ", "新本文", "203.0.113.5"); err != nil {
		t.Fatalf("RecordPostWithIP day1: %v", err)
	}
	if err := st.RecordRead(ctx, "alice", "https://example.invalid/t/2/", "新スレ"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}

	// day2 に別 IP で追記し、日付ごとのカウントが分離されることを確認する。
	now = day2
	if err := st.RecordPostWithIP(ctx, "alice", "https://example.invalid/t/3/", "翌日スレ", "翌日本文", "2001:db8:aaaa:bbbb::"); err != nil {
		t.Fatalf("RecordPostWithIP day2: %v", err)
	}
	if n, err := st.CountPostHistoryForDay(ctx, "legacyuser", day1Str); err != nil || n != 1 {
		t.Fatalf("legacyuser day1 count = (%d, %v), want (1, nil)", n, err)
	}
	if n, err := st.CountPostHistoryForDay(ctx, "alice", day1Str); err != nil || n != 1 {
		t.Fatalf("alice day1 count = (%d, %v), want (1, nil)", n, err)
	}
	if n, err := st.CountTodayPostHistory(ctx, "alice"); err != nil || n != 1 {
		t.Fatalf("today (day2) count = (%d, %v), want (1, nil)", n, err)
	}

	// read_history / sync_logs には ip 列が存在しないこと。
	if _, err := st.readPool.withExistingReadDB(ctx, day1Str, func(db *sql.DB) error {
		for _, tbl := range []string{"read_history", "sync_logs"} {
			hasIP, err := tableHasColumn(ctx, db, tbl, "ip")
			if err != nil {
				return err
			}
			if hasIP {
				t.Errorf("%s must not have ip column", tbl)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("inspect read db: %v", err)
	}

	// セルフ退会後も post_history.ip が保持されること。
	_, tokID, err := st.IssueWithdrawToken(ctx, "alice", "alice@example.invalid")
	if err != nil {
		t.Fatalf("IssueWithdrawToken: %v", err)
	}
	if err := st.WithdrawUser(ctx, tokID, "alice"); err != nil {
		t.Fatalf("WithdrawUser: %v", err)
	}

	var legacyIP string
	var aliceIP string
	if _, err := st.postPool.withExistingReadDB(ctx, day1Str, func(db *sql.DB) error {
		if err := db.QueryRowContext(ctx, `SELECT ip FROM post_history WHERE username = 'legacyuser'`).Scan(&legacyIP); err != nil {
			return err
		}
		return db.QueryRowContext(ctx, `SELECT ip FROM post_history WHERE username = 'alice'`).Scan(&aliceIP)
	}); err != nil {
		t.Fatalf("inspect day1 post db: %v", err)
	}
	if legacyIP != "" || aliceIP != "203.0.113.5" {
		t.Fatalf("day1 ips = (legacy=%q, alice=%q), want (\"\", \"203.0.113.5\")", legacyIP, aliceIP)
	}
	var day2IP string
	if _, err := st.postPool.withExistingReadDB(ctx, day2Str, func(db *sql.DB) error {
		return db.QueryRowContext(ctx, `SELECT ip FROM post_history WHERE username = 'alice'`).Scan(&day2IP)
	}); err != nil {
		t.Fatalf("inspect day2 post db: %v", err)
	}
	if day2IP != "2001:db8:aaaa:bbbb::" {
		t.Fatalf("day2 ip after withdraw = %q, want 2001:db8:aaaa:bbbb::", day2IP)
	}
}
