package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/dbopen"
	"github.com/romtenma/monasync/pkg/syncxml"
)

func TestStoreOpenWithKeyEndToEnd(t *testing.T) {
	fixed := time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)
	t.Cleanup(withFixedNow(fixed))
	day := dayForTime(fixed)

	master := make([]byte, dbopen.KeySize)
	for i := range master {
		master[i] = byte(i + 1)
	}
	wrongMaster := make([]byte, dbopen.KeySize)
	for i := range wrongMaster {
		wrongMaster[i] = byte(255 - i)
	}

	path := filepath.Join(t.TempDir(), "monasync.db")
	st, err := OpenWithKey(path, master)
	if err != nil {
		t.Fatalf("OpenWithKey: %v", err)
	}
	ctx := context.Background()
	secretTitle := "ENCRYPTED_STORE_FAVORITE_THREAD_TITLE_777"
	secretReadTitle := "ENCRYPTED_READ_HISTORY_TITLE_888"
	secretExcerpt := "ENCRYPTED_POST_EXCERPT_999"
	secretClient := "ENCRYPTED_SYNC_CLIENT_555"

	if _, err := st.AddThread(ctx, "alice", "https://example.invalid/test/read.cgi/board/12345/", secretTitle, "★", 10); err != nil {
		st.Close()
		t.Fatalf("AddThread: %v", err)
	}
	if err := st.RecordRead(ctx, "alice", "https://example.invalid/test/read.cgi/board/12345/", secretReadTitle); err != nil {
		st.Close()
		t.Fatalf("RecordRead: %v", err)
	}
	if err := st.RecordPost(ctx, "alice", "https://example.invalid/test/read.cgi/board/12345/", secretTitle, secretExcerpt); err != nil {
		st.Close()
		t.Fatalf("RecordPost: %v", err)
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", syncxml.Request{
		SyncNumber: 0,
		ClientName: secretClient,
		ClientVer:  "1.0",
		OS:         "Android",
	}, -1); err != nil {
		st.Close()
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// ユーザー DB・読み込み DB・書き込み DB がすべて暗号化され平文を含まないこと。
	checks := []struct {
		name    string
		dbPath  string
		secrets []string
	}{
		{"userDB", path, []string{secretTitle, secretReadTitle, secretExcerpt, secretClient}},
		{"readDB", ReadDBPath(path, day), []string{secretReadTitle, secretClient}},
		{"postDB", PostDBPath(path, day), []string{secretTitle, secretExcerpt}},
	}
	for _, c := range checks {
		isPlain, err := dbopen.IsPlainSQLiteFile(c.dbPath)
		if err != nil || isPlain {
			t.Fatalf("%s IsPlainSQLiteFile = (%v, %v), want (false, nil)", c.name, isPlain, err)
		}
		raw, err := os.ReadFile(c.dbPath)
		if err != nil {
			t.Fatalf("ReadFile %s: %v", c.name, err)
		}
		for _, secret := range c.secrets {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("%s contains plaintext secret %q", c.name, secret)
			}
		}
	}

	if _, err := Open(path); !errors.Is(err, dbopen.ErrEncryptedDBWithoutKey) {
		t.Fatalf("Open without key err = %v, want ErrEncryptedDBWithoutKey", err)
	}
	if _, err := OpenWithKey(path, wrongMaster); !errors.Is(err, dbopen.ErrInvalidKey) {
		t.Fatalf("OpenWithKey wrong key err = %v, want ErrInvalidKey", err)
	}

	st2, err := OpenWithKey(path, master)
	if err != nil {
		t.Fatalf("Reopen OpenWithKey: %v", err)
	}
	defer st2.Close()

	threads, err := st2.ListThreads(ctx, "alice")
	if err != nil || len(threads) != 1 || threads[0].Title != secretTitle {
		t.Fatalf("ListThreads = (%+v, %v), want title %q", threads, err, secretTitle)
	}
	reads, err := st2.ListReadHistory(ctx, "alice", 10, 0)
	if err != nil || len(reads) != 1 || reads[0].Title != secretReadTitle {
		t.Fatalf("ListReadHistory = (%+v, %v), want title %q", reads, err, secretReadTitle)
	}
	posts, err := st2.ListPostHistory(ctx, "alice", 10, 0)
	if err != nil || len(posts) != 1 || posts[0].Excerpt != secretExcerpt {
		t.Fatalf("ListPostHistory = (%+v, %v), want excerpt %q", posts, err, secretExcerpt)
	}
	logs, err := st2.GetRecentSyncLogs(ctx, "alice", 10)
	if err != nil || len(logs) != 1 || logs[0].ClientName != secretClient {
		t.Fatalf("GetRecentSyncLogs = (%+v, %v), want client %q", logs, err, secretClient)
	}
}

func TestOpenWithKeyFailsOnDailyDBEncryptionMismatch(t *testing.T) {
	fixed := time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)
	t.Cleanup(withFixedNow(fixed))
	day := dayForTime(fixed)

	master := make([]byte, dbopen.KeySize)
	for i := range master {
		master[i] = byte(i + 5)
	}
	otherMaster := make([]byte, dbopen.KeySize)
	for i := range otherMaster {
		otherMaster[i] = byte(200 - i)
	}

	// ユーザー DB は平文で作成し、最新日の読み込み DB だけ暗号化（別鍵）にする。
	dir := t.TempDir()
	path := filepath.Join(dir, "monasync.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	readKey, err := dbopen.DeriveKey(otherMaster, dbopen.ReadDBInfo(day))
	if err != nil {
		t.Fatalf("DeriveKey read: %v", err)
	}
	readDB, err := dbopen.Open(ReadDBPath(path, day), dbopen.Options{Key: readKey, DisableWAL: true})
	if err != nil {
		t.Fatalf("open encrypted read db: %v", err)
	}
	if err := migrateReadDB(context.Background(), readDB); err != nil {
		_ = readDB.Close()
		t.Fatalf("migrateReadDB: %v", err)
	}
	_ = readDB.Close()

	if _, err := Open(path); !errors.Is(err, dbopen.ErrEncryptedDBWithoutKey) {
		t.Fatalf("Open plain with encrypted readDB err = %v, want ErrEncryptedDBWithoutKey", err)
	}

	// ユーザー DB と日次 DB を別鍵で作った場合も起動時に検出する。
	dir2 := t.TempDir()
	path2 := filepath.Join(dir2, "monasync.db")
	st2, err := OpenWithKey(path2, master)
	if err != nil {
		t.Fatalf("OpenWithKey path2: %v", err)
	}
	_ = st2.Close()

	postKeyWrong, err := dbopen.DeriveKey(otherMaster, dbopen.PostDBInfo(day))
	if err != nil {
		t.Fatalf("DeriveKey post wrong: %v", err)
	}
	postDB, err := dbopen.Open(PostDBPath(path2, day), dbopen.Options{Key: postKeyWrong, DisableWAL: true})
	if err != nil {
		t.Fatalf("open wrong-key post db: %v", err)
	}
	if err := migratePostDB(context.Background(), postDB); err != nil {
		_ = postDB.Close()
		t.Fatalf("migratePostDB: %v", err)
	}
	_ = postDB.Close()

	if _, err := OpenWithKey(path2, master); !errors.Is(err, dbopen.ErrInvalidKey) {
		t.Fatalf("OpenWithKey with wrong-key postDB err = %v, want ErrInvalidKey", err)
	}
}
