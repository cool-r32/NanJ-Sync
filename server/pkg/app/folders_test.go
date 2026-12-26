package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
)

// フォルダ分け表示の順序や (WishList 24)：フォルダ名順で
// 未分類は一番下、その中は正規の表示順 (Dir、タイトル、URL) や。
func TestGroupThreadsByFolder(t *testing.T) {
	mk := func(dir, folder, url, title string) store.ThreadRecord {
		return store.ThreadRecord{Dir: dir, Folder: folder, URL: url, Title: title, Read: 1, Now: 1, Count: 1}
	}
	egg := "https://egg.5ch.io/test/read.cgi/"
	threads := []store.ThreadRecord{
		mk("★", "", egg+"software/1001/", "Unfiled B"),
		mk("★★", "仕事", egg+"software/1002/", "Work A"),
		mk("★", "あとで読む", egg+"software/1003/", "Later B"),
		mk("★", "あとで読む", egg+"software/1004/", "Later A"),
		mk("☆", "", egg+"software/1005/", "Unfiled A"),
		mk("★", "仕事", egg+"software/1006/", "Work B"),
	}

	groups := groupThreadsByFolder(threads)
	if len(groups) != 3 {
		t.Fatalf("groups = %d, want 3", len(groups))
	}
	// あとで読む → 仕事 → 未分類や。
	if groups[0].Folder != "あとで読む" || groups[0].Count != 2 {
		t.Fatalf("group 0 = %+v, want あとで読む (2件)", groups[0])
	}
	if groups[1].Folder != "仕事" || groups[1].Count != 2 {
		t.Fatalf("group 1 = %+v, want 仕事 (2件)", groups[1])
	}
	if groups[2].Folder != "" || groups[2].Count != 2 {
		t.Fatalf("group 2 = %+v, want 未分類 (2件)", groups[2])
	}
	// フォルダの中はタイトル順や。
	if groups[0].DirGroups[0].Threads[0].Title != "Later A" || groups[0].DirGroups[0].Threads[1].Title != "Later B" {
		t.Fatalf("あとで読む order = %+v, want Later A, Later B", groups[0].DirGroups[0].Threads)
	}
	// 仕事の中は Dir 降順 (★★ が ★ より先) や。
	if groups[1].DirGroups[0].Dir != "★★" || groups[1].DirGroups[1].Dir != "★" {
		t.Fatalf("仕事 dir groups = %+v, want ★★ then ★", groups[1].DirGroups)
	}
	// 未分類の中は Dir 降順 (★ が ☆ より先) や。
	if groups[2].DirGroups[0].Dir != "★" || groups[2].DirGroups[1].Dir != "☆" {
		t.Fatalf("未分類 dir groups = %+v, want ★ then ☆", groups[2].DirGroups)
	}

	if got := groupThreadsByFolder(nil); len(got) != 0 {
		t.Fatalf("empty list: groups = %v, want none", got)
	}
}

// お気に入り一覧にフォルダ分け表示が出ることや (WishList 24)。
func TestHandleAdminPageFolders(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	egg := "https://egg.5ch.io/test/read.cgi/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: egg + "software/1001/", Title: "スレA", Read: 1, Now: 1, Count: 5},
			{ID: "2", URL: egg + "software/1002/", Title: "スレB", Read: 1, Now: 1, Count: 5},
			{ID: "3", URL: egg + "software/1003/", Title: "スレC", Read: 1, Now: 1, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1 2 3"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	if _, err := srv.store.MoveThreadToFolder(ctx, "user", egg+"software/1001/", "あとで読む"); err != nil {
		t.Fatalf("MoveThreadToFolder: %v", err)
	}

	httpReq := httptest.NewRequest(http.MethodGet, "/", nil)
	httpReq.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleAdminPage(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	// フォルダ見出し：あとで読む (1件) が未分類 (2件) より先や。
	for _, marker := range []string{
		`class="folder-group-header"`,
		`📁 あとで読む (1件)`,
		`📁 未分類 (2件)`,
		`action="/threads/folder/move"`,
		`name="new_folder"`,
		`action="/threads/folder/delete"`,
		`makeFolderGroupHeader`,
		`function compareFolderNames`,
		`data-folder="あとで読む"`,
	} {
		if !strings.Contains(body, marker) {
			t.Fatalf("admin page should contain %q", marker)
		}
	}
	if strings.Index(body, "📁 あとで読む") > strings.Index(body, "📁 未分類") {
		t.Fatal("folder あとで読む should come before 未分類")
	}
	// 未分類の見出しには削除フォームはあらへん (名前付きだけや)。
	if strings.Count(body, `action="/threads/folder/delete"`) != 1 {
		t.Fatalf("folder delete forms = %d, want 1 (only the named folder)", strings.Count(body, `action="/threads/folder/delete"`))
	}
	// 移動ドロップダウンにフォルダ一覧が出るで。
	if !strings.Contains(body, `<option value="あとで読む"`) {
		t.Fatal("move dropdown should list the existing folder")
	}
}

// フォルダ移動ハンドラや (WishList 24)。
func TestHandleFolderMove(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	egg := "https://egg.5ch.io/test/read.cgi/"
	threadURL := egg + "software/1001/"
	if _, err := srv.store.AddThread(ctx, "user", threadURL, "スレA", "★", 5); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	post := func(form string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/threads/folder/move", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleFolderMove(rec, req)
		return rec
	}

	// GET は 405 や。
	req := httptest.NewRequest(http.MethodGet, "/threads/folder/move", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleFolderMove(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET move: status = %d, want 405", rec.Code)
	}

	// select で既存フォルダへ移すで。
	form := url.Values{"url": {threadURL}, "folder": {"あとで読む"}}.Encode()
	rec = post(form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST move: status = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	record, _, _ := srv.store.GetThread(ctx, "user", threadURL)
	if record.Folder != "あとで読む" {
		t.Fatalf("after move: folder = %q, want あとで読む", record.Folder)
	}
	if !strings.Contains(rec.Header().Get("Location"), "message=") {
		t.Fatalf("redirect should carry a message: %q", rec.Header().Get("Location"))
	}

	// new_folder が空やなかったらそっちが勝つ (新規フォルダ作成)。
	form = url.Values{"url": {threadURL}, "folder": {"あとで読む"}, "new_folder": {"仕事"}}.Encode()
	rec = post(form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST move with new_folder: status = %d, want 303", rec.Code)
	}
	record, _, _ = srv.store.GetThread(ctx, "user", threadURL)
	if record.Folder != "仕事" {
		t.Fatalf("after move with new_folder: folder = %q, want 仕事", record.Folder)
	}
	folders, _ := srv.store.ListFolders(ctx, "user")
	if len(folders) != 1 || folders[0] != "仕事" {
		t.Fatalf("folders after new_folder move = %v, want [仕事]", folders)
	}

	// 未分類に戻せるで。
	form = url.Values{"url": {threadURL}, "folder": {""}}.Encode()
	rec = post(form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST move to unfiled: status = %d, want 303", rec.Code)
	}
	record, _, _ = srv.store.GetThread(ctx, "user", threadURL)
	if record.Folder != "" {
		t.Fatalf("after move to unfiled: folder = %q, want empty", record.Folder)
	}

	// あらへんスレは 303 でメッセージ付き (一覧へ戻るで)。
	form = url.Values{"url": {egg + "software/9999/"}, "folder": {"仕事"}}.Encode()
	rec = post(form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST move missing thread: status = %d, want 303", rec.Code)
	}

	// 「未分類」はフォルダ名に使えへん (未分類グループの表示名と
	// 被って、同じ見出しが2つ並んでしまうから)。400 や。
	form = url.Values{"url": {threadURL}, "new_folder": {"未分類"}}.Encode()
	rec = post(form)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST move with folder 未分類: status = %d, want 400", rec.Code)
	}
	record, _, _ = srv.store.GetThread(ctx, "user", threadURL)
	if record.Folder != "" {
		t.Fatalf("after rejected move: folder = %q, want empty (unchanged)", record.Folder)
	}
	// 前後の空白だけの名前も未分類として弾かれるで。
	form = url.Values{"url": {threadURL}, "new_folder": {"  未分類  "}}.Encode()
	rec = post(form)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST move with folder '  未分類  ': status = %d, want 400", rec.Code)
	}
}

// フォルダ削除ハンドラや (WishList 24)：中のスレは消えへん。
func TestHandleFolderDelete(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	egg := "https://egg.5ch.io/test/read.cgi/"
	urlA := egg + "software/1001/"
	urlB := egg + "software/1002/"
	if _, err := srv.store.AddThread(ctx, "user", urlA, "スレA", "★", 5); err != nil {
		t.Fatalf("AddThread A: %v", err)
	}
	if _, err := srv.store.AddThread(ctx, "user", urlB, "スレB", "★", 5); err != nil {
		t.Fatalf("AddThread B: %v", err)
	}
	if _, err := srv.store.MoveThreadToFolder(ctx, "user", urlA, "あとで読む"); err != nil {
		t.Fatalf("MoveThreadToFolder A: %v", err)
	}
	if _, err := srv.store.MoveThreadToFolder(ctx, "user", urlB, "あとで読む"); err != nil {
		t.Fatalf("MoveThreadToFolder B: %v", err)
	}

	// GET は 405 や。
	req := httptest.NewRequest(http.MethodGet, "/threads/folder/delete", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleFolderDelete(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET delete: status = %d, want 405", rec.Code)
	}

	// 削除：2件とも未分類に戻って、件数は変わらへん。
	form := url.Values{"folder": {"あとで読む"}}.Encode()
	req = httptest.NewRequest(http.MethodPost, "/threads/folder/delete", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleFolderDelete(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST delete: status = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	threads, _ := srv.store.ListThreads(ctx, "user")
	if len(threads) != 2 {
		t.Fatalf("thread count after delete = %d, want 2 (no thread deleted)", len(threads))
	}
	for _, thread := range threads {
		if thread.Folder != "" {
			t.Fatalf("thread %s folder after delete = %q, want empty", thread.URL, thread.Folder)
		}
	}
	folders, _ := srv.store.ListFolders(ctx, "user")
	if len(folders) != 0 {
		t.Fatalf("folders after delete = %v, want empty", folders)
	}

	// あらへんフォルダは 303 でメッセージ付きや。
	req = httptest.NewRequest(http.MethodPost, "/threads/folder/delete", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleFolderDelete(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST delete missing folder: status = %d, want 303", rec.Code)
	}
}
