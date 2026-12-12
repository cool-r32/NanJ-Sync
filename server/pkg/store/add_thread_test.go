package store

import (
	"context"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/syncxml"
)

const webuiThreadC = "https://example.com/test/read.cgi/board/300/"

func recordsByURL(records []ThreadRecord) map[string]ThreadRecord {
	byURL := make(map[string]ThreadRecord, len(records))
	for _, record := range records {
		byURL[record.URL] = record
	}
	return byURL
}

// AddThread は文書化された初期値と保護フラグ付きでスレを登録するんや;
// 同じ URL の二回目の追加は冪等な no-op やで。
func TestAddThreadRegistersWithProtection(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	seedTwoThreads(t, st)
	ctx := context.Background()

	added, err := st.AddThread(ctx, "user", webuiThreadC, "thread C", "", 123)
	if err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	if !added {
		t.Fatal("AddThread = false, want true for a new URL")
	}

	record, found, err := st.GetThread(ctx, "user", webuiThreadC)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.Title != "thread C" || record.Dir != "★" {
		t.Fatalf("record = %+v, want title 'thread C' in dir ★", record)
	}
	if record.Read != 0 || record.Now != 0 || record.Count != 123 {
		t.Fatalf("counters = %d/%d/%d, want 0/0/123", record.Read, record.Now, record.Count)
	}
	if !record.ServerAdded {
		t.Fatal("added thread must carry the ServerAdded protection flag")
	}
	if record.RT != nil || record.PT != nil {
		t.Fatalf("rt/pt = %v/%v, want NULL (never sent by a client)", record.RT, record.PT)
	}

	added, err = st.AddThread(ctx, "user", webuiThreadC, "thread C", "", 999)
	if err != nil {
		t.Fatalf("second AddThread: %v", err)
	}
	if added {
		t.Fatal("second AddThread = true, want false (already registered)")
	}
	record, _, err = st.GetThread(ctx, "user", webuiThreadC)
	if err != nil {
		t.Fatalf("GetThread after duplicate add: %v", err)
	}
	if record.Count != 123 {
		t.Fatalf("duplicate add changed the record: count = %d, want 123", record.Count)
	}
}

// (a) + (e): 削除同期が ON のとき、追加されたスレに触れてへん
// 通常の変更同期はそいつをゴミ箱行きにしたらあかんのや — そいつは
// ペイロード付きで state "a" として応答に残るんや、一方で保護されてへん
// 欠けたスレは通常通りゴミ箱行きになるんやで (解釈がほんまに
// 走った証拠や)。
func TestAddedThreadSurvivesDeletionInterpretedSync(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	state := seedTwoThreads(t, st)
	ctx := context.Background()
	if err := st.SetDeletionSyncEnabled(ctx, "user", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}
	if _, err := st.AddThread(ctx, "user", webuiThreadC, "thread C", "", 123); err != nil {
		t.Fatalf("AddThread: %v", err)
	}

	records, _, err := st.ReplaceSnapshot(ctx, "user", subsetRequest(state.SyncNumber, webuiThreadA), 99)
	if err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	byURL := recordsByURL(records)
	c, ok := byURL[webuiThreadC]
	if !ok {
		t.Fatalf("added thread missing from the sync response: %+v", records)
	}
	if c.State != "a" {
		t.Fatalf("added thread state = %q, want \"a\" so the payload is attached", c.State)
	}
	if c.Title != "thread C" || c.Count != 123 || c.Read != 0 || c.Now != 0 {
		t.Fatalf("added thread payload = %+v, want title/count/read/now from the add", c)
	}
	if _, ok := byURL[webuiThreadB]; ok {
		t.Fatal("unprotected missing thread B should have been deletion-interpreted")
	}

	trashed, err := st.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads: %v", err)
	}
	if len(trashed) != 1 || trashed[0].URL != webuiThreadB {
		t.Fatalf("trash = %+v, want only thread B (the added thread must not be trashed)", trashed)
	}

	// 保護はマージだけのラウンドでも生き残るんや (空の変更なし
	// 同期はスナップショット全体を書き換えるんや): フラグは
	// load → re-insert を往復せなあかんのやで。
	records, state2, err := st.ReplaceSnapshot(ctx, "user", syncxml.Request{
		SyncNumber:  state.SyncNumber,
		Entities:    syncxml.RequestItems{},
		ThreadGroup: syncxml.RequestGroup{Category: "favorite"},
	}, 99)
	if err != nil {
		t.Fatalf("empty ReplaceSnapshot: %v", err)
	}
	_ = state2
	if _, ok := recordsByURL(records)[webuiThreadC]; !ok {
		t.Fatal("added thread lost after an empty sync")
	}
	record, found, err := st.GetThread(ctx, "user", webuiThreadC)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if !record.ServerAdded {
		t.Fatal("protection flag did not survive the empty sync's snapshot rewrite")
	}
}

// (b): クライアントのリクエストが追加されたスレを運んできたら、フラグは
// 消えるんや; それ以降そのスレは他のどれとも同じように削除解釈されるんやで。
func TestProtectionClearsOnAdoptionThenDeletionApplies(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	state := seedTwoThreads(t, st)
	ctx := context.Background()
	if err := st.SetDeletionSyncEnabled(ctx, "user", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}
	if _, err := st.AddThread(ctx, "user", webuiThreadC, "thread C", "", 123); err != nil {
		t.Fatalf("AddThread: %v", err)
	}

	// 採用や: クライアントは今 A と C を送ってくるんや。
	_, state2, err := st.ReplaceSnapshot(ctx, "user", subsetRequest(state.SyncNumber, webuiThreadA, webuiThreadC), 99)
	if err != nil {
		t.Fatalf("adoption ReplaceSnapshot: %v", err)
	}
	record, found, err := st.GetThread(ctx, "user", webuiThreadC)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.ServerAdded {
		t.Fatal("protection flag must clear once a client sends the thread")
	}

	// ほな C のおらんスナップショットはそいつを消すんや、通常のスレと一緒やで。
	records, _, err := st.ReplaceSnapshot(ctx, "user", subsetRequest(state2.SyncNumber, webuiThreadA), 99)
	if err != nil {
		t.Fatalf("post-adoption ReplaceSnapshot: %v", err)
	}
	if _, ok := recordsByURL(records)[webuiThreadC]; ok {
		t.Fatal("adopted thread should be deletion-interpreted once unprotected")
	}
	trashed, err := st.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads: %v", err)
	}
	foundC := false
	for _, entry := range trashed {
		if entry.URL == webuiThreadC {
			foundC = true
		}
	}
	if !foundC {
		t.Fatalf("trash = %+v, want the adopted thread C in it", trashed)
	}
}

// (c): 復元の罠や。ゴミ箱から復元されたスレは次の通常の変更同期
// (非ゼロの sync_number、最低一つスレが送られとるやつや) を生き残らな
// あかんのや — 保護フラグより前は、その同期がどのデバイスも受け取る前に
// そいつをまたゴミ箱行きにしとったんやで。
func TestRestoredThreadSurvivesOrdinarySync(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	state := seedTwoThreads(t, st)
	ctx := context.Background()
	if err := st.SetDeletionSyncEnabled(ctx, "user", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}

	// B を解釈で消して、ほんでゴミ箱から復元するんや。
	_, state2, err := st.ReplaceSnapshot(ctx, "user", subsetRequest(state.SyncNumber, webuiThreadA), 99)
	if err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	restored, err := st.RestoreThread(ctx, "user", webuiThreadB)
	if err != nil || !restored {
		t.Fatalf("RestoreThread: restored=%v err=%v", restored, err)
	}

	record, found, err := st.GetThread(ctx, "user", webuiThreadB)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if !record.ServerAdded {
		t.Fatal("restored thread must carry the ServerAdded protection flag")
	}

	// 罠や: B に触れてへん通常の変更同期やねん。
	records, state3, err := st.ReplaceSnapshot(ctx, "user", subsetRequest(state2.SyncNumber, webuiThreadA), 99)
	if err != nil {
		t.Fatalf("ordinary ReplaceSnapshot: %v", err)
	}
	b, ok := recordsByURL(records)[webuiThreadB]
	if !ok {
		t.Fatalf("restored thread was trashed again by the ordinary sync: %+v", records)
	}
	if b.Title != "thread B" || b.Read != 5 || b.Count != 20 {
		t.Fatalf("restored record = %+v, want its data preserved", b)
	}
	trashed, err := st.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads: %v", err)
	}
	if len(trashed) != 0 {
		t.Fatalf("trash = %+v, want empty (restore must stick)", trashed)
	}

	// クライアントが B を送ったら (採用や)、保護は消えて後の
	// 不在は B を通常通り消すんやで。
	if _, _, err := st.ReplaceSnapshot(ctx, "user", subsetRequest(state3.SyncNumber, webuiThreadA, webuiThreadB), 99); err != nil {
		t.Fatalf("adoption ReplaceSnapshot: %v", err)
	}
	record, _, err = st.GetThread(ctx, "user", webuiThreadB)
	if err != nil {
		t.Fatalf("GetThread after adoption: %v", err)
	}
	if record.ServerAdded {
		t.Fatal("protection must clear once a client sends the restored thread")
	}
}

// 保護されたスレのタイトルなし送信は採用の証拠やあらへん:
// ChMate 側の部分送信が保護を落としたらあかんのや。マージは
// タイトルを保存済みレコードから埋めるんやから、フラグの判断は
// 生のリクエストタイトルを見なあかんねん — このテストはフラグが
// タイトルなし送信 (とその後の不在) を生き残ることを固定しとるし、
// 初めてのタイトル付き送信では今も消えることも固定しとるんやで。
func TestTitleLessSendDoesNotClearProtection(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	state := seedTwoThreads(t, st)
	ctx := context.Background()
	if err := st.SetDeletionSyncEnabled(ctx, "user", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}
	if _, err := st.AddThread(ctx, "user", webuiThreadC, "thread C", "", 123); err != nil {
		t.Fatalf("AddThread: %v", err)
	}

	send := func(syncNumber int64, threads ...syncxml.RequestThread) ClientState {
		t.Helper()
		ids := ""
		for i := range threads {
			if ids != "" {
				ids += ","
			}
			ids += threads[i].ID
		}
		_, next, err := st.ReplaceSnapshot(ctx, "user", syncxml.Request{
			SyncNumber:  syncNumber,
			Entities:    syncxml.RequestItems{Threads: threads},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: ids}}},
		}, 99)
		if err != nil {
			t.Fatalf("ReplaceSnapshot: %v", err)
		}
		return next
	}
	flagOf := func() bool {
		t.Helper()
		record, found, err := st.GetThread(ctx, "user", webuiThreadC)
		if err != nil || !found {
			t.Fatalf("GetThread C: found=%v err=%v", found, err)
		}
		return record.ServerAdded
	}

	// C のタイトルなし送信や (A はタイトル付きで送るからガードは成立するんや)。
	state = send(state.SyncNumber,
		syncxml.RequestThread{ID: "1", URL: webuiThreadA, Title: "thread A", Read: 10, Now: 10, Count: 40},
		syncxml.RequestThread{ID: "2", URL: webuiThreadC, Title: "", Read: 0, Now: 0, Count: 123},
	)
	if !flagOf() {
		t.Fatal("a title-less send cleared the protection flag")
	}

	// タイトルなし送信の後の不在でも C をゴミ箱行きにしたらあかんのや。
	state = send(state.SyncNumber,
		syncxml.RequestThread{ID: "1", URL: webuiThreadA, Title: "thread A", Read: 10, Now: 10, Count: 40},
	)
	if !flagOf() {
		t.Fatal("protected thread was trashed after a title-less send plus absence")
	}

	// タイトル付き送信は採用や: フラグは消えるんやで。
	state = send(state.SyncNumber,
		syncxml.RequestThread{ID: "1", URL: webuiThreadA, Title: "thread A", Read: 10, Now: 10, Count: 40},
		syncxml.RequestThread{ID: "2", URL: webuiThreadC, Title: "thread C", Read: 0, Now: 0, Count: 123},
	)
	if flagOf() {
		t.Fatal("a titled send must clear the protection flag")
	}
	_ = state
}

// ゴミ箱におる URL を追加したら墓石が消えるんや (RestoreThread と
// 同じルールや) ほんでスレを新たに登録するんやで。
func TestAddThreadClearsTombstone(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local)))
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	seedTwoThreads(t, st)
	ctx := context.Background()

	if _, err := st.DeleteThread(ctx, "user", webuiThreadA); err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}
	trashed, err := st.ListTrashedThreads(ctx, "user")
	if err != nil || len(trashed) != 1 {
		t.Fatalf("trash = %+v err=%v, want thread A", trashed, err)
	}

	added, err := st.AddThread(ctx, "user", webuiThreadA, "thread A re-added", "", 55)
	if err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	if !added {
		t.Fatal("AddThread = false, want true (a tombstone is not a registration)")
	}
	trashed, err = st.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads: %v", err)
	}
	if len(trashed) != 0 {
		t.Fatalf("trash = %+v, want the tombstone cleared by the add", trashed)
	}
	record, found, err := st.GetThread(ctx, "user", webuiThreadA)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.Title != "thread A re-added" || record.Count != 55 || !record.ServerAdded {
		t.Fatalf("record = %+v, want the fresh add with protection", record)
	}
}
