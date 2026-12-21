package store

import (
	"context"
	"testing"

	"github.com/romtenma/monasync/pkg/syncxml"
)

// DAT落ちの印や (スレ一覧の表示フィルタ用)。開いたときか新着
// チェックのときに現行 DAT が無くて過去ログ倉庫から取れたら立つ、
// 現行 DAT が取れたら外れる。既定は false (DAT落ちやない・不明) や。
func TestSetThreadArchived(t *testing.T) {
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	urlA := "https://example.com/test/read.cgi/board/111/"
	if _, err := st.AddThread(ctx, "user", urlA, "スレA", "★", 10); err != nil {
		t.Fatalf("AddThread A: %v", err)
	}

	// 新しく追加したスレは DAT落ちやない (不明も含めて false) や。
	record, found, err := st.GetThread(ctx, "user", urlA)
	if err != nil || !found || record.Archived {
		t.Fatalf("new thread archived = %v, want false (found=%v err=%v)", record.Archived, found, err)
	}

	// 印を付ける・外すで。
	if err := st.SetThreadArchived(ctx, "user", urlA, true); err != nil {
		t.Fatalf("SetThreadArchived true: %v", err)
	}
	record, _, _ = st.GetThread(ctx, "user", urlA)
	if !record.Archived {
		t.Fatal("after set true: archived = false, want true")
	}
	threads, err := st.ListThreads(ctx, "user")
	if err != nil || len(threads) != 1 || !threads[0].Archived {
		t.Fatalf("ListThreads archived = %v, want true", threads)
	}
	if err := st.SetThreadArchived(ctx, "user", urlA, false); err != nil {
		t.Fatalf("SetThreadArchived false: %v", err)
	}
	record, _, _ = st.GetThread(ctx, "user", urlA)
	if record.Archived {
		t.Fatal("after set false: archived = true, want false")
	}

	// 知らんスレに付けてもエラーにはならへん (0行更新や)。
	if err := st.SetThreadArchived(ctx, "user", "https://example.com/test/read.cgi/board/999/", true); err != nil {
		t.Fatalf("SetThreadArchived unknown: %v", err)
	}
}

// DAT落ちの表示設定や (スレ一覧用)。既定 (未保存) は true
// (表示する = 今まで通り) や。
func TestShowArchivedThreads(t *testing.T) {
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	show, err := st.ShowArchivedThreads(ctx, "user")
	if err != nil || !show {
		t.Fatalf("default show = %v, %v; want true, nil", show, err)
	}
	if err := st.SetShowArchivedThreads(ctx, "user", false); err != nil {
		t.Fatalf("SetShowArchivedThreads false: %v", err)
	}
	show, err = st.ShowArchivedThreads(ctx, "user")
	if err != nil || show {
		t.Fatalf("after set false: show = %v, %v; want false, nil", show, err)
	}
	if err := st.SetShowArchivedThreads(ctx, "user", true); err != nil {
		t.Fatalf("SetShowArchivedThreads true: %v", err)
	}
	show, err = st.ShowArchivedThreads(ctx, "user")
	if err != nil || !show {
		t.Fatalf("after set true: show = %v, %v; want true, nil", show, err)
	}
}

// 同期は threads を全消しして入れ直す方式やけど、archived は
// クライアントが送ってこへん WebUI だけの値やから、Folder と
// 同じく既存の値を引き継ぐで。
func TestReplaceSnapshotPreservesArchived(t *testing.T) {
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	urlA := "https://example.com/test/read.cgi/board/111/"
	urlB := "https://example.com/test/read.cgi/board/222/"
	urlC := "https://example.com/test/read.cgi/board/333/"
	urlD := "https://example.com/test/read.cgi/board/444/"
	seedReq := syncxml.Request{
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: urlA, Title: "スレA", Read: 1, Now: 1, Count: 10},
			{ID: "2", URL: urlB, Title: "スレB", Read: 2, Now: 2, Count: 10},
			{ID: "3", URL: urlD, Title: "スレD", Read: 0, Now: 0, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1 2 3"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "user", seedReq, 30); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	// A だけ DAT落ちの印を付ける。B・D は付けへん。
	if err := st.SetThreadArchived(ctx, "user", urlA, true); err != nil {
		t.Fatalf("SetThreadArchived A: %v", err)
	}

	// 同期：A・B・C (新規) を送る。D は送らへん (削除同期は
	// 既定 OFF やから残るはずや)。
	syncReq := syncxml.Request{
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: urlA, Title: "スレA", Read: 5, Now: 5, Count: 12},
			{ID: "2", URL: urlB, Title: "スレB", Read: 2, Now: 2, Count: 10},
			{ID: "4", URL: urlC, Title: "スレC", Read: 0, Now: 0, Count: 3},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1 2 4"}}},
	}
	records, _, err := st.ReplaceSnapshot(ctx, "user", syncReq, 30)
	if err != nil {
		t.Fatalf("sync ReplaceSnapshot: %v", err)
	}
	if len(records) != 4 {
		t.Fatalf("records length = %d, want 4 (A, B, C, D)", len(records))
	}
	byURL := map[string]ThreadRecord{}
	for _, record := range records {
		byURL[record.URL] = record
	}
	// リクエストに入っとった A は印が残るで。
	if !byURL[urlA].Archived {
		t.Fatal("A in-request: archived = false, want true (preserved)")
	}
	// B・C・D は付いとらん。
	for _, url := range []string{urlB, urlC, urlD} {
		if byURL[url].Archived {
			t.Fatalf("%s: archived = true, want false", url)
		}
	}
}

// 1000件いったスレも DAT落ち扱いや: 印が無くても Count が 1000
// なら死んだスレや。999件はまだ生きとるで。
func TestThreadRecordIsDead(t *testing.T) {
	cases := []struct {
		name     string
		record   ThreadRecord
		wantDead bool
	}{
		{"oyster 印あり", ThreadRecord{Archived: true, Count: 5}, true},
		{"1000件", ThreadRecord{Count: 1000}, true},
		{"1001件", ThreadRecord{Count: 1001}, true},
		{"999件", ThreadRecord{Count: 999}, false},
		{"生きとる", ThreadRecord{Count: 5}, false},
		{"印なし・件数なし", ThreadRecord{}, false},
	}
	for _, tc := range cases {
		if got := tc.record.IsDead(); got != tc.wantDead {
			t.Errorf("%s: IsDead() = %v, want %v", tc.name, got, tc.wantDead)
		}
	}
}
