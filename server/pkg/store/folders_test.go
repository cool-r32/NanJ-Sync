package store

import (
	"context"
	"testing"

	"github.com/romtenma/monasync/pkg/syncxml"
)

// フォルダの CRUD や (WishList 24)。フォルダは threads.folder
// の値そのものや：空文字は未分類、フォルダ一覧は DISTINCT や。
func TestThreadFolders(t *testing.T) {
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	urlA := "https://example.com/test/read.cgi/board/111/"
	urlB := "https://example.com/test/read.cgi/board/222/"
	urlC := "https://example.com/test/read.cgi/board/333/"
	if _, err := st.AddThread(ctx, "user", urlA, "スレA", "★", 10); err != nil {
		t.Fatalf("AddThread A: %v", err)
	}
	if _, err := st.AddThread(ctx, "user", urlB, "スレB", "★", 10); err != nil {
		t.Fatalf("AddThread B: %v", err)
	}
	if _, err := st.AddThread(ctx, "user", urlC, "スレC", "★", 10); err != nil {
		t.Fatalf("AddThread C: %v", err)
	}

	// 新しく追加したスレは未分類や。
	threads, err := st.ListThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}
	for _, thread := range threads {
		if thread.Folder != "" {
			t.Fatalf("new thread %s folder = %q, want empty (unfiled)", thread.URL, thread.Folder)
		}
	}
	folders, err := st.ListFolders(ctx, "user")
	if err != nil || len(folders) != 0 {
		t.Fatalf("ListFolders (empty) = %v, %v; want empty", folders, err)
	}

	// 移動は永続化されるで。
	moved, err := st.MoveThreadToFolder(ctx, "user", urlA, "あとで読む")
	if err != nil || !moved {
		t.Fatalf("MoveThreadToFolder A = %v, %v; want true, nil", moved, err)
	}
	moved, err = st.MoveThreadToFolder(ctx, "user", urlB, "あとで読む")
	if err != nil || !moved {
		t.Fatalf("MoveThreadToFolder B = %v, %v; want true, nil", moved, err)
	}
	// 前後の空白は取れるで。
	moved, err = st.MoveThreadToFolder(ctx, "user", urlC, "  仕事  ")
	if err != nil || !moved {
		t.Fatalf("MoveThreadToFolder C = %v, %v; want true, nil", moved, err)
	}
	record, found, err := st.GetThread(ctx, "user", urlC)
	if err != nil || !found || record.Folder != "仕事" {
		t.Fatalf("GetThread C folder = %q, found = %v, err = %v; want 仕事", record.Folder, found, err)
	}

	// フォルダ一覧は DISTINCT で名前順、未分類は入らへん。
	folders, err = st.ListFolders(ctx, "user")
	if err != nil {
		t.Fatalf("ListFolders: %v", err)
	}
	if len(folders) != 2 || folders[0] != "あとで読む" || folders[1] != "仕事" {
		t.Fatalf("ListFolders = %v, want [あとで読む 仕事]", folders)
	}

	// ユーザー別や：bob には user のフォルダは見えへん。
	folders, _ = st.ListFolders(ctx, "bob")
	if len(folders) != 0 {
		t.Fatalf("bob ListFolders = %v, want empty", folders)
	}

	// 存在せえへんスレの移動は false や。
	moved, err = st.MoveThreadToFolder(ctx, "user", "https://example.com/test/read.cgi/board/999/", "あとで読む")
	if err != nil || moved {
		t.Fatalf("MoveThreadToFolder missing = %v, %v; want false, nil", moved, err)
	}

	// 未分類に戻せるで。
	moved, err = st.MoveThreadToFolder(ctx, "user", urlB, "")
	if err != nil || !moved {
		t.Fatalf("MoveThreadToFolder B to unfiled = %v, %v; want true, nil", moved, err)
	}
	record, _, _ = st.GetThread(ctx, "user", urlB)
	if record.Folder != "" {
		t.Fatalf("GetThread B folder = %q, want empty", record.Folder)
	}

	// フォルダ削除：中のスレは消えへん、未分類に戻るだけや。
	// 件数も変わらへん (ネガティブコントロール)。
	before, _ := st.ListThreads(ctx, "user")
	deleted, err := st.DeleteFolder(ctx, "user", "あとで読む")
	if err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("DeleteFolder count = %d, want 1 (only A left in the folder)", deleted)
	}
	after, _ := st.ListThreads(ctx, "user")
	if len(after) != len(before) {
		t.Fatalf("thread count changed by DeleteFolder: %d -> %d", len(before), len(after))
	}
	record, _, _ = st.GetThread(ctx, "user", urlA)
	if record.Folder != "" {
		t.Fatalf("GetThread A folder after DeleteFolder = %q, want empty", record.Folder)
	}
	folders, _ = st.ListFolders(ctx, "user")
	if len(folders) != 1 || folders[0] != "仕事" {
		t.Fatalf("ListFolders after delete = %v, want [仕事]", folders)
	}

	// 未分類は消せへん (0件扱い)。
	deleted, err = st.DeleteFolder(ctx, "user", "")
	if err != nil || deleted != 0 {
		t.Fatalf("DeleteFolder empty = %d, %v; want 0, nil", deleted, err)
	}
	deleted, err = st.DeleteFolder(ctx, "user", "あらへんフォルダ")
	if err != nil || deleted != 0 {
		t.Fatalf("DeleteFolder missing = %d, %v; want 0, nil", deleted, err)
	}
}

// 同期でフォルダが消えへんことの証明や (WishList 24 の最重要
// テスト)。ReplaceSnapshot は threads を全消しして入れ直す
// 方式やから、folder を引き継がへんと同期のたびに未分類に
// 戻ってしまう — その引き継ぎをここで見るで。
func TestReplaceSnapshotPreservesFolders(t *testing.T) {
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
	// A をフォルダへ、D を別のフォルダへ移す。B は未分類のままや。
	if _, err := st.MoveThreadToFolder(ctx, "user", urlA, "あとで読む"); err != nil {
		t.Fatalf("MoveThreadToFolder A: %v", err)
	}
	if _, err := st.MoveThreadToFolder(ctx, "user", urlD, "残す"); err != nil {
		t.Fatalf("MoveThreadToFolder D: %v", err)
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
	if byURL[urlA].Folder != "あとで読む" {
		t.Fatalf("A folder after sync = %q, want あとで読む", byURL[urlA].Folder)
	}
	if byURL[urlB].Folder != "" {
		t.Fatalf("B folder after sync = %q, want empty", byURL[urlB].Folder)
	}
	if byURL[urlC].Folder != "" {
		t.Fatalf("C (new) folder after sync = %q, want empty", byURL[urlC].Folder)
	}
	if byURL[urlD].Folder != "残す" {
		t.Fatalf("D (not in request) folder after sync = %q, want 残す", byURL[urlD].Folder)
	}

	// DB に残っとる値も同じや (返り値だけやないことを見る)。
	threads, err := st.ListThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}
	byURL = map[string]ThreadRecord{}
	for _, record := range threads {
		byURL[record.URL] = record
	}
	if byURL[urlA].Folder != "あとで読む" || byURL[urlD].Folder != "残す" {
		t.Fatalf("ListThreads folders after sync = %q / %q, want あとで読む / 残す", byURL[urlA].Folder, byURL[urlD].Folder)
	}
	// フォルダ一覧も同期で変わらへん。
	folders, _ := st.ListFolders(ctx, "user")
	if len(folders) != 2 || folders[0] != "あとで読む" || folders[1] != "残す" {
		t.Fatalf("ListFolders after sync = %v, want [あとで読む 残す]", folders)
	}
}
