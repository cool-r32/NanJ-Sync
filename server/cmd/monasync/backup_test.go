package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/dbopen"
	"github.com/romtenma/monasync/pkg/store"
)

func seedDailyDBsForBackupTest(t *testing.T, ctx context.Context, dbPath string, master []byte, day string, readTitle, postExcerpt string) {
	t.Helper()
	var readKey, postKey []byte
	if len(master) == dbopen.KeySize {
		var err error
		readKey, err = dbopen.DeriveKey(master, dbopen.ReadDBInfo(day))
		if err != nil {
			t.Fatalf("DeriveKey read: %v", err)
		}
		postKey, err = dbopen.DeriveKey(master, dbopen.PostDBInfo(day))
		if err != nil {
			t.Fatalf("DeriveKey post: %v", err)
		}
	}
	parsedDay, err := time.ParseInLocation(time.DateOnly, day, time.Local)
	if err != nil {
		t.Fatalf("parse day: %v", err)
	}
	ts := parsedDay.Add(12 * time.Hour)
	tsStr := ts.UTC().Format(time.RFC3339Nano)
	tsNs := ts.UnixNano()

	rdb, err := dbopen.Open(store.ReadDBPath(dbPath, day), dbopen.Options{Key: readKey, DisableWAL: true})
	if err != nil {
		t.Fatalf("open read db %s: %v", day, err)
	}
	if _, err := rdb.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS read_history (
			username TEXT NOT NULL, url TEXT NOT NULL, title TEXT NOT NULL,
			viewed_at TEXT NOT NULL, viewed_ns INTEGER NOT NULL DEFAULT 0, seq INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (username, url)
		);
		CREATE TABLE IF NOT EXISTS sync_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL, client_name TEXT NOT NULL,
			client_version TEXT NOT NULL, os TEXT NOT NULL, sync_number INTEGER NOT NULL,
			created_at TEXT NOT NULL, created_ns INTEGER NOT NULL DEFAULT 0, legacy_id INTEGER
		);
	`); err != nil {
		_ = rdb.Close()
		t.Fatalf("migrate read db %s: %v", day, err)
	}
	if _, err := rdb.ExecContext(ctx, `INSERT INTO read_history (username, url, title, viewed_at, viewed_ns, seq) VALUES ('alice', 'https://example.invalid/t/1/', ?, ?, ?, 1)`, readTitle, tsStr, tsNs); err != nil {
		_ = rdb.Close()
		t.Fatalf("insert read db %s: %v", day, err)
	}
	_ = rdb.Close()

	pdb, err := dbopen.Open(store.PostDBPath(dbPath, day), dbopen.Options{Key: postKey, DisableWAL: true})
	if err != nil {
		t.Fatalf("open post db %s: %v", day, err)
	}
	if _, err := pdb.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS post_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL, url TEXT NOT NULL,
			title TEXT NOT NULL, excerpt TEXT NOT NULL, posted_at TEXT NOT NULL,
			posted_ns INTEGER NOT NULL DEFAULT 0, legacy_id INTEGER
		);
	`); err != nil {
		_ = pdb.Close()
		t.Fatalf("migrate post db %s: %v", day, err)
	}
	if _, err := pdb.ExecContext(ctx, `INSERT INTO post_history (username, url, title, excerpt, posted_at, posted_ns) VALUES ('alice', 'https://example.invalid/t/1/', 'T1', ?, ?, ?)`, postExcerpt, tsStr, tsNs); err != nil {
		_ = pdb.Close()
		t.Fatalf("insert post db %s: %v", day, err)
	}
	_ = pdb.Close()
}

func TestRunBackupSubcommand(t *testing.T) {
	ctx := context.Background()
	today := time.Now().In(time.Local).Format(time.DateOnly)
	yesterday := time.Now().In(time.Local).AddDate(0, 0, -1).Format(time.DateOnly)

	t.Run("encrypted live store with -out, positional, directory mode, and -date", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "monasync.db")
		master := make([]byte, dbopen.KeySize)
		for i := range master {
			master[i] = byte(i + 17)
		}
		keyHex := hex.EncodeToString(master)

		// 過去日分を先に用意する。
		seedDailyDBsForBackupTest(t, ctx, dbPath, master, yesterday, "YESTERDAY_READ_SECRET", "YESTERDAY_POST_SECRET")

		// 稼働中の Store を模擬（開いたまま当日分のデータを書き込む）。
		st, err := store.OpenWithKey(dbPath, master)
		if err != nil {
			t.Fatalf("store.OpenWithKey: %v", err)
		}
		defer st.Close()
		if _, err := st.AddThread(ctx, "alice", "https://example.invalid/test/read.cgi/board/1/", "LIVE_SUBCMD_THREAD", "★", 42); err != nil {
			t.Fatalf("AddThread: %v", err)
		}
		if err := st.RecordRead(ctx, "alice", "https://example.invalid/test/read.cgi/board/1/", "TODAY_READ_SECRET"); err != nil {
			t.Fatalf("RecordRead: %v", err)
		}
		if err := st.RecordPost(ctx, "alice", "https://example.invalid/test/read.cgi/board/1/", "LIVE_SUBCMD_THREAD", "TODAY_POST_SECRET"); err != nil {
			t.Fatalf("RecordPost: %v", err)
		}

		t.Setenv("MONASYNC_DB_PATH", dbPath)
		t.Setenv("MONASYNC_DB_KEY", keyHex)
		t.Setenv("MONASYNC_DB_KEY_FILE", "")
		t.Setenv("MONASYNC_USER", "")
		t.Setenv("MONASYNC_PASSWORD", "")

		// 1. -out ファイル指定モード（当日分のみバックアップされる）。
		out1 := filepath.Join(dir, "snap1.db")
		var errBuf bytes.Buffer
		if err := runBackup(ctx, []string{"-out", out1}, &errBuf); err != nil {
			t.Fatalf("runBackup -out: %v", err)
		}
		st1, err := store.OpenWithKey(out1, master)
		if err != nil {
			t.Fatalf("open snap1: %v", err)
		}
		threads1, err := st1.ListThreads(ctx, "alice")
		reads1, rerr := st1.ListReadHistory(ctx, "alice", 10, 0)
		posts1, perr := st1.ListPostHistory(ctx, "alice", 10, 0)
		_ = st1.Close()
		if err != nil || len(threads1) != 1 || threads1[0].Title != "LIVE_SUBCMD_THREAD" {
			t.Fatalf("snap1 threads = (%+v, %v), want LIVE_SUBCMD_THREAD", threads1, err)
		}
		if rerr != nil || len(reads1) != 1 || reads1[0].Title != "TODAY_READ_SECRET" {
			t.Fatalf("snap1 reads = (%+v, %v), want only TODAY_READ_SECRET", reads1, rerr)
		}
		if perr != nil || len(posts1) != 1 || posts1[0].Excerpt != "TODAY_POST_SECRET" {
			t.Fatalf("snap1 posts = (%+v, %v), want only TODAY_POST_SECRET", posts1, perr)
		}
		// 過去日ファイルは当日バックアップに含まれない。
		if _, err := os.Stat(store.ReadDBPath(out1, yesterday)); !os.IsNotExist(err) {
			t.Fatalf("yesterday read db unexpectedly backed up")
		}
		if _, err := os.Stat(store.PostDBPath(out1, yesterday)); !os.IsNotExist(err) {
			t.Fatalf("yesterday post db unexpectedly backed up")
		}

		// 2. 位置引数指定モード（全出力ファイルが暗号化され平文を含まない）。
		out2 := filepath.Join(dir, "snap2.db")
		if err := runBackup(ctx, []string{out2}, &errBuf); err != nil {
			t.Fatalf("runBackup positional: %v", err)
		}
		for _, tc := range []struct {
			path   string
			secret string
		}{
			{out2, "LIVE_SUBCMD_THREAD"},
			{store.ReadDBPath(out2, today), "TODAY_READ_SECRET"},
			{store.PostDBPath(out2, today), "TODAY_POST_SECRET"},
		} {
			raw, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatalf("ReadFile %s: %v", tc.path, err)
			}
			if bytes.Contains(raw, []byte(tc.secret)) {
				t.Fatalf("%s contains plaintext secret %q", tc.path, tc.secret)
			}
			isPlain, err := dbopen.IsPlainSQLiteFile(tc.path)
			if err != nil || isPlain {
				t.Fatalf("%s IsPlainSQLiteFile = (%v, %v), want (false, nil)", tc.path, isPlain, err)
			}
		}

		// 3. ディレクトリ指定モード + -date 指定（過去日分のみ取得）。
		outDir := filepath.Join(dir, "backup_dir")
		if err := runBackup(ctx, []string{"-out", outDir, "-date", yesterday}, &errBuf); err != nil {
			t.Fatalf("runBackup dir mode: %v", err)
		}
		dirUser := filepath.Join(outDir, "monasync.db")
		if _, err := os.Stat(store.ReadDBPath(dirUser, yesterday)); err != nil {
			t.Fatalf("dir mode missing yesterday read db: %v", err)
		}
		if _, err := os.Stat(store.PostDBPath(dirUser, yesterday)); err != nil {
			t.Fatalf("dir mode missing yesterday post db: %v", err)
		}
		if _, err := os.Stat(store.ReadDBPath(dirUser, today)); !os.IsNotExist(err) {
			t.Fatalf("dir mode with -date yesterday unexpectedly included today read db")
		}

		// 4. 衝突時の事前検証: read DB の出力先が既存なら user DB も書かない。
		outClash := filepath.Join(dir, "clash.db")
		clashRead := store.ReadDBPath(outClash, today)
		if err := os.MkdirAll(filepath.Dir(clashRead), 0o755); err != nil {
			t.Fatalf("mkdir clash: %v", err)
		}
		if err := os.WriteFile(clashRead, []byte("occupied"), 0o600); err != nil {
			t.Fatalf("write clash file: %v", err)
		}
		if err := runBackup(ctx, []string{"-out", outClash}, &errBuf); err == nil {
			t.Fatal("expected error when daily backup destination already exists")
		}
		if _, err := os.Stat(outClash); !os.IsNotExist(err) {
			t.Fatalf("collision validation failed to prevent creating user snapshot %s", outClash)
		}
	})

	t.Run("plaintext live store without key", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "plain.db")
		seedDailyDBsForBackupTest(t, ctx, dbPath, nil, yesterday, "PLAIN_YESTERDAY_READ", "PLAIN_YESTERDAY_POST")

		st, err := store.Open(dbPath)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		defer st.Close()
		if _, err := st.AddThread(ctx, "bob", "https://example.invalid/test/read.cgi/board/2/", "PLAIN_SUBCMD_THREAD", "★", 10); err != nil {
			t.Fatalf("AddThread: %v", err)
		}
		if err := st.RecordRead(ctx, "bob", "https://example.invalid/test/read.cgi/board/2/", "PLAIN_TODAY_READ"); err != nil {
			t.Fatalf("RecordRead: %v", err)
		}
		if err := st.RecordPost(ctx, "bob", "https://example.invalid/test/read.cgi/board/2/", "PLAIN_SUBCMD_THREAD", "PLAIN_TODAY_POST"); err != nil {
			t.Fatalf("RecordPost: %v", err)
		}

		t.Setenv("MONASYNC_DB_PATH", dbPath)
		t.Setenv("MONASYNC_DB_KEY", "")
		t.Setenv("MONASYNC_DB_KEY_FILE", "")

		out := filepath.Join(dir, "plain_snap.db")
		var errBuf bytes.Buffer
		if err := runBackup(ctx, []string{out}, &errBuf); err != nil {
			t.Fatalf("runBackup plain: %v", err)
		}
		stSnap, err := store.Open(out)
		if err != nil {
			t.Fatalf("open plain snap: %v", err)
		}
		defer stSnap.Close()
		threads, err := stSnap.ListThreads(ctx, "bob")
		if err != nil || len(threads) != 1 || threads[0].Title != "PLAIN_SUBCMD_THREAD" {
			t.Fatalf("plain snap threads = (%+v, %v), want PLAIN_SUBCMD_THREAD", threads, err)
		}
		reads, rerr := stSnap.ListReadHistory(ctx, "bob", 10, 0)
		if rerr != nil || len(reads) != 1 || reads[0].Title != "PLAIN_TODAY_READ" {
			t.Fatalf("plain snap reads = (%+v, %v), want only PLAIN_TODAY_READ", reads, rerr)
		}
		posts, perr := stSnap.ListPostHistory(ctx, "bob", 10, 0)
		if perr != nil || len(posts) != 1 || posts[0].Excerpt != "PLAIN_TODAY_POST" {
			t.Fatalf("plain snap posts = (%+v, %v), want only PLAIN_TODAY_POST", posts, perr)
		}
		if _, err := os.Stat(store.ReadDBPath(out, yesterday)); !os.IsNotExist(err) {
			t.Fatalf("plain backup unexpectedly included yesterday read db")
		}
	})

	t.Run("daily DB path as directory fails instead of skipping", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "bad_daily.db")
		st, err := store.Open(dbPath)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		defer st.Close()

		badReadSrc := store.ReadDBPath(dbPath, today)
		if err := os.MkdirAll(badReadSrc, 0o755); err != nil {
			t.Fatalf("mkdir badReadSrc: %v", err)
		}

		t.Setenv("MONASYNC_DB_PATH", dbPath)
		t.Setenv("MONASYNC_DB_KEY", "")
		t.Setenv("MONASYNC_DB_KEY_FILE", "")

		var errBuf bytes.Buffer
		out := filepath.Join(dir, "bad_snap.db")
		if err := runBackup(ctx, []string{"-out", out}, &errBuf); err == nil {
			t.Fatal("expected error when daily read DB source path is a directory")
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("snapshot should not be written when optional source validation fails: %s", out)
		}
	})

	t.Run("invalid argument combinations", func(t *testing.T) {
		var errBuf bytes.Buffer
		if err := runBackup(ctx, nil, &errBuf); err == nil {
			t.Fatal("expected error with no args")
		}
		if err := runBackup(ctx, []string{"-out", "a.db", "b.db"}, &errBuf); err == nil {
			t.Fatal("expected error with both -out and positional arg")
		}
		if err := runBackup(ctx, []string{"a.db", "b.db"}, &errBuf); err == nil {
			t.Fatal("expected error with too many positional args")
		}
		if err := runBackup(ctx, []string{"-out", "a.db", "-date", "2026-13-45"}, &errBuf); err == nil {
			t.Fatal("expected error with invalid -date")
		}
	})
}
