package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/dbopen"
	"github.com/romtenma/monasync/pkg/syncxml"
)

func i64p(v int64) *int64 { return &v }

func makeSyncReq(clientID, syncNumber int64, threads []syncxml.RequestThread, dirs []syncxml.RequestDir) syncxml.Request {
	return syncxml.Request{
		ClientID:    clientID,
		SyncNumber:  syncNumber,
		ClientName:  "2chMate",
		ClientVer:   "0.8.10.252",
		OS:          "Android 15",
		Entities:    syncxml.RequestItems{Threads: threads},
		ThreadGroup: syncxml.RequestGroup{Category: "favorite", Struct: "default", Dirs: dirs},
	}
}

func TestSyncSnapshotsCaptureAndDedup(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// 初回空状態の同期前ではスナップショットは作られない。
	req1 := makeSyncReq(100, 0, []syncxml.RequestThread{
		{ID: "1", URL: "https://example.com/t/1/", Title: "スレ1", Read: 1, Now: 2, Count: 3, RT: i64p(0), PT: i64p(123)},
		{ID: "2", URL: "https://example.com/t/2/", Title: "スレ2", Read: 4, Now: 5, Count: 6},
	}, []syncxml.RequestDir{
		{Name: "★", IDList: "1"},
		{Name: "★★", IDList: "2"},
	})
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", req1, 30); err != nil {
		t.Fatalf("sync1: %v", err)
	}
	snaps, err := st.ListSyncSnapshots(ctx, "alice")
	if err != nil {
		t.Fatalf("ListSyncSnapshots: %v", err)
	}
	if len(snaps) != 0 {
		t.Fatalf("initial empty before_sync snapshots = %d, want 0", len(snaps))
	}

	// extra_groups を保存してから空差分同期を送る。直前の状態（2 スレ＋RT=0/nil＋extra_groups）が保存される。
	const extraXML = `<thread_group category="label" struct="default"><dir name="ラベル1" id_list="1"/></thread_group>`
	if err := st.SaveExtraGroups(ctx, "alice", extraXML); err != nil {
		t.Fatalf("SaveExtraGroups: %v", err)
	}
	emptyReq := makeSyncReq(100, 1, nil, nil)
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", emptyReq, 30); err != nil {
		t.Fatalf("sync2: %v", err)
	}
	snaps, err = st.ListSyncSnapshots(ctx, "alice")
	if err != nil {
		t.Fatalf("ListSyncSnapshots: %v", err)
	}
	if len(snaps) != 1 {
		t.Fatalf("snapshots after sync2 = %d, want 1", len(snaps))
	}
	if snaps[0].Reason != SnapshotReasonBeforeSync || snaps[0].SyncNumber != 2 || snaps[0].ThreadCount != 2 || snaps[0].DeletedCount != 0 {
		t.Fatalf("unexpected meta: %+v", snaps[0])
	}
	if snaps[0].ClientName != "2chMate" || snaps[0].ClientVersion != "0.8.10.252" || snaps[0].OS != "Android 15" {
		t.Fatalf("unexpected client meta: %+v", snaps[0])
	}

	// 変更なし同期（空差分）では payload_sha256 一致により行が増えない。
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", makeSyncReq(100, 2, nil, nil), 30); err != nil {
		t.Fatalf("sync3: %v", err)
	}
	snaps, err = st.ListSyncSnapshots(ctx, "alice")
	if err != nil {
		t.Fatalf("ListSyncSnapshots: %v", err)
	}
	if len(snaps) != 1 {
		t.Fatalf("unchanged sync should dedup; got %d rows", len(snaps))
	}

	// 同一内容のフル再送信でも行が増えない。
	sameReq := makeSyncReq(100, 3, req1.Entities.Threads, req1.ThreadGroup.Dirs)
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", sameReq, 30); err != nil {
		t.Fatalf("sync4: %v", err)
	}
	snaps, err = st.ListSyncSnapshots(ctx, "alice")
	if err != nil {
		t.Fatalf("ListSyncSnapshots: %v", err)
	}
	if len(snaps) != 1 {
		t.Fatalf("identical full sync should dedup; got %d rows", len(snaps))
	}

	// WebUI 操作（フォルダ移動・星変更・DAT落ち印・削除・追加）の後に同期すると、その直前状態が救われる。
	if _, err := st.MoveThreadToFolder(ctx, "alice", "https://example.com/t/1/", "雑談"); err != nil {
		t.Fatalf("MoveThreadToFolder: %v", err)
	}
	if err := st.SetThreadArchived(ctx, "alice", "https://example.com/t/1/", true); err != nil {
		t.Fatalf("SetThreadArchived: %v", err)
	}
	if _, err := st.SetThreadStar(ctx, "alice", "https://example.com/t/1/", 4); err != nil {
		t.Fatalf("SetThreadStar: %v", err)
	}
	if _, err := st.DeleteThread(ctx, "alice", "https://example.com/t/2/"); err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}
	if _, err := st.AddThread(ctx, "alice", "https://example.com/t/3/", "スレ3", "★★★", 10); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", makeSyncReq(100, 7, nil, nil), 30); err != nil {
		t.Fatalf("sync5: %v", err)
	}
	snaps, err = st.ListSyncSnapshots(ctx, "alice")
	if err != nil {
		t.Fatalf("ListSyncSnapshots: %v", err)
	}
	if len(snaps) != 2 {
		t.Fatalf("snapshots after WebUI edits + sync = %d, want 2", len(snaps))
	}
	webEditSnapID := snaps[0].ID
	if snaps[0].ThreadCount != 2 || snaps[0].DeletedCount != 1 {
		t.Fatalf("webEditSnap meta = %+v, want 2 threads & 1 deleted", snaps[0])
	}

	// 初期状態（snaps[1]）へ復元し、rt=0 / pt=123 / rt=nil / pt=nil / extra_groups の完全復元を確認する。
	if _, err := st.RestoreSyncSnapshot(ctx, "alice", snaps[1].ID); err != nil {
		t.Fatalf("RestoreSyncSnapshot(initial): %v", err)
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := loadExistingThreads(ctx, tx, "alice")
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	loadedDel, err := loadDeletedThreads(ctx, tx, "alice")
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	_ = tx.Rollback()

	if len(loaded) != 2 || len(loadedDel) != 0 {
		t.Fatalf("restored counts: threads=%d deleted=%d, want 2, 0", len(loaded), len(loadedDel))
	}
	t1 := loaded["https://example.com/t/1/"]
	if t1.RT == nil || *t1.RT != 0 || t1.PT == nil || *t1.PT != 123 {
		t.Fatalf("t1 rt/pt = %v/%v, want 0/123", t1.RT, t1.PT)
	}
	t2 := loaded["https://example.com/t/2/"]
	if t2.RT != nil || t2.PT != nil {
		t.Fatalf("t2 rt/pt = %v/%v, want nil/nil", t2.RT, t2.PT)
	}
	gotExtra, err := st.LoadExtraGroups(ctx, "alice")
	if err != nil || gotExtra != extraXML {
		t.Fatalf("LoadExtraGroups = %q (err=%v), want %q", gotExtra, err, extraXML)
	}

	// WebUI 編集後スナップショットへも復元でき、folder / archived / deleted が戻ること。
	if _, err := st.RestoreSyncSnapshot(ctx, "alice", webEditSnapID); err != nil {
		t.Fatalf("RestoreSyncSnapshot(webEdit): %v", err)
	}
	th1, found, err := st.GetThread(ctx, "alice", "https://example.com/t/1/")
	if err != nil || !found {
		t.Fatalf("GetThread t1: found=%v err=%v", found, err)
	}
	if th1.Folder != "雑談" || !th1.Archived || th1.Dir != "★★★★" {
		t.Fatalf("t1 after restore = %+v, want folder=雑談 archived=true dir=★★★★", th1)
	}
	trashed, err := st.ListTrashedThreads(ctx, "alice")
	if err != nil || len(trashed) != 1 || trashed[0].URL != "https://example.com/t/2/" {
		t.Fatalf("trashed after restore = %+v (err=%v)", trashed, err)
	}
}

func TestSyncSnapshotsRollbackOnError(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if _, err := st.AddThread(ctx, "alice", "https://example.com/t/1/", "スレ1", "★", 1); err != nil {
		t.Fatal(err)
	}
	// 上限 0 で ErrSyncLimitExceeded → スナップショットも作られない。
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", makeSyncReq(1, 0, nil, nil), 0); !errors.Is(err, ErrSyncLimitExceeded) {
		t.Fatalf("want ErrSyncLimitExceeded, got %v", err)
	}
	// 不正 sync_number → スナップショットも作られない。
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", makeSyncReq(1, -1, nil, nil), 30); !errors.Is(err, ErrInvalidSyncNumber) {
		t.Fatalf("want ErrInvalidSyncNumber, got %v", err)
	}
	snaps, err := st.ListSyncSnapshots(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 0 {
		t.Fatalf("failed syncs must not persist snapshots; got %d", len(snaps))
	}
}

func TestSyncSnapshotsRetentionAndCaps(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	origNow := nowFunc
	t.Cleanup(func() { nowFunc = origNow })

	base := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	// 1. 同一日に 100 回状態変化する同期を行っても、最新 30 件に剪定される。
	for i := 0; i < 100; i++ {
		nowFunc = func() time.Time { return base.Add(time.Duration(i) * time.Second) }
		req := makeSyncReq(1, int64(i), []syncxml.RequestThread{
			{ID: "1", URL: "https://example.com/t/1/", Title: fmt.Sprintf("スレ-%d", i), Read: int64(i), Now: int64(i), Count: int64(i + 1)},
		}, []syncxml.RequestDir{{Name: "★", IDList: "1"}})
		if _, _, err := st.ReplaceSnapshot(ctx, "admin", req, -1); err != nil {
			t.Fatalf("same-day sync %d: %v", i, err)
		}
	}
	snaps, err := st.ListSyncSnapshots(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != maxSnapshotsRecentKeep {
		t.Fatalf("same-day snapshots = %d, want %d", len(snaps), maxSnapshotsRecentKeep)
	}

	// 2. 過去 35 日（各日 2 回）＋当日 35 回 → 当日の最新 30 件＋過去 30 日分の各日最新 1 件＝計 60 件。
	for d := 35; d >= 1; d-- {
		dayBase := time.Date(2026, 12, 31, 9, 0, 0, 0, time.Local).AddDate(0, 0, -d)
		for k := 0; k < 2; k++ {
			ts := dayBase.Add(time.Duration(k) * time.Hour)
			nowFunc = func() time.Time { return ts }
			req := makeSyncReq(1, 0, []syncxml.RequestThread{
				{ID: "1", URL: fmt.Sprintf("https://example.com/d/%d/%d/", d, k), Title: fmt.Sprintf("d%d-k%d", d, k), Read: 1, Now: 1, Count: 1},
			}, []syncxml.RequestDir{{Name: "★", IDList: "1"}})
			if _, _, err := st.ReplaceSnapshot(ctx, "bob", req, -1); err != nil {
				t.Fatalf("multiday sync d=%d k=%d: %v", d, k, err)
			}
		}
	}
	for k := 0; k < 35; k++ {
		ts := base.Add(time.Duration(k) * time.Minute)
		nowFunc = func() time.Time { return ts }
		req := makeSyncReq(1, 0, []syncxml.RequestThread{
			{ID: "1", URL: fmt.Sprintf("https://example.com/today/%d/", k), Title: fmt.Sprintf("today-%d", k), Read: 1, Now: 1, Count: 1},
		}, []syncxml.RequestDir{{Name: "★", IDList: "1"}})
		if _, _, err := st.ReplaceSnapshot(ctx, "bob", req, -1); err != nil {
			t.Fatalf("today sync k=%d: %v", k, err)
		}
	}
	bobSnaps, err := st.ListSyncSnapshots(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(bobSnaps) != maxSnapshotsTotalPerUser {
		t.Fatalf("multiday snapshots = %d, want %d", len(bobSnaps), maxSnapshotsTotalPerUser)
	}
	// 最古（60 件目）のスナップショットも正常に復元できること。
	oldestID := bobSnaps[len(bobSnaps)-1].ID
	if _, err := st.RestoreSyncSnapshot(ctx, "bob", oldestID); err != nil {
		t.Fatalf("restore 60th oldest snapshot failed: %v", err)
	}

	// 3. 合計圧縮サイズ上限 5 MiB（ランダム文字列で gzip 圧縮を効きにくくする）。
	// 1 回あたり約 1.2 MiB 圧縮 × 6 回投入 → 5 MiB 以内（かつ元の 6 件より少ない）に剪定され最新 1 件以上残る。
	makeRandomTitle := func(n int) string {
		buf := make([]byte, n)
		if _, err := rand.Read(buf); err != nil {
			t.Fatal(err)
		}
		return base64.RawStdEncoding.EncodeToString(buf)
	}
	for i := 0; i < 6; i++ {
		raw := makeRandomTitle(1_200_000)
		ts := base.Add(time.Duration(i+1) * time.Second)
		nowFunc = func() time.Time { return ts }
		req := makeSyncReq(1, 0, []syncxml.RequestThread{
			{ID: "1", URL: "https://example.com/big/1/", Title: raw, Read: int64(i), Now: int64(i), Count: int64(i + 1)},
		}, []syncxml.RequestDir{{Name: "★", IDList: "1"}})
		if _, _, err := st.ReplaceSnapshot(ctx, "biguser", req, -1); err != nil {
			t.Fatalf("big sync %d: %v", i, err)
		}
	}
	bigSnaps, err := st.ListSyncSnapshots(ctx, "biguser")
	if err != nil {
		t.Fatal(err)
	}
	var totalBytes int64
	for _, s := range bigSnaps {
		totalBytes += s.PayloadBytes
	}
	if len(bigSnaps) == 0 || len(bigSnaps) >= 5 {
		t.Fatalf("expected pruning under 5 MiB byte cap; got %d rows (bytes=%d)", len(bigSnaps), totalBytes)
	}
	if totalBytes > maxSnapshotsBytesPerUser {
		t.Fatalf("total compressed bytes = %d, exceeds limit %d", totalBytes, maxSnapshotsBytesPerUser)
	}

	// 4. 未圧縮 JSON 8 MiB 超の巨大状態はスキップされ、同期自体は成功する。
	huge := string(bytes.Repeat([]byte("A"), maxSnapshotUncompressedBytes+1024))
	if _, err := st.AddThread(ctx, "hugeuser", "https://example.com/huge/1/", huge, "★", 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "hugeuser", makeSyncReq(1, 0, nil, nil), 30); err != nil {
		t.Fatalf("sync with >8MiB state should still succeed: %v", err)
	}
	hugeSnaps, err := st.ListSyncSnapshots(ctx, "hugeuser")
	if err != nil {
		t.Fatal(err)
	}
	if len(hugeSnaps) != 0 {
		t.Fatalf(">8MiB snapshot must be skipped; got %d rows", len(hugeSnaps))
	}
}

func TestRestoreSyncSnapshotPreventsReDeletionAndAllowsUndo(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.SetDeletionSyncEnabled(ctx, "alice", true); err != nil {
		t.Fatal(err)
	}
	// 正常登録: スレ 1 (★), スレ 2 (★★★)
	initReq := makeSyncReq(777, 0, []syncxml.RequestThread{
		{ID: "1", URL: "https://example.com/t/1/", Title: "スレ1", Read: 1, Now: 1, Count: 5},
		{ID: "2", URL: "https://example.com/t/2/", Title: "スレ2", Read: 2, Now: 2, Count: 10},
	}, []syncxml.RequestDir{
		{Name: "★", IDList: "1"},
		{Name: "★★★", IDList: "2"},
	})
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", initReq, 30); err != nil {
		t.Fatal(err)
	}

	// 事故同期: 削除同期 ON でスレ 1 が消え、スレ 2 の星が ★ に破損。
	brokenReq := makeSyncReq(777, 1, []syncxml.RequestThread{
		{ID: "1", URL: "https://example.com/t/2/", Title: "スレ2", Read: 2, Now: 2, Count: 10},
	}, []syncxml.RequestDir{{Name: "★", IDList: "1"}})
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", brokenReq, 30); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := st.GetClientInfo(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	snaps, err := st.ListSyncSnapshots(ctx, "alice")
	if err != nil || len(snaps) != 1 {
		t.Fatalf("expected 1 before_sync snapshot, got %d (err=%v)", len(snaps), err)
	}

	// 復元実行。
	res, err := st.RestoreSyncSnapshot(ctx, "alice", snaps[0].ID)
	if err != nil {
		t.Fatalf("RestoreSyncSnapshot: %v", err)
	}
	if res.RestoredThreads != 2 || res.NewSyncNumber != beforeInfo.SyncNumber+1 || res.SavedBeforeID == 0 {
		t.Fatalf("unexpected restore result: %+v (before sync=%d)", res, beforeInfo.SyncNumber)
	}

	// clients の制限カウンタと client_id が巻き戻っていないこと。
	afterInfo, err := st.GetClientInfo(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if afterInfo.ClientID != beforeInfo.ClientID || afterInfo.SyncDay != beforeInfo.SyncDay ||
		afterInfo.SyncCount != beforeInfo.SyncCount || afterInfo.LastSyncAt != beforeInfo.LastSyncAt {
		t.Fatalf("client metadata altered by restore: before=%+v after=%+v", beforeInfo, afterInfo)
	}
	if afterInfo.SyncNumber != beforeInfo.SyncNumber+1 {
		t.Fatalf("sync_number = %d, want %d", afterInfo.SyncNumber, beforeInfo.SyncNumber+1)
	}

	// 壊れた端末が次回同期しても、スレ 1 は再削除されず state="a" で押し戻され、
	// スレ 2 の星ランクは ★★★ のまま state="u" で押し戻される。
	nextReq := makeSyncReq(777, beforeInfo.SyncNumber, []syncxml.RequestThread{
		{ID: "1", URL: "https://example.com/t/2/", Title: "スレ2", Read: 2, Now: 2, Count: 10},
	}, []syncxml.RequestDir{{Name: "★", IDList: "1"}})
	records, _, err := st.ReplaceSnapshot(ctx, "alice", nextReq, 30)
	if err != nil {
		t.Fatalf("post-restore sync: %v", err)
	}
	byURL := map[string]ThreadRecord{}
	for _, r := range records {
		byURL[r.URL] = r
	}
	if r1, ok := byURL["https://example.com/t/1/"]; !ok || r1.State != "a" || !r1.ServerAdded {
		t.Fatalf("restored thread 1 should be pushed back with state=a & server_added=true: %+v", r1)
	}
	if r2, ok := byURL["https://example.com/t/2/"]; !ok || r2.State != "u" || r2.Dir != "★★★" {
		t.Fatalf("restored thread 2 should push back star ★★★ with state=u: %+v", r2)
	}

	// before_restore スナップショットから破損直前の状態へ戻せる（復元の取り消し）。
	snapsAfter, err := st.ListSyncSnapshots(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	var beforeRestoreID int64
	for _, s := range snapsAfter {
		if s.Reason == SnapshotReasonBeforeRestore {
			beforeRestoreID = s.ID
			break
		}
	}
	if beforeRestoreID == 0 {
		t.Fatalf("before_restore snapshot missing: %+v", snapsAfter)
	}
	if _, err := st.RestoreSyncSnapshot(ctx, "alice", beforeRestoreID); err != nil {
		t.Fatalf("undo restore via before_restore: %v", err)
	}
	undone, err := st.ListThreads(ctx, "alice")
	if err != nil || len(undone) != 1 || undone[0].URL != "https://example.com/t/2/" || undone[0].Dir != "★" {
		t.Fatalf("unexpected state after undo restore: %+v (err=%v)", undone, err)
	}
}

func TestSyncSnapshotsIsolationCorruptionEncryptionAndCleanup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "monasync.db")
	key := make([]byte, dbopen.KeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}

	st, err := OpenWithKey(dbPath, key)
	if err != nil {
		t.Fatalf("OpenWithKey: %v", err)
	}

	if err := st.CreateUserWithEmail(ctx, "alice", "StrongPass!234", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateUser(ctx, "bob", "StrongPass!234", false); err != nil {
		t.Fatal(err)
	}
	// alice に 2 回同期して 1 件スナップショット作成
	req1 := makeSyncReq(1, 0, []syncxml.RequestThread{
		{ID: "1", URL: "https://example.com/a/1/", Title: "Aliceスレ1", Read: 1, Now: 1, Count: 5},
	}, []syncxml.RequestDir{{Name: "★", IDList: "1"}})
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", req1, 30); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", makeSyncReq(1, 1, nil, nil), 30); err != nil {
		t.Fatal(err)
	}
	aliceSnaps, err := st.ListSyncSnapshots(ctx, "alice")
	if err != nil || len(aliceSnaps) != 1 {
		t.Fatalf("alice snapshots = %d (err=%v)", len(aliceSnaps), err)
	}

	// 他ユーザー (bob) からの復元や不正 ID は ErrSnapshotNotFound。
	if _, err := st.RestoreSyncSnapshot(ctx, "bob", aliceSnaps[0].ID); !errors.Is(err, ErrSnapshotNotFound) {
		t.Fatalf("cross-user restore = %v, want ErrSnapshotNotFound", err)
	}
	if _, err := st.RestoreSyncSnapshot(ctx, "alice", 0); !errors.Is(err, ErrSnapshotNotFound) {
		t.Fatalf("zero id restore = %v, want ErrSnapshotNotFound", err)
	}

	// 破損 gzip BLOB は ErrSnapshotCorrupt。
	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO sync_snapshots (username, reason, sync_number, thread_count, deleted_count, payload_sha256, payload_gzip, payload_bytes, created_at, created_ns)
		VALUES ('bob', 'before_sync', 1, 0, 0, 'deadbeef', X'010203', 3, '2026-12-31T00:00:00Z', 1)
	`); err != nil {
		t.Fatal(err)
	}
	bobSnaps, err := st.ListSyncSnapshots(ctx, "bob")
	if err != nil || len(bobSnaps) != 1 {
		t.Fatalf("bob snapshots = %d (err=%v)", len(bobSnaps), err)
	}
	if _, err := st.RestoreSyncSnapshot(ctx, "bob", bobSnaps[0].ID); !errors.Is(err, ErrSnapshotCorrupt) {
		t.Fatalf("corrupt payload restore = %v, want ErrSnapshotCorrupt", err)
	}

	// 暗号化 DB の backup (VACUUM INTO) でスナップショットが平文漏洩せず保持・復元できること。
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(dir, "monasync_backup.db")
	mainKey, err := dbopen.DeriveKey(key, dbopen.InfoMainDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := dbopen.Backup(ctx, dbPath, backupPath, mainKey); err != nil {
		t.Fatalf("dbopen.Backup: %v", err)
	}
	isPlain, err := dbopen.IsPlainSQLiteFile(backupPath)
	if err != nil || isPlain {
		t.Fatalf("backup plaintext check: isPlain=%v err=%v", isPlain, err)
	}

	bst, err := OpenWithKey(backupPath, key)
	if err != nil {
		t.Fatalf("reopen backup: %v", err)
	}
	defer bst.Close()

	reopenedSnaps, err := bst.ListSyncSnapshots(ctx, "alice")
	if err != nil || len(reopenedSnaps) != 1 {
		t.Fatalf("backup alice snapshots = %d (err=%v)", len(reopenedSnaps), err)
	}
	if reopenedSnaps[0].PayloadSHA256 != aliceSnaps[0].PayloadSHA256 {
		t.Fatalf("sha mismatch: got %s want %s", reopenedSnaps[0].PayloadSHA256, aliceSnaps[0].PayloadSHA256)
	}
	if _, err := bst.RestoreSyncSnapshot(ctx, "alice", reopenedSnaps[0].ID); err != nil {
		t.Fatalf("restore from encrypted backup: %v", err)
	}

	// DeleteUser / WithdrawUser で対象ユーザーの sync_snapshots が完全消去されること。
	if err := bst.DeleteUser(ctx, "bob"); err != nil {
		t.Fatalf("DeleteUser bob: %v", err)
	}
	if cnt := countUserSnapshots(t, bst.db, "bob"); cnt != 0 {
		t.Fatalf("bob snapshots after DeleteUser = %d, want 0", cnt)
	}
	_, tokenID, err := bst.IssueWithdrawToken(ctx, "alice", "alice@example.com")
	if err != nil {
		t.Fatalf("IssueWithdrawToken: %v", err)
	}
	if err := bst.WithdrawUser(ctx, tokenID, "alice"); err != nil {
		t.Fatalf("WithdrawUser: %v", err)
	}
	if cnt := countUserSnapshots(t, bst.db, "alice"); cnt != 0 {
		t.Fatalf("alice snapshots after WithdrawUser = %d, want 0", cnt)
	}
}

func countUserSnapshots(t *testing.T, db *sql.DB, username string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sync_snapshots WHERE username = ?`, username).Scan(&n); err != nil {
		t.Fatalf("count snapshots(%s): %v", username, err)
	}
	return n
}
