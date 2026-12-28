package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
)

// 正規の表示順は星ランク (Dir) 降順（実機確認に基づく決定）、
// 次に文字列としてのスレタイトル昇順、タイブレークは URL 昇順 —
// それ以外はない。未読状態はキーではない（全部既読の ★★★★★ スレが
// 未読の ☆ スレより前に来る）。板もキーではない（違う板のスレ同士は
// タイトルで混ざり合う。同じ板のスレがアプリで固まって見えるのは、
// タイトルに共通の接頭辞があるからだけである）。
// なお compareThreadDirs 自体の昇順を反転しているため、星ランク以外の
// Dir 値は ★★★★★ より前に並ぶ。
func TestSortThreadsForDisplay(t *testing.T) {
	mk := func(dir, url, title string, read, count int64) store.ThreadRecord {
		return store.ThreadRecord{Dir: dir, URL: url, Title: title, Read: read, Now: read, Count: count}
	}
	egg := "https://egg.5ch.io/test/read.cgi/"
	greta := "https://greta.5ch.net/test/read.cgi/"
	threads := []store.ThreadRecord{
		mk("★★★", egg+"software/1001/", "Bravo", 5, 5),    // 既読
		mk("★", egg+"software/1002/", "Zulu", 1, 4),       // 未読
		mk("★", egg+"software/1003/", "Alpha", 3, 3),      // 既読
		mk("★", egg+"game/1004/", "Middle", 0, 2),         // 未読
		mk("☆", egg+"game/1005/", "First", 2, 2),          // 既読
		mk("★", greta+"software/1006/", "Aardvark", 0, 1), // 未読
		mk("★★★★★", egg+"game/1007/", "Last", 7, 7),       // 既読
		// 1009 と同じタイトル：タイブレークは URL が決める。
		mk("★", egg+"software/1008/", "Alpha", 2, 9),                  // 未読
		mk("★", egg+"software/1009/", "Alpha", 0, 3),                  // 未読
		mk("★", "https://example.com/no-board-here", "NoBoard", 1, 1), // 既読
		// 星ランクですらない値：compareThreadDirs の反転で全ランクの前。
		mk("メモ", egg+"game/1010/", "UnknownDir", 0, 5), // 未読
		mk("★★★★", egg+"game/1011/", "Four", 1, 2),     // 未読
		mk("★★", egg+"game/1012/", "Two", 1, 1),        // 既読
	}

	sortThreadsForDisplay(threads)

	if len(threads) != 13 {
		t.Fatalf("threads length = %d, want 13", len(threads))
	}
	wantOrder := []string{
		egg + "game/1010/",                  // 不明な dir（compareThreadDirs 反転により先頭）
		egg + "game/1007/",                  // ★★★★★ グループ — 既読だが、ランクが未読状態に勝つ
		egg + "game/1011/",                  // ★★★★ グループ
		egg + "software/1001/",              // ★★★ グループ
		egg + "game/1012/",                  // ★★ グループ
		greta + "software/1006/",            // ★、Aardvark（別ホストだが、タイトル順は同じ）
		egg + "software/1003/",              // ★、Alpha、3つのうち一番小さい URL
		egg + "software/1008/",              // ★、Alpha
		egg + "software/1009/",              // ★、Alpha
		egg + "game/1004/",                  // ★、Middle — game 板はグループを作らない
		"https://example.com/no-board-here", // ★、NoBoard
		egg + "software/1002/",              // ★、Zulu
		egg + "game/1005/",                  // ☆ グループ
	}
	for i, url := range wantOrder {
		if threads[i].URL != url {
			t.Fatalf("threads[%d] = %s, want %s (full order: %+v)", i, threads[i].URL, url, threads)
		}
	}

	sortThreadsForDisplay(nil) // 空リストでも panic しないこと
}

// 星ランク比較だけを取り出したテスト：ChMate のランク梯子全部を
// 昇順に並べ、不明な値は全ランクの後とする。
func TestCompareThreadDirs(t *testing.T) {
	ladder := []string{"☆", "★", "★★", "★★★", "★★★★", "★★★★★"}
	for i := 0; i < len(ladder); i++ {
		for j := 0; j < len(ladder); j++ {
			got := compareThreadDirs(ladder[i], ladder[j])
			switch {
			case i < j && got >= 0:
				t.Fatalf("compareThreadDirs(%q, %q) = %d, want < 0", ladder[i], ladder[j], got)
			case i > j && got <= 0:
				t.Fatalf("compareThreadDirs(%q, %q) = %d, want > 0", ladder[i], ladder[j], got)
			case i == j && got != 0:
				t.Fatalf("compareThreadDirs(%q, %q) = %d, want 0", ladder[i], ladder[j], got)
			}
		}
	}
	if got := compareThreadDirs("メモ", "★★★★★"); got <= 0 {
		t.Fatalf("unknown dir must sort after every rank, got %d", got)
	}
	if got := compareThreadDirs("★", "メモ"); got >= 0 {
		t.Fatalf("ranked dir must sort before unknown values, got %d", got)
	}
}

// groupThreadsForDisplay は表示ソート済みリストを Dir の境界だけで
// 分割し、順序を保ったままにする。未読状態でグループが割れることはない：
// 既読と未読が混ざっている Dir は、見出し1つの下に
// 1グループのまま残る。
func TestGroupThreadsForDisplay(t *testing.T) {
	mk := func(dir, url string, read, count int64) store.ThreadRecord {
		return store.ThreadRecord{Dir: dir, URL: url, Read: read, Now: read, Count: count}
	}
	groups := groupThreadsForDisplay([]store.ThreadRecord{
		mk("☆", "u1", 1, 1), mk("★", "u2", 1, 1), mk("★", "u3", 1, 1), mk("★★★", "u4", 1, 1),
	})
	if len(groups) != 3 {
		t.Fatalf("groups = %d, want 3", len(groups))
	}
	if groups[0].Dir != "☆" || len(groups[0].Threads) != 1 || groups[0].Threads[0].URL != "u1" {
		t.Fatalf("group 0 = %+v", groups[0])
	}
	if groups[1].Dir != "★" || len(groups[1].Threads) != 2 {
		t.Fatalf("group 1 = %+v", groups[1])
	}
	if groups[2].Dir != "★★★" || len(groups[2].Threads) != 1 {
		t.Fatalf("group 2 = %+v", groups[2])
	}

	// ★ グループ1つに未読スレと既読スレが入っているケース：
	// 見出しは未読/既読の切り替わりで繰り返さない。
	groups = groupThreadsForDisplay([]store.ThreadRecord{
		mk("★", "u5", 0, 3), // 未読
		mk("★", "u6", 2, 2), // 既読
		mk("☆", "u7", 1, 1), // 既読
	})
	if len(groups) != 2 {
		t.Fatalf("mixed groups = %d, want 2 (%+v)", len(groups), groups)
	}
	if groups[0].Dir != "★" || len(groups[0].Threads) != 2 {
		t.Fatalf("★ group = %+v", groups[0])
	}
	if groups[1].Dir != "☆" || len(groups[1].Threads) != 1 {
		t.Fatalf("☆ group = %+v", groups[1])
	}

	if got := groupThreadsForDisplay(nil); len(got) != 0 {
		t.Fatalf("empty list: groups = %v, want none", got)
	}
}

// サーバー描画の順序は、ページ自身のスクリプトでも維持する必要がある：
// スクリプトの初期ソート状態は正規の "default" 順序
// （星ランク → タイトル、compareThreadsForDisplay のミラー）で、
// ページ読み込み時に単一カラムで並べ直さない — 読み込み時に
// 単一カラムソートを行うと、ユーザーが見る前に
// グルーピングが潰れてしまう。ミラー側に板も未読も導出は不要：
// どちらのキーも正規順序から落とされたため、その
// ヘルパーもスクリプトから消えている必要がある。
func TestAdminPageScriptKeepsServerOrderOnLoad(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	httpReq := httptest.NewRequest(http.MethodGet, "/", nil)
	attachDefaultSession(t, srv, httpReq)
	rec := httptest.NewRecorder()
	srv.handleAdminPage(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	for _, marker := range []string{
		"key: 'default'",
		"function compareDefaultThreadRows",
		"return -dirCmp;",
		"return ra - rb;",
		"return threadSort.direction === 'asc' ? cmp : -cmp;",
		"function compareCodePoints",
		"function dirStarRank",
		"dir-group-header",
	} {
		if !strings.Contains(body, marker) {
			t.Errorf("admin page script is missing default-order marker %q", marker)
		}
	}
	for _, gone := range []string{
		"function threadRowBoardKey",
		"function threadRowHasUnread",
	} {
		if strings.Contains(body, gone) {
			t.Errorf("admin page script still carries dropped-order helper %q", gone)
		}
	}
	if strings.Contains(body, "sortThreadsByHeader(defaultHeader)") {
		t.Errorf("admin page script still re-sorts by a single column on load")
	}
}

// エンドツーエンド：管理画面はお気に入りを正規順序で描画する
// （星ランクグループ → タイトル。未読状態も板もキーではないため、
// 未読の 1006 がタイトルだけで ★ グループの先頭に立ち、
// 既読の 1003 が未読スレの間に来る）。Dir ごとにグループ見出し行は
// 1行だけとする。一方 ListThreads 自体は store の素の順序を
// 返し続ける
// （表示順はこのページだけの関心事である）。
func TestHandleAdminPageListsInDisplayOrder(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	egg := "https://egg.5ch.io/test/read.cgi/"
	greta := "https://greta.5ch.net/test/read.cgi/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: egg + "software/1001/", Title: "Bravo", Read: 5, Now: 5, Count: 5},
			{ID: "2", URL: egg + "software/1002/", Title: "Zulu", Read: 1, Now: 1, Count: 4},
			{ID: "3", URL: egg + "software/1003/", Title: "Alpha", Read: 3, Now: 3, Count: 3},
			{ID: "4", URL: egg + "game/1004/", Title: "Middle", Read: 0, Now: 0, Count: 2},
			{ID: "5", URL: egg + "game/1005/", Title: "First", Read: 2, Now: 2, Count: 2},
			{ID: "6", URL: greta + "software/1006/", Title: "Aardvark", Read: 0, Now: 0, Count: 1},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{
			{Name: "★★★", IDList: "1"},
			{Name: "★", IDList: "2,3,4,6"},
			{Name: "☆", IDList: "5"},
		}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}

	// 表示ソートで store の順序は触らない：スナップショット1件が
	// updated_at を共有しているため、ListThreads は URL 順に
	// フォールバックする — 下の表示順とは明確に異なる。
	stored, err := srv.store.ListThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}
	wantStoreOrder := []string{
		egg + "game/1004/", egg + "game/1005/",
		egg + "software/1001/", egg + "software/1002/", egg + "software/1003/",
		greta + "software/1006/",
	}
	if len(stored) != len(wantStoreOrder) {
		t.Fatalf("stored length = %d, want %d", len(stored), len(wantStoreOrder))
	}
	for i, url := range wantStoreOrder {
		if stored[i].URL != url {
			t.Fatalf("stored[%d] = %s, want %s (store order must stay updated_at DESC, URL)", i, stored[i].URL, url)
		}
	}

	httpReq := httptest.NewRequest(http.MethodGet, "/", nil)
	attachDefaultSession(t, srv, httpReq)
	rec := httptest.NewRecorder()
	srv.handleAdminPage(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	// 描画された全順序：全部未分類 (フォルダ1つ) の中で、★★★ が先
	// （1001）、そのあと ★ グループが純粋なタイトル順 —
	// Aardvark（greta ホスト）、Alpha、Middle（game 板）、Zulu —
	// で、既読と未読のスレが混ざり合い、最後に ☆（1005）となる。
	// 見出しは Dir ごとに1つ。
	wantSequence := []string{
		`<div class="folder-group-header"><span class="folder-name">📁 未分類 (6件)</span></div>`,
		`<div class="dir-group-header">★★★</div>`,
		egg + "software/1001/",
		`<div class="dir-group-header">★</div>`,
		greta + "software/1006/",
		egg + "software/1003/",
		egg + "game/1004/",
		egg + "software/1002/",
		`<div class="dir-group-header">☆</div>`,
		egg + "game/1005/",
	}
	prev := -1
	for _, marker := range wantSequence {
		idx := strings.Index(body[prev+1:], marker)
		if idx < 0 {
			t.Fatalf("body does not contain %q after position %d (want sequence %v)", marker, prev, wantSequence)
		}
		prev = prev + 1 + idx
	}
	if got := strings.Count(body, `class="dir-group-header"`); got != 3 {
		t.Fatalf("group header rows = %d, want 3 (one per Dir)", got)
	}
}

// WishList 19: スレ一覧は生 URL の行を出さない — タイトルと板名だけ。
// 並べ替えのタイブレークに使う URL は行の data-url に残る。
func TestHandleAdminPageHidesRawThreadURL(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	egg := "https://egg.5ch.io/test/read.cgi/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: egg + "software/1001/", Title: "Bravo", Read: 5, Now: 5, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{
			{Name: "★", IDList: "1"},
		}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}

	httpReq := httptest.NewRequest(http.MethodGet, "/", nil)
	attachDefaultSession(t, srv, httpReq)
	rec := httptest.NewRecorder()
	srv.handleAdminPage(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	rawURL := egg + "software/1001/"
	if strings.Contains(body, `<div class="url">`+rawURL+`</div>`) {
		t.Errorf("admin page still shows the raw thread URL line %q", rawURL)
	}
	if !strings.Contains(body, `data-url="`+rawURL+`"`) {
		t.Errorf("admin page should keep the thread URL in data-url for sorting")
	}
	if !strings.Contains(body, "Bravo") {
		t.Errorf("admin page should still list the thread title")
	}
}
