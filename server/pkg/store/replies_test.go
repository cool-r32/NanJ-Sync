package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/dbopen"
	"github.com/romtenma/monasync/pkg/syncxml"
)

func TestPostHistoryPostNumberMigrationPlainAndEncrypted(t *testing.T) {
	ctx := context.Background()
	key := make([]byte, dbopen.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}

	for _, tc := range []struct {
		name string
		key  []byte
	}{
		{"plaintext", nil},
		{"encrypted", key},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "monasync.db")
			day := dayForTime(nowFunc())
			postDir := PostDBDir(dbPath)
			if err := os.MkdirAll(postDir, 0o700); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			var postKey []byte
			if len(tc.key) > 0 {
				var err error
				postKey, err = dbopen.DeriveKey(tc.key, dbopen.PostDBInfo(day))
				if err != nil {
					t.Fatalf("DeriveKey: %v", err)
				}
			}
			rawDB, err := dbopen.Open(filepath.Join(postDir, day+".db"), dbopen.Options{Key: postKey})
			if err != nil {
				t.Fatalf("open legacy post db: %v", err)
			}
			if _, err := rawDB.ExecContext(ctx, `
				CREATE TABLE post_history (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					username TEXT NOT NULL,
					url TEXT NOT NULL,
					title TEXT NOT NULL,
					excerpt TEXT NOT NULL,
					ip TEXT NOT NULL DEFAULT '',
					posted_at TEXT NOT NULL,
					posted_ns INTEGER NOT NULL DEFAULT 0,
					legacy_id INTEGER
				);
				INSERT INTO post_history (username, url, title, excerpt, ip, posted_at, posted_ns)
				VALUES ('alice', 'https://egg.5ch.net/test/read.cgi/livejupiter/1740123456/', '旧スレ', '旧本文', '1.2.3.4', '2026-12-30T00:00:00Z', 100);
			`); err != nil {
				_ = rawDB.Close()
				t.Fatalf("seed legacy post db: %v", err)
			}
			_ = rawDB.Close()

			st, err := OpenWithKey(dbPath, tc.key)
			if err != nil {
				t.Fatalf("OpenWithKey: %v", err)
			}
			defer st.Close()

			// 既存行は post_number = 0 で移行され、返信対象外となる。
			entries, err := st.ListPostHistory(ctx, "alice", 10, 0)
			if err != nil {
				t.Fatalf("ListPostHistory: %v", err)
			}
			if len(entries) != 1 || entries[0].PostNumber != 0 || entries[0].Excerpt != "旧本文" {
				t.Fatalf("legacy entry = %+v, want PostNumber=0 and 旧本文", entries)
			}
			nums, err := st.ListUserThreadPostNumbers(ctx, "alice", "https://eagle.5ch.io/test/read.cgi/livejupiter/1740123456/")
			if err != nil {
				t.Fatalf("ListUserThreadPostNumbers: %v", err)
			}
			if len(nums) != 0 {
				t.Fatalf("legacy post_number=0 should be excluded, got %v", nums)
			}

			// 新規記録（post_number > 0）はドメイン揺れ（.5ch.net / .5ch.io）を超えて引ける。
			if err := st.RecordPostWithMeta(ctx, "alice", "https://egg.5ch.net/test/read.cgi/livejupiter/1740123456/", "旧スレ", "新本文", "1.2.3.4", 42); err != nil {
				t.Fatalf("RecordPostWithMeta: %v", err)
			}
			nums, err = st.ListUserThreadPostNumbers(ctx, "alice", "https://eagle.5ch.io/test/read.cgi/livejupiter/1740123456/")
			if err != nil {
				t.Fatalf("ListUserThreadPostNumbers after insert: %v", err)
			}
			if !reflect.DeepEqual(nums, []int{42}) {
				t.Fatalf("nums = %v, want [42]", nums)
			}
		})
	}
}

func TestListUserPostNumbersAcrossDaysAndLookback(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	origNow := nowFunc
	t.Cleanup(func() { nowFunc = origNow })

	base := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	const threadURL = "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"

	// 91 日前の投稿は上限外、2 日前と当日は集約される。
	nowFunc = func() time.Time { return base.AddDate(0, 0, -91) }
	if err := st.RecordPostWithMeta(ctx, "alice", threadURL, "スレ", "古い", "", 5); err != nil {
		t.Fatal(err)
	}
	nowFunc = func() time.Time { return base.AddDate(0, 0, -2) }
	if err := st.RecordPostWithMeta(ctx, "alice", threadURL, "スレ", "2日前", "", 12); err != nil {
		t.Fatal(err)
	}
	nowFunc = func() time.Time { return base }
	if err := st.RecordPostWithMeta(ctx, "alice", threadURL, "スレ", "今日", "", 25); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordPostWithMeta(ctx, "alice", threadURL, "スレ", "未確定", "", 0); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordPostWithMeta(ctx, "bob", threadURL, "スレ", "他人", "", 30); err != nil {
		t.Fatal(err)
	}

	got, err := st.ListUserPostNumbersByThreads(ctx, "alice", []string{threadURL})
	if err != nil {
		t.Fatalf("ListUserPostNumbersByThreads: %v", err)
	}
	want := []int{12, 25}
	if !reflect.DeepEqual(got[dat.CanonicalThreadIdentity(threadURL)], want) {
		t.Fatalf("got = %v, want %v", got, want)
	}
}

func TestThreadRepliesLifecycleAndSyncIndependence(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.CreateUserWithEmail(ctx, "alice", "StrongPass!234", "alice@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail: %v", err)
	}
	const url1 = "https://egg.5ch.io/test/read.cgi/livejupiter/1740123456/"
	if _, err := st.AddThread(ctx, "alice", url1, "テストスレ", "★", 10); err != nil {
		t.Fatalf("AddThread: %v", err)
	}

	// 空の状態で SetThreadReplies([]) を呼んでも行を作らない。
	if err := st.SetThreadReplies(ctx, "alice", url1, nil); err != nil {
		t.Fatalf("SetThreadReplies(nil): %v", err)
	}
	var cnt int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM thread_replies`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("thread_replies count = %d, err = %v; want 0", cnt, err)
	}

	// 返信番号 [12, 8, 12, 0] -> [8, 12] として保存。
	if err := st.SetThreadReplies(ctx, "alice", url1, []int{12, 8, 12, 0}); err != nil {
		t.Fatalf("SetThreadReplies: %v", err)
	}
	rec, found, err := st.GetThread(ctx, "alice", url1)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if !reflect.DeepEqual(rec.ReplyNumbers, []int{8, 12}) || rec.UnreadReplies() != 2 {
		t.Fatalf("rec replies = %v (unread=%d), want [8 12] (unread=2)", rec.ReplyNumbers, rec.UnreadReplies())
	}

	// ReplaceSnapshot（同期）を通しても thread_replies が消えない。
	syncReq := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: url1, Title: "テストスレ", Read: 9, Now: 9, Count: 15},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", syncReq, 99); err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	rec, _, err = st.GetThread(ctx, "alice", url1)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.ReplyNumbers, []int{8, 12}) || rec.UnreadReplies() != 1 || !reflect.DeepEqual(rec.UnreadReplyNumbers(), []int{12}) {
		t.Fatalf("after sync: replies=%v unread=%d unreadNums=%v", rec.ReplyNumbers, rec.UnreadReplies(), rec.UnreadReplyNumbers())
	}

	// 既読が 12 に達すると未読返信 0、ReadReplyNumbers に [8, 12]。
	if _, err := st.UpdateThreadProgress(ctx, "alice", url1, 12, 12, 15); err != nil {
		t.Fatal(err)
	}
	rec, _, _ = st.GetThread(ctx, "alice", url1)
	if rec.UnreadReplies() != 0 || !reflect.DeepEqual(rec.ReadReplyNumbers(), []int{8, 12}) {
		t.Fatalf("after read=12: unread=%d readNums=%v", rec.UnreadReplies(), rec.ReadReplyNumbers())
	}

	// ゴミ箱完全削除で thread_replies も消える。
	if _, err := st.DeleteThread(ctx, "alice", url1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PurgeTrashedThread(ctx, "alice", url1); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM thread_replies`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("after purge thread_replies count = %d, err = %v; want 0", cnt, err)
	}

	// セルフ退会: ユーザー DB の thread_replies は消え、日次 post_history は残る。
	if err := st.RecordPostWithMeta(ctx, "alice", url1, "テストスレ", "本文", "1.2.3.4", 7); err != nil {
		t.Fatal(err)
	}
	if err := st.SetThreadReplies(ctx, "alice", url1, []int{9}); err != nil {
		t.Fatal(err)
	}
	_, tokenID, err := st.IssueWithdrawToken(ctx, "alice", "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.WithdrawUser(ctx, tokenID, "alice"); err != nil {
		t.Fatalf("WithdrawUser: %v", err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM thread_replies WHERE username = 'alice'`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("after withdraw thread_replies count = %d, err = %v; want 0", cnt, err)
	}
	postCnt, err := st.CountPostHistory(ctx, "alice")
	if err != nil || postCnt != 1 {
		t.Fatalf("after withdraw post_history count = %d, err = %v; want 1", postCnt, err)
	}
	// unused sql import guard check
	_ = sql.ErrNoRows
}
