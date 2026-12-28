package store

import (
	"context"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/syncxml"
)

const webuiThreadA = "https://example.com/test/read.cgi/board/100/"
const webuiThreadB = "https://example.com/test/read.cgi/board/200/"

func seedTwoThreads(t *testing.T, st *Store) ClientState {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: webuiThreadA, Title: "thread A", Read: 10, Now: 10, Count: 40},
			{ID: "2", URL: webuiThreadB, Title: "thread B", Read: 5, Now: 5, Count: 20},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1,2"}}},
	}
	_, state, err := st.ReplaceSnapshot(context.Background(), "user", req, 99)
	if err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	return state
}

// ビューアの書き戻しはカウンタを決して下げてはならない。取得した
// DAT は電話が既に報告したものより古いことがある。
func TestUpdateThreadProgressNeverLowersCounters(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	seedTwoThreads(t, st)
	ctx := context.Background()

	found, err := st.UpdateThreadProgress(ctx, "user", webuiThreadA, 4, 30, 25)
	if err != nil {
		t.Fatalf("UpdateThreadProgress: %v", err)
	}
	if !found {
		t.Fatal("UpdateThreadProgress found = false, want true")
	}

	record, found, err := st.GetThread(ctx, "user", webuiThreadA)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	// read は 10 であり、ビューアの報告は 4 → 10 のまま。now 10 → 30 (最大値)。
	// count は 40 であり、ビューアの報告は 25 → 40 のまま。
	if record.Read != 10 || record.Now != 30 || record.Count != 40 {
		t.Fatalf("record = read %d now %d count %d, want 10/30/40 (per-field max)", record.Read, record.Now, record.Count)
	}
}

// 管理者の Edit パスはそのまま設定する振る舞いを保持する。
func TestUpdateThreadStillSetsVerbatim(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	seedTwoThreads(t, st)
	ctx := context.Background()

	if _, err := st.UpdateThread(ctx, "user", webuiThreadA, 2, 3, 4); err != nil {
		t.Fatalf("UpdateThread: %v", err)
	}
	record, _, err := st.GetThread(ctx, "user", webuiThreadA)
	if err != nil {
		t.Fatalf("GetThread: %v", err)
	}
	if record.Read != 2 || record.Now != 3 || record.Count != 4 {
		t.Fatalf("record = %d/%d/%d, want verbatim 2/3/4", record.Read, record.Now, record.Count)
	}
}

func TestDeletionSyncSettingDefaultsOff(t *testing.T) {
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	enabled, err := st.DeletionSyncEnabled(ctx, "user")
	if err != nil {
		t.Fatalf("DeletionSyncEnabled: %v", err)
	}
	if enabled {
		t.Fatal("deletion sync must default to OFF")
	}
	if err := st.SetDeletionSyncEnabled(ctx, "user", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled(true): %v", err)
	}
	enabled, err = st.DeletionSyncEnabled(ctx, "user")
	if err != nil || !enabled {
		t.Fatalf("after set: enabled=%v err=%v, want true", enabled, err)
	}
	if err := st.SetDeletionSyncEnabled(ctx, "user", false); err != nil {
		t.Fatalf("SetDeletionSyncEnabled(false): %v", err)
	}
	enabled, err = st.DeletionSyncEnabled(ctx, "user")
	if err != nil || enabled {
		t.Fatalf("after unset: enabled=%v err=%v, want false", enabled, err)
	}
}

func TestDefaultViewSettingDefaultsNormal(t *testing.T) {
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	tree, err := st.DefaultViewTree(ctx, "user")
	if err != nil {
		t.Fatalf("DefaultViewTree: %v", err)
	}
	if tree {
		t.Fatal("default view must default to the normal view")
	}
	if err := st.SetDefaultViewTree(ctx, "user", true); err != nil {
		t.Fatalf("SetDefaultViewTree(true): %v", err)
	}
	tree, err = st.DefaultViewTree(ctx, "user")
	if err != nil || !tree {
		t.Fatalf("after set: tree=%v err=%v, want true", tree, err)
	}
	// 保存された値はリテラルなモード名であるため、他の何かで
	// 書かれた値も同じように読み戻される。
	value, found, err := st.GetSetting(ctx, "user", SettingDefaultViewMode)
	if err != nil || !found || value != "tree" {
		t.Fatalf("stored setting = %q (found=%v, err=%v), want \"tree\"", value, found, err)
	}
	if err := st.SetDefaultViewTree(ctx, "user", false); err != nil {
		t.Fatalf("SetDefaultViewTree(false): %v", err)
	}
	tree, err = st.DefaultViewTree(ctx, "user")
	if err != nil || tree {
		t.Fatalf("after unset: tree=%v err=%v, want false", tree, err)
	}
}

func subsetRequest(syncNumber int64, urls ...string) syncxml.Request {
	threads := make([]syncxml.RequestThread, 0, len(urls))
	ids := ""
	for i, u := range urls {
		id := string(rune('1' + i))
		threads = append(threads, syncxml.RequestThread{ID: id, URL: u, Title: "thread", Read: 1, Now: 1, Count: 1})
		if ids != "" {
			ids += ","
		}
		ids += id
	}
	return syncxml.Request{
		SyncNumber:  syncNumber,
		Entities:    syncxml.RequestItems{Threads: threads},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: ids}}},
	}
}

// 削除同期が OFF (デフォルト) のとき、保存済みスレを省略する
// スナップショットスタイルのリクエストはそれを保持する —
// バイト単位でフォーク本来のマージのみの振る舞いである。
func TestDeletionInterpretationOffKeepsMissingThreads(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	state := seedTwoThreads(t, st)
	ctx := context.Background()

	records, _, err := st.ReplaceSnapshot(ctx, "user", subsetRequest(state.SyncNumber, webuiThreadA), 99)
	if err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2 (nothing deleted while OFF)", len(records))
	}
	trashed, err := st.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads: %v", err)
	}
	if len(trashed) != 0 {
		t.Fatalf("trash = %d, want 0 while OFF", len(trashed))
	}
}

// sync_number == 0 はマージラウンドであり、設定が ON でも不在で削除してはならない。
func TestDeletionInterpretationSkipsMergeRound(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	seedTwoThreads(t, st)
	ctx := context.Background()
	if err := st.SetDeletionSyncEnabled(ctx, "user", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}

	records, _, err := st.ReplaceSnapshot(ctx, "user", subsetRequest(0, webuiThreadA), 99)
	if err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2 (merge round must not delete)", len(records))
	}
}

// 空のリクエスト (ChMate の "no change") は設定が ON で非ゼロの
// sync_number でも削除してはならない。
func TestDeletionInterpretationSkipsEmptyRequest(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	state := seedTwoThreads(t, st)
	ctx := context.Background()
	if err := st.SetDeletionSyncEnabled(ctx, "user", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}

	empty := syncxml.Request{
		SyncNumber:  state.SyncNumber,
		Entities:    syncxml.RequestItems{},
		ThreadGroup: syncxml.RequestGroup{Category: "favorite"},
	}
	records, _, err := st.ReplaceSnapshot(ctx, "user", empty, 99)
	if err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2 (empty request must not delete)", len(records))
	}
}

// 全ガードが満たされた場合、欠けたスレはデータ付きでゴミ箱へ移り、
// 復元で戻すと次の同期でそのスレがデバイスへ返される。
func TestDeletionInterpretationTrashesAndRestoreReturns(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	state := seedTwoThreads(t, st)
	ctx := context.Background()
	if err := st.SetDeletionSyncEnabled(ctx, "user", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}

	records, state2, err := st.ReplaceSnapshot(ctx, "user", subsetRequest(state.SyncNumber, webuiThreadA), 99)
	if err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	if len(records) != 1 || records[0].URL != webuiThreadA {
		t.Fatalf("records = %+v, want only thread A", records)
	}

	trashed, err := st.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads: %v", err)
	}
	if len(trashed) != 1 || trashed[0].URL != webuiThreadB {
		t.Fatalf("trash = %+v, want thread B", trashed)
	}
	if trashed[0].Title != "thread B" || trashed[0].Read != 5 || trashed[0].Count != 20 {
		t.Fatalf("trash entry lost its data: %+v", trashed[0])
	}

	stored, err := st.ListThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}
	if len(stored) != 1 {
		t.Fatalf("stored = %d, want 1 (trashed threads leave the favorites list)", len(stored))
	}

	restored, err := st.RestoreThread(ctx, "user", webuiThreadB)
	if err != nil {
		t.Fatalf("RestoreThread: %v", err)
	}
	if !restored {
		t.Fatal("RestoreThread = false, want true")
	}

	trashed, err = st.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads after restore: %v", err)
	}
	if len(trashed) != 0 {
		t.Fatalf("trash after restore = %d, want 0", len(trashed))
	}

	// デバイスからの変更なし同期は今度こそスレ B を再び返さなければならない。
	records, _, err = st.ReplaceSnapshot(ctx, "user", syncxml.Request{
		SyncNumber:  state2.SyncNumber,
		Entities:    syncxml.RequestItems{},
		ThreadGroup: syncxml.RequestGroup{Category: "favorite"},
	}, 99)
	if err != nil {
		t.Fatalf("post-restore ReplaceSnapshot: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records after restore sync = %d, want 2", len(records))
	}
	byURL := map[string]ThreadRecord{}
	for _, record := range records {
		byURL[record.URL] = record
	}
	b, ok := byURL[webuiThreadB]
	if !ok {
		t.Fatal("restored thread B missing from sync response")
	}
	if b.Title != "thread B" || b.Read != 5 || b.Count != 20 {
		t.Fatalf("restored record = %+v, want title/read/count preserved", b)
	}
}

func TestPurgeTrashedThread(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	if _, err := st.DeleteThread(ctx, "user", webuiThreadA); err != nil {
		t.Fatalf("DeleteThread on empty store: %v", err)
	}
	seedTwoThreads(t, st)
	if _, err := st.DeleteThread(ctx, "user", webuiThreadA); err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}

	trashed, err := st.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads: %v", err)
	}
	if len(trashed) != 1 || trashed[0].Title != "thread A" {
		t.Fatalf("trash = %+v, want thread A with its data", trashed)
	}

	purged, err := st.PurgeTrashedThread(ctx, "user", webuiThreadA)
	if err != nil {
		t.Fatalf("PurgeTrashedThread: %v", err)
	}
	if !purged {
		t.Fatal("PurgeTrashedThread = false, want true")
	}
	trashed, err = st.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads after purge: %v", err)
	}
	if len(trashed) != 0 {
		t.Fatalf("trash after purge = %d, want 0", len(trashed))
	}
}
