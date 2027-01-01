package store

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/dbopen"
)

const legacySingleDBSchema = `
CREATE TABLE clients (
	username TEXT PRIMARY KEY,
	client_id INTEGER NOT NULL,
	sync_number INTEGER NOT NULL,
	sync_day TEXT NOT NULL DEFAULT '',
	sync_count INTEGER NOT NULL DEFAULT 0,
	last_sync_at TEXT NOT NULL
);
CREATE TABLE threads (
	username TEXT NOT NULL,
	url TEXT NOT NULL,
	title TEXT NOT NULL,
	dir_name TEXT NOT NULL,
	read_value INTEGER NOT NULL,
	now_value INTEGER NOT NULL,
	count_value INTEGER NOT NULL,
	modified_sync INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL,
	rt_value INTEGER,
	pt_value INTEGER,
	server_added INTEGER NOT NULL DEFAULT 0,
	folder TEXT NOT NULL DEFAULT '',
	archived INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (username, url)
);
CREATE TABLE deleted_threads (
	username TEXT NOT NULL,
	url TEXT NOT NULL,
	deleted_sync INTEGER NOT NULL,
	updated_at TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	dir_name TEXT NOT NULL DEFAULT '',
	read_value INTEGER NOT NULL DEFAULT 0,
	now_value INTEGER NOT NULL DEFAULT 0,
	count_value INTEGER NOT NULL DEFAULT 0,
	folder TEXT NOT NULL DEFAULT '',
	archived INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (username, url)
);
CREATE TABLE account_extra_groups (
	username TEXT PRIMARY KEY,
	xml TEXT NOT NULL
);
CREATE TABLE sync_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL,
	client_name TEXT NOT NULL,
	client_version TEXT NOT NULL,
	os TEXT NOT NULL,
	sync_number INTEGER NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX sync_logs_user_created ON sync_logs (username, created_at DESC);
CREATE TABLE settings (
	username TEXT NOT NULL,
	key TEXT NOT NULL,
	value TEXT NOT NULL,
	PRIMARY KEY (username, key)
);
CREATE TABLE users (
	username TEXT PRIMARY KEY,
	password_hash BLOB NOT NULL,
	salt BLOB NOT NULL,
	is_admin INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	email TEXT
);
CREATE UNIQUE INDEX users_email_unique ON users(email) WHERE email IS NOT NULL;
CREATE TABLE read_history (
	username TEXT NOT NULL,
	url TEXT NOT NULL,
	title TEXT NOT NULL,
	viewed_at TEXT NOT NULL,
	PRIMARY KEY (username, url)
);
CREATE TABLE post_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL,
	url TEXT NOT NULL,
	title TEXT NOT NULL,
	excerpt TEXT NOT NULL,
	posted_at TEXT NOT NULL
);
CREATE TABLE ng_rules (
	username TEXT NOT NULL,
	kind TEXT NOT NULL,
	value TEXT NOT NULL,
	created_at TEXT NOT NULL,
	PRIMARY KEY (username, kind, value)
);
CREATE TABLE sessions (
	token_hash TEXT PRIMARY KEY,
	username TEXT NOT NULL,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL
);
CREATE INDEX sessions_username ON sessions (username);
CREATE TABLE email_codes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	email TEXT NOT NULL,
	username TEXT,
	code_hash TEXT NOT NULL,
	purpose TEXT NOT NULL,
	ip TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	verified_at TEXT,
	used_at TEXT
);
`

func seedLegacySingleDB(t *testing.T, dbPath string, masterKey []byte) {
	t.Helper()
	var mainKey []byte
	if len(masterKey) == dbopen.KeySize {
		var err error
		mainKey, err = dbopen.DeriveKey(masterKey, dbopen.InfoMainDB)
		if err != nil {
			t.Fatalf("DeriveKey main: %v", err)
		}
	}
	db, err := dbopen.Open(dbPath, dbopen.Options{Key: mainKey})
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(legacySingleDBSchema); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}

	d1 := time.Date(2026, 12, 20, 11, 0, 0, 0, time.Local).UTC().Format(time.RFC3339Nano)
	d2 := time.Date(2026, 12, 21, 14, 30, 0, 0, time.Local).UTC().Format(time.RFC3339Nano)
	expires := time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)

	stmts := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO users (username, password_hash, salt, is_admin, created_at, email) VALUES (?, ?, ?, 0, ?, ?)`,
			[]any{"alice", []byte("hash-a"), []byte("salt-a"), d1, "alice@example.invalid"}},
		{`INSERT INTO sessions (token_hash, username, created_at, expires_at) VALUES (?, ?, ?, ?)`,
			[]any{"tok-hash-a", "alice", d1, expires}},
		{`INSERT INTO email_codes (email, username, code_hash, purpose, ip, expires_at, attempts, created_at) VALUES (?, ?, ?, 'change', '127.0.0.1', ?, 0, ?)`,
			[]any{"alice@example.invalid", "alice", "code-hash-1", expires, d1}},
		{`INSERT INTO clients (username, client_id, sync_number, sync_day, sync_count, last_sync_at) VALUES (?, 42, 7, '2026-12-21', 3, ?)`,
			[]any{"alice", d2}},
		{`INSERT INTO threads (username, url, title, dir_name, read_value, now_value, count_value, modified_sync, updated_at, folder, archived) VALUES (?, ?, ?, '★', 10, 10, 20, 5, ?, '技術', 0)`,
			[]any{"alice", "https://example.invalid/t/fav/", "LEGACY_FAV_TITLE", d2}},
		{`INSERT INTO deleted_threads (username, url, deleted_sync, updated_at, title, dir_name, read_value, now_value, count_value) VALUES (?, ?, 4, ?, 'LEGACY_TRASH_TITLE', '★', 1, 1, 2)`,
			[]any{"alice", "https://example.invalid/t/trash/", d1}},
		{`INSERT INTO account_extra_groups (username, xml) VALUES (?, '<thread_group category="label"/>')`,
			[]any{"alice"}},
		{`INSERT INTO settings (username, key, value) VALUES (?, 'font_size_percent', '85')`,
			[]any{"alice"}},
		{`INSERT INTO ng_rules (username, kind, value, created_at) VALUES (?, 'word', 'legacyng', ?)`,
			[]any{"alice", d1}},
		{`INSERT INTO read_history (username, url, title, viewed_at) VALUES (?, ?, ?, ?)`,
			[]any{"alice", "https://example.invalid/t/r1/", "LEGACY_READ_DAY1_SECRET", d1}},
		{`INSERT INTO read_history (username, url, title, viewed_at) VALUES (?, ?, ?, ?)`,
			[]any{"alice", "https://example.invalid/t/r2/", "LEGACY_READ_DAY2_SECRET", d2}},
		{`INSERT INTO read_history (username, url, title, viewed_at) VALUES (?, ?, ?, ?)`,
			[]any{"bob", "https://example.invalid/t/rb/", "LEGACY_READ_BOB_SECRET", d2}},
		{`INSERT INTO post_history (id, username, url, title, excerpt, posted_at) VALUES (1, ?, ?, ?, ?, ?)`,
			[]any{"alice", "https://example.invalid/t/p1/", "投稿スレ1", "LEGACY_POST_DAY1_SECRET", d1}},
		{`INSERT INTO post_history (id, username, url, title, excerpt, posted_at) VALUES (2, ?, ?, ?, ?, ?)`,
			[]any{"alice", "https://example.invalid/t/p2/", "投稿スレ2", "LEGACY_POST_DAY2_SECRET", d2}},
		{`INSERT INTO post_history (id, username, url, title, excerpt, posted_at) VALUES (3, ?, ?, ?, ?, ?)`,
			[]any{"bob", "https://example.invalid/t/pb/", "投稿スレB", "LEGACY_POST_BOB_SECRET", d2}},
		{`INSERT INTO sync_logs (id, username, client_name, client_version, os, sync_number, created_at) VALUES (1, ?, 'LEGACY_SYNC_DAY1', '1.0', 'Android', 1, ?)`,
			[]any{"alice", d1}},
		{`INSERT INTO sync_logs (id, username, client_name, client_version, os, sync_number, created_at) VALUES (2, ?, 'LEGACY_SYNC_DAY2', '1.1', 'Android', 7, ?)`,
			[]any{"alice", d2}},
	}
	for _, st := range stmts {
		if _, err := db.Exec(st.query, st.args...); err != nil {
			t.Fatalf("seed legacy stmt %q: %v", st.query, err)
		}
	}
}

func TestMigrateLegacySingleDBPlainAndEncrypted(t *testing.T) {
	ctx := context.Background()
	t.Cleanup(withFixedNow(time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)))

	master := make([]byte, dbopen.KeySize)
	for i := range master {
		master[i] = byte(i + 31)
	}

	cases := []struct {
		name      string
		masterKey []byte
	}{
		{name: "plaintext", masterKey: nil},
		{name: "encrypted", masterKey: master},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "monasync.db")
			seedLegacySingleDB(t, dbPath, tc.masterKey)

			st, err := OpenWithKey(dbPath, tc.masterKey)
			if err != nil {
				t.Fatalf("OpenWithKey migration: %v", err)
			}

			// ユーザー DB の全データが保持されていること。
			if u, found, err := st.GetUser(ctx, "alice"); err != nil || !found || u.Email != "alice@example.invalid" {
				t.Fatalf("user alice lost: %+v found=%v err=%v", u, found, err)
			}
			if threads, err := st.ListThreads(ctx, "alice"); err != nil || len(threads) != 1 || threads[0].Title != "LEGACY_FAV_TITLE" || threads[0].Folder != "技術" {
				t.Fatalf("threads lost: %+v err=%v", threads, err)
			}
			if trashed, err := st.ListTrashedThreads(ctx, "alice"); err != nil || len(trashed) != 1 || trashed[0].Title != "LEGACY_TRASH_TITLE" {
				t.Fatalf("trashed lost: %+v err=%v", trashed, err)
			}
			if info, err := st.GetClientInfo(ctx, "alice"); err != nil || info.SyncNumber != 7 || info.ClientID != 42 {
				t.Fatalf("client info lost: %+v err=%v", info, err)
			}
			if xmlStr, err := st.LoadExtraGroups(ctx, "alice"); err != nil || xmlStr != `<thread_group category="label"/>` {
				t.Fatalf("extra groups lost: %q err=%v", xmlStr, err)
			}
			if pct, err := st.FontSizePercent(ctx, "alice"); err != nil || pct != 85 {
				t.Fatalf("settings lost: %d err=%v", pct, err)
			}
			if ng, err := st.ListNGRules(ctx, "alice"); err != nil || len(ng) != 1 || ng[0].Value != "legacyng" {
				t.Fatalf("ng rules lost: %+v err=%v", ng, err)
			}
			var sessCount, codeCount int
			if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE username = 'alice'`).Scan(&sessCount); err != nil || sessCount != 1 {
				t.Fatalf("sessions lost: %d err=%v", sessCount, err)
			}
			if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_codes WHERE username = 'alice'`).Scan(&codeCount); err != nil || codeCount != 1 {
				t.Fatalf("email_codes lost: %d err=%v", codeCount, err)
			}

			// 日次読み込み DB・書き込み DB へ全履歴と同期ログが欠落なく移行されていること。
			aliceReads, err := st.ListReadHistory(ctx, "alice", 10, 0)
			if err != nil || len(aliceReads) != 2 || aliceReads[0].Title != "LEGACY_READ_DAY2_SECRET" || aliceReads[1].Title != "LEGACY_READ_DAY1_SECRET" {
				t.Fatalf("alice reads = %+v err=%v", aliceReads, err)
			}
			bobReads, err := st.ListReadHistory(ctx, "bob", 10, 0)
			if err != nil || len(bobReads) != 1 || bobReads[0].Title != "LEGACY_READ_BOB_SECRET" {
				t.Fatalf("bob reads = %+v err=%v", bobReads, err)
			}
			alicePosts, err := st.ListPostHistory(ctx, "alice", 10, 0)
			if err != nil || len(alicePosts) != 2 || alicePosts[0].Excerpt != "LEGACY_POST_DAY2_SECRET" || alicePosts[1].Excerpt != "LEGACY_POST_DAY1_SECRET" {
				t.Fatalf("alice posts = %+v err=%v", alicePosts, err)
			}
			bobPosts, err := st.ListPostHistory(ctx, "bob", 10, 0)
			if err != nil || len(bobPosts) != 1 || bobPosts[0].Excerpt != "LEGACY_POST_BOB_SECRET" {
				t.Fatalf("bob posts = %+v err=%v", bobPosts, err)
			}
			logs, err := st.GetRecentSyncLogs(ctx, "alice", 10)
			if err != nil || len(logs) != 2 || logs[0].ClientName != "LEGACY_SYNC_DAY2" || logs[1].ClientName != "LEGACY_SYNC_DAY1" {
				t.Fatalf("sync logs = %+v err=%v", logs, err)
			}

			// 旧 3 テーブルはユーザー DB から削除されていること。
			for _, legacy := range []string{"read_history", "sync_logs", "post_history"} {
				exists, err := tableExists(ctx, st.db, legacy)
				if err != nil || exists {
					t.Fatalf("legacy table %q still exists=%v err=%v", legacy, exists, err)
				}
			}

			if err := st.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			// ユーザー DB の生バイト列に旧履歴・同期ログの文字列が残っていないこと。
			userRaw, err := os.ReadFile(dbPath)
			if err != nil {
				t.Fatalf("ReadFile userDB: %v", err)
			}
			for _, secret := range []string{
				"LEGACY_READ_DAY1_SECRET", "LEGACY_READ_DAY2_SECRET", "LEGACY_READ_BOB_SECRET",
				"LEGACY_POST_DAY1_SECRET", "LEGACY_POST_DAY2_SECRET", "LEGACY_POST_BOB_SECRET",
				"LEGACY_SYNC_DAY1", "LEGACY_SYNC_DAY2",
			} {
				if bytes.Contains(userRaw, []byte(secret)) {
					t.Fatalf("userDB still contains migrated secret %q", secret)
				}
			}

			// 暗号化モードでは生成された全 日次 DB が暗号化されていること。
			if len(tc.masterKey) == dbopen.KeySize {
				for _, day := range []string{"2026-12-20", "2026-12-21"} {
					for _, p := range []string{ReadDBPath(dbPath, day), PostDBPath(dbPath, day)} {
						isPlain, err := dbopen.IsPlainSQLiteFile(p)
						if err != nil || isPlain {
							t.Fatalf("migrated db %s IsPlainSQLiteFile=(%v, %v), want (false, nil)", p, isPlain, err)
						}
						raw, err := os.ReadFile(p)
						if err != nil {
							t.Fatalf("ReadFile %s: %v", p, err)
						}
						for _, s := range []string{"LEGACY_READ_", "LEGACY_POST_", "LEGACY_SYNC_"} {
							if bytes.Contains(raw, []byte(s)) {
								t.Fatalf("encrypted migrated db %s contains plaintext prefix %q", p, s)
							}
						}
					}
				}
			}
		})
	}
}

func TestMigrateLegacySplitTablesIdempotentOnRetry(t *testing.T) {
	ctx := context.Background()
	t.Cleanup(withFixedNow(time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)))

	dbPath := filepath.Join(t.TempDir(), "monasync.db")
	seedLegacySingleDB(t, dbPath, nil)

	// 途中中断を模擬: 移行先の日次 DB にすでに legacy_id=1 の行が書き込まれた状態を作る。
	d1 := time.Date(2026, 12, 20, 11, 0, 0, 0, time.Local)
	d1Str := d1.UTC().Format(time.RFC3339Nano)
	d1Ns := d1.UnixNano()

	readPool := newReadDBPool(dbPath, nil)
	if err := readPool.withWriteDB(ctx, "2026-12-20", false, func(db *sql.DB) error {
		if _, err := db.Exec(`INSERT INTO read_history (username, url, title, viewed_at, viewed_ns, seq) VALUES ('alice', 'https://example.invalid/t/r1/', 'LEGACY_READ_DAY1_SECRET', ?, ?, 1)`, d1Str, d1Ns); err != nil {
			return err
		}
		_, err := db.Exec(`INSERT INTO sync_logs (username, client_name, client_version, os, sync_number, created_at, created_ns, legacy_id) VALUES ('alice', 'LEGACY_SYNC_DAY1', '1.0', 'Android', 1, ?, ?, 1)`, d1Str, d1Ns)
		return err
	}); err != nil {
		t.Fatalf("pre-seed read db: %v", err)
	}
	_ = readPool.closeAll()

	postPool := newPostDBPool(dbPath, nil)
	if err := postPool.withWriteDB(ctx, "2026-12-20", false, func(db *sql.DB) error {
		_, err := db.Exec(`INSERT INTO post_history (username, url, title, excerpt, posted_at, posted_ns, legacy_id) VALUES ('alice', 'https://example.invalid/t/p1/', '投稿スレ1', 'LEGACY_POST_DAY1_SECRET', ?, ?, 1)`, d1Str, d1Ns)
		return err
	}); err != nil {
		t.Fatalf("pre-seed post db: %v", err)
	}
	_ = postPool.closeAll()

	// 再起動相当の Open で重複なく完了すること。
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open retry migration: %v", err)
	}
	defer st.Close()

	if rc, err := st.CountReadHistory(ctx, "alice"); err != nil || rc != 2 {
		t.Fatalf("read count after retry = (%d, %v), want 2", rc, err)
	}
	if pc, err := st.CountPostHistory(ctx, "alice"); err != nil || pc != 2 {
		t.Fatalf("post count after retry = (%d, %v), want 2", pc, err)
	}
	if logs, err := st.GetRecentSyncLogs(ctx, "alice", 10); err != nil || len(logs) != 2 {
		t.Fatalf("sync logs after retry = (%d, %v), want 2", len(logs), err)
	}
}
