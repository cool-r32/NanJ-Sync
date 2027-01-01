package store

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/syncxml"
)

func TestReadHistorySeparateRowsAcrossDays(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "monasync.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	origNow := nowFunc
	defer func() { nowFunc = origNow }()

	threadURL := "https://example.invalid/test/read.cgi/board/1/"

	// 1日目: 同じスレを 2 回読むと 1 行に集約される。
	nowFunc = func() time.Time { return time.Date(2026, 12, 28, 10, 0, 0, 0, time.Local) }
	if err := st.RecordRead(ctx, "alice", threadURL, "タイトル初版"); err != nil {
		t.Fatalf("RecordRead day1-1: %v", err)
	}
	nowFunc = func() time.Time { return time.Date(2026, 12, 28, 15, 0, 0, 0, time.Local) }
	if err := st.RecordRead(ctx, "alice", threadURL, "タイトル更新"); err != nil {
		t.Fatalf("RecordRead day1-2: %v", err)
	}

	// 2日目: 同じスレを読むと別ファイル・別行として残る。
	nowFunc = func() time.Time { return time.Date(2026, 12, 29, 9, 0, 0, 0, time.Local) }
	if err := st.RecordRead(ctx, "alice", threadURL, "タイトル翌日"); err != nil {
		t.Fatalf("RecordRead day2: %v", err)
	}

	count, err := st.CountReadHistory(ctx, "alice")
	if err != nil || count != 2 {
		t.Fatalf("CountReadHistory = (%d, %v), want (2, nil)", count, err)
	}
	entries, err := st.ListReadHistory(ctx, "alice", 10, 0)
	if err != nil || len(entries) != 2 {
		t.Fatalf("ListReadHistory = (%d, %v), want 2", len(entries), err)
	}
	if entries[0].Title != "タイトル翌日" || entries[1].Title != "タイトル更新" {
		t.Fatalf("entries order/titles unexpected: %+v", entries)
	}

	// 両日のファイルが別々に存在する。
	if _, err := os.Stat(ReadDBPath(dbPath, "2026-12-28")); err != nil {
		t.Fatalf("day1 read db missing: %v", err)
	}
	if _, err := os.Stat(ReadDBPath(dbPath, "2026-12-29")); err != nil {
		t.Fatalf("day2 read db missing: %v", err)
	}
	// 書き込みが無い日は post DB ファイルを作らない。
	if _, err := os.Stat(PostDBDir(dbPath)); !os.IsNotExist(err) {
		t.Fatalf("post db dir should not exist without writes, err=%v", err)
	}
}

func TestDailySplitPaginationRetentionAndPastImmutability(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "monasync.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	origNow := nowFunc
	defer func() { nowFunc = origNow }()

	// 1日目に 120 件書き込み履歴・120 件読み込み履歴・2 件同期ログ。
	day1 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local)
	nowFunc = func() time.Time { return day1 }
	for i := 0; i < 120; i++ {
		u := fmt.Sprintf("https://example.invalid/t/%d/", i)
		if err := st.RecordRead(ctx, "alice", u, fmt.Sprintf("d1r-%d", i)); err != nil {
			t.Fatalf("RecordRead d1 %d: %v", i, err)
		}
		if err := st.RecordPost(ctx, "alice", u, fmt.Sprintf("d1p-%d", i), fmt.Sprintf("body-d1-%d", i)); err != nil {
			t.Fatalf("RecordPost d1 %d: %v", i, err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, _, err := st.ReplaceSnapshot(ctx, "alice", syncxml.Request{
			SyncNumber: 0,
			ClientName: fmt.Sprintf("client-d1-%d", i),
			ClientVer:  "1.0",
			OS:         "Android",
		}, -1); err != nil {
			t.Fatalf("ReplaceSnapshot d1 %d: %v", i, err)
		}
	}

	// 2日目へ進めて過去日ファイルのバイト列を控える。
	day2 := time.Date(2026, 12, 29, 12, 0, 0, 0, time.Local)
	nowFunc = func() time.Time { return day2 }
	// 日付ロールオーバー後の初回書き込みで前日 WAL 接続を閉じる。
	if err := st.RecordRead(ctx, "alice", "https://example.invalid/d2/0/", "d2r-0"); err != nil {
		t.Fatalf("RecordRead d2 trigger: %v", err)
	}
	if err := st.RecordPost(ctx, "alice", "https://example.invalid/d2/0/", "d2p-0", "body-d2-0"); err != nil {
		t.Fatalf("RecordPost d2 trigger: %v", err)
	}
	day1ReadBefore, err := os.ReadFile(ReadDBPath(dbPath, "2026-12-28"))
	if err != nil {
		t.Fatalf("read day1 read db before: %v", err)
	}
	day1PostBefore, err := os.ReadFile(PostDBPath(dbPath, "2026-12-28"))
	if err != nil {
		t.Fatalf("read day1 post db before: %v", err)
	}

	// 2日目にさらに 110 件ずつ追加（合計 231 件 → 全体保持上限 200 件）。
	for i := 1; i <= 110; i++ {
		u := fmt.Sprintf("https://example.invalid/d2/%d/", i)
		if err := st.RecordRead(ctx, "alice", u, fmt.Sprintf("d2r-%d", i)); err != nil {
			t.Fatalf("RecordRead d2 %d: %v", i, err)
		}
		if err := st.RecordPost(ctx, "alice", u, fmt.Sprintf("d2p-%d", i), fmt.Sprintf("body-d2-%d", i)); err != nil {
			t.Fatalf("RecordPost d2 %d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, _, err := st.ReplaceSnapshot(ctx, "alice", syncxml.Request{
			SyncNumber: 0,
			ClientName: fmt.Sprintf("client-d2-%d", i),
			ClientVer:  "1.0",
			OS:         "Android",
		}, -1); err != nil {
			t.Fatalf("ReplaceSnapshot d2 %d: %v", i, err)
		}
	}

	// 過去日ファイルは通常書き込みで書き換えられていないこと。
	day1ReadAfter, err := os.ReadFile(ReadDBPath(dbPath, "2026-12-28"))
	if err != nil {
		t.Fatalf("read day1 read db after: %v", err)
	}
	day1PostAfter, err := os.ReadFile(PostDBPath(dbPath, "2026-12-28"))
	if err != nil {
		t.Fatalf("read day1 post db after: %v", err)
	}
	if !bytes.Equal(day1ReadBefore, day1ReadAfter) {
		t.Fatal("past day read db was modified by subsequent day writes")
	}
	if !bytes.Equal(day1PostBefore, day1PostAfter) {
		t.Fatal("past day post db was modified by subsequent day writes")
	}

	// 全体件数は HistoryRetention (200) で頭打ち。
	if rc, err := st.CountReadHistory(ctx, "alice"); err != nil || rc != HistoryRetention {
		t.Fatalf("CountReadHistory = (%d, %v), want %d", rc, err, HistoryRetention)
	}
	if pc, err := st.CountPostHistory(ctx, "alice"); err != nil || pc != HistoryRetention {
		t.Fatalf("CountPostHistory = (%d, %v), want %d", pc, err, HistoryRetention)
	}

	// 日を跨ぐページングが新しい順につながる。
	page, err := st.ListPostHistory(ctx, "alice", 5, 110)
	if err != nil || len(page) != 5 {
		t.Fatalf("ListPostHistory cross-day page = (%d, %v), want 5", len(page), err)
	}
	if page[0].Excerpt != "body-d2-0" || page[1].Excerpt != "body-d1-119" {
		t.Fatalf("cross-day page order unexpected: %+v", page)
	}

	// 同期ログも日跨ぎで新しい順に返る。
	logs, err := st.GetRecentSyncLogs(ctx, "alice", 4)
	if err != nil || len(logs) != 4 {
		t.Fatalf("GetRecentSyncLogs = (%d, %v), want 4", len(logs), err)
	}
	if logs[0].ClientName != "client-d2-2" || logs[3].ClientName != "client-d1-1" {
		t.Fatalf("sync logs order unexpected: %+v", logs)
	}
}

func TestDeleteUserPurgesAcrossMultipleDays(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "monasync.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.CreateUser(ctx, "alice", "pass", false); err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}
	if err := st.CreateUser(ctx, "bob", "pass", false); err != nil {
		t.Fatalf("CreateUser bob: %v", err)
	}

	origNow := nowFunc
	defer func() { nowFunc = origNow }()

	for _, d := range []int{28, 29} {
		nowFunc = func() time.Time { return time.Date(2026, 12, d, 12, 0, 0, 0, time.Local) }
		for _, u := range []string{"alice", "bob"} {
			if err := st.RecordRead(ctx, u, "https://example.invalid/t/1/", "スレ1"); err != nil {
				t.Fatalf("RecordRead: %v", err)
			}
			if err := st.RecordPost(ctx, u, "https://example.invalid/t/1/", "スレ1", "本文"); err != nil {
				t.Fatalf("RecordPost: %v", err)
			}
			if _, _, err := st.ReplaceSnapshot(ctx, u, syncxml.Request{ClientName: "cli"}, -1); err != nil {
				t.Fatalf("ReplaceSnapshot: %v", err)
			}
		}
	}

	if err := st.DeleteUser(ctx, "alice"); err != nil {
		t.Fatalf("DeleteUser alice: %v", err)
	}
	if rc, err := st.CountReadHistory(ctx, "alice"); err != nil || rc != 0 {
		t.Fatalf("alice read count after delete = (%d, %v), want 0", rc, err)
	}
	if pc, err := st.CountPostHistory(ctx, "alice"); err != nil || pc != 0 {
		t.Fatalf("alice post count after delete = (%d, %v), want 0", pc, err)
	}
	if logs, err := st.GetRecentSyncLogs(ctx, "alice", 10); err != nil || len(logs) != 0 {
		t.Fatalf("alice sync logs after delete = (%d, %v), want 0", len(logs), err)
	}

	// bob の複数日データは残っていること。
	if rc, err := st.CountReadHistory(ctx, "bob"); err != nil || rc != 2 {
		t.Fatalf("bob read count after alice delete = (%d, %v), want 2", rc, err)
	}
	if pc, err := st.CountPostHistory(ctx, "bob"); err != nil || pc != 2 {
		t.Fatalf("bob post count after alice delete = (%d, %v), want 2", pc, err)
	}
	if logs, err := st.GetRecentSyncLogs(ctx, "bob", 10); err != nil || len(logs) != 2 {
		t.Fatalf("bob sync logs after alice delete = (%d, %v), want 2", len(logs), err)
	}
}

func TestMidnightStragglerDoesNotCloseNewDayWAL(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "monasync.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	origNow := nowFunc
	defer func() { nowFunc = origNow }()

	day1 := time.Date(2026, 12, 29, 23, 59, 59, 0, time.Local)
	day2 := time.Date(2026, 12, 30, 0, 0, 1, 0, time.Local)

	// 2日目の WAL 接続を先に開いた状態で、1日目の遅延同期ログが届く状況を再現する。
	nowFunc = func() time.Time { return day2 }
	if err := st.RecordRead(ctx, "alice", "https://example.invalid/t/d2/", "day2"); err != nil {
		t.Fatalf("RecordRead day2: %v", err)
	}
	if err := st.recordSyncLog(ctx, "alice", "straggler", "1.0", "Android", 1, day1); err != nil {
		t.Fatalf("recordSyncLog day1 straggler: %v", err)
	}

	st.readPool.mu.Lock()
	d2Entry, d2Open := st.readPool.entries["2026-12-30"]
	d1Entry, d1Open := st.readPool.entries["2026-12-29"]
	st.readPool.mu.Unlock()

	if !d2Open || !d2Entry.walMode {
		t.Fatalf("day2 WAL entry was closed or downgraded: open=%v entry=%+v", d2Open, d2Entry)
	}
	if d1Open && d1Entry.walMode {
		t.Fatalf("day1 straggler entry was opened in WAL mode unexpectedly")
	}
}
