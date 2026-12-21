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

// seedTabBarThreads はお気に入り5件を保存するで。Dir グループ2つと
// 板3つ（板名1つが2ホストにまたがるやつ）にまたがってな。おまけに
// 導出できる板があらへん URL のスレが1つあるんや：
//
//	★  software@example.com  Alpha（既読や）, Beta（未読 3や）
//	★  (板あらへん)            Epsilon（未読 7や）
//	★★ game@example.com      Gamma（未読 2や）
//	★★ software@other host   Delta（既読や）
//
// 未読の合計 = 3 + 7 + 2 = 12 や。
func seedTabBarThreads(t *testing.T, srv *Server) {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://example.com/test/read.cgi/software/100/", Title: "Alpha thread", Read: 5, Now: 5, Count: 5},
			{ID: "2", URL: "https://example.com/test/read.cgi/software/200/", Title: "Beta thread", Read: 1, Now: 1, Count: 4},
			{ID: "3", URL: "https://example.com/test/read.cgi/game/300/", Title: "Gamma thread", Read: 0, Now: 0, Count: 2},
			{ID: "4", URL: "https://other.example.net/test/read.cgi/software/400/", Title: "Delta thread", Read: 3, Now: 3, Count: 3},
			{ID: "5", URL: "https://example.com/no-board-here", Title: "Epsilon thread", Read: 0, Now: 0, Count: 7},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{
			{Name: "★", IDList: "1,2,5"},
			{Name: "★★", IDList: "3,4"},
		}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
}

func newTabBarTestServer(t *testing.T) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	seedTabBarThreads(t, srv)
	return srv
}

func doGet(t *testing.T, srv *Server, path string, handler func(http.ResponseWriter, *http.Request)) (int, http.Header, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec.Code, rec.Header(), rec.Body.String()
}

func TestTotalUnread(t *testing.T) {
	threads := []store.ThreadRecord{
		{Read: 5, Count: 5},
		{Read: 1, Count: 4},
		{Read: 9, Count: 2}, // Count < Read は 0 を返すで。負にはならへんのや
		{Read: 0, Count: 7},
	}
	if got := totalUnread(threads); got != 10 {
		t.Fatalf("totalUnread = %d, want 10", got)
	}
	if got := totalUnread(nil); got != 0 {
		t.Fatalf("totalUnread(nil) = %d, want 0", got)
	}
}

func TestTabBarHTMLMarksActiveAndCounts(t *testing.T) {
	html := string(tabBarHTML(tabUnread, 646))
	for _, want := range []string{
		`<a href="/">スレやん</a>`,
		`<a href="/?unread=1" class="active" aria-current="page">未読やん<span class="tab-count" data-total-unread="646">646</span></a>`,
		`<a href="/boards">板やん</a>`,
		`<a href="/trash">ゴミ箱やん</a>`,
		`<a href="/history">履歴やん</a>`,
		`<a href="/settings">設定やん</a>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("tab bar missing %q in %s", want, html)
		}
	}
}

// トップレベルの全画面は、自分のタブをアクティブにしてバーを描くで。
// 未読レスの合計は一緒や。
func TestTabBarOnTopLevelPages(t *testing.T) {
	srv := newTabBarTestServer(t)

	pages := []struct {
		name    string
		path    string
		handler func(http.ResponseWriter, *http.Request)
		active  string
	}{
		{"threads", "/", srv.handleAdminPage, `<a href="/" class="active" aria-current="page">スレやん</a>`},
		{"unread", "/?unread=1", srv.handleAdminPage, `<a href="/?unread=1" class="active" aria-current="page">未読`},
		{"boards", "/boards", srv.handleBoardsPage, `<a href="/boards" class="active" aria-current="page">板やん</a>`},
		{"trash", "/trash", srv.handleTrashPage, `<a href="/trash" class="active" aria-current="page">ゴミ箱やん</a>`},
		{"history", "/history", srv.handleHistoryPage, `<a href="/history" class="active" aria-current="page">履歴やん</a>`},
		{"settings", "/settings", srv.handleSettings, `<a href="/settings" class="active" aria-current="page">設定やん</a>`},
	}
	for _, page := range pages {
		code, _, body := doGet(t, srv, page.path, page.handler)
		if code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", page.name, code)
		}
		if !strings.Contains(body, `<nav class="tabbar">`) {
			t.Fatalf("%s: page should render the tab bar", page.name)
		}
		if !strings.Contains(body, page.active) {
			t.Fatalf("%s: its own tab should be active (%q)", page.name, page.active)
		}
		if !strings.Contains(body, `<span class="tab-count" data-total-unread="12">12</span>`) {
			t.Fatalf("%s: tab bar should show the total unread count 12", page.name)
		}
	}
}

// タブのラベルは狭い画面で折り返すことや。6 タブになって
// 「ゴミ箱やん」が 320〜390px 幅の画面に1行で収まらへんから、
// nowrap やと隣のタブへはみ出して文字が重なるんや
// (WishList 18 のセルフレビューで発覚)。折り返し可なら
// バーが少し高くなるだけで済むで
func TestTabBarLabelsWrapOnNarrowScreens(t *testing.T) {
	rule := tabBarCSS[strings.Index(tabBarCSS, "nav.tabbar a {"):]
	rule = rule[:strings.Index(rule, "}")]
	if strings.Contains(rule, "white-space: nowrap") {
		t.Errorf("tab bar labels must be allowed to wrap (6 tabs overflow on narrow phones with nowrap)")
	}
}

// スレページはフローティングバーを保持して、タブバーは
// 増えへんのや。
func TestThreadPageHasNoTabBar(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv)

	body := openThread(t, srv, neighborThreadB)
	if strings.Contains(body, `class="tabbar"`) {
		t.Fatal("thread page should not render the tab bar")
	}
	if !strings.Contains(body, `<nav class="floatbar">`) {
		t.Fatal("thread page should keep its floating bar")
	}
}

// 未読ページは未読レスのあるスレだけを、正規の表示順
// （Dir グループ、次にタイトル）でグループ見出し付きで並べるで。
// 全リストと同じく no-store で配信されるんや。
func TestHandleUnreadPage(t *testing.T) {
	srv := newTabBarTestServer(t)

	code, header, body := doGet(t, srv, "/?unread=1", srv.handleAdminPage)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}

	for _, gone := range []string{"Alpha thread", "Delta thread"} {
		if strings.Contains(body, gone) {
			t.Fatalf("unread page should not list the fully read %q", gone)
		}
	}

	// ★ グループが先（タイトルで Beta が Epsilon より前）で、そのあと ★★ や。
	// 全部未分類やからフォルダ見出しは1つだけや。
	markers := []string{
		`<div class="folder-group-header"><span class="folder-name">📁 未分類 (3件)</span></div>`,
		`<div class="dir-group-header">★</div>`,
		"Beta thread",
		"Epsilon thread",
		`<div class="dir-group-header">★★</div>`,
		"Gamma thread",
	}
	pos := -1
	for _, marker := range markers {
		next := strings.Index(body[pos+1:], marker)
		if next < 0 {
			t.Fatalf("unread page missing %q (in order)", marker)
		}
		pos += next + 1
	}
	if !strings.Contains(body, "未読は合計 12 件やで") {
		t.Fatal("unread page should state the total unread count")
	}
}

func TestAggregateBoards(t *testing.T) {
	threads := []store.ThreadRecord{
		{URL: "https://example.com/test/read.cgi/software/100/", Title: "A", Read: 5, Count: 5},
		{URL: "https://example.com/test/read.cgi/software/200/", Title: "B", Read: 1, Count: 4},
		{URL: "https://example.com/test/read.cgi/game/300/", Title: "C", Read: 0, Count: 2},
		{URL: "https://other.example.net/test/read.cgi/software/400/", Title: "D", Read: 3, Count: 3},
		{URL: "https://example.com/no-board-here", Title: "E", Read: 0, Count: 7},
	}
	boards := aggregateBoards(threads)
	if len(boards) != 3 {
		t.Fatalf("boards = %d, want 3 (the board-less thread is skipped): %+v", len(boards), boards)
	}
	// 板名でソートして、次にホストやで。
	if boards[0].Board != "game" || boards[0].Host != "example.com" || boards[0].Threads != 1 || boards[0].Unread != 2 {
		t.Fatalf("boards[0] = %+v, want the game board with 1 thread / 2 unread", boards[0])
	}
	if boards[1].Board != "software" || boards[1].Host != "example.com" || boards[1].Threads != 2 || boards[1].Unread != 3 {
		t.Fatalf("boards[1] = %+v, want software@example.com aggregated to 2 threads / 3 unread", boards[1])
	}
	if boards[1].From != "https://example.com/test/read.cgi/software/100/" {
		t.Fatalf("boards[1].From = %q, want the first thread of the board", boards[1].From)
	}
	if boards[2].Board != "software" || boards[2].Host != "other.example.net" || boards[2].Threads != 1 || boards[2].Unread != 0 {
		t.Fatalf("boards[2] = %+v, want the same board name on the other host kept separate", boards[2])
	}
}

func TestHandleBoardsPage(t *testing.T) {
	srv := newTabBarTestServer(t)

	code, header, body := doGet(t, srv, "/boards", srv.handleBoardsPage)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	for _, want := range []string{
		">game</a>",
		">software</a>",
		"/board?from=https%3A%2F%2Fexample.com%2Ftest%2Fread.cgi%2Fsoftware%2F100%2F",
		"/board?from=https%3A%2F%2Fother.example.net%2Ftest%2Fread.cgi%2Fsoftware%2F400%2F",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("boards page missing %q", want)
		}
	}
	if strings.Contains(body, "Epsilon") {
		t.Fatal("boards page should not mention the board-less thread")
	}
}

// 設定やんの画面は設定フォームを描くで。そこから post された保存は
// そこへリダイレクトで戻るんや。return フィールドなしで post された
// 保存は、元のリストへのリダイレクトのままやで。
func TestHandleSettingsPageAndReturn(t *testing.T) {
	srv := newTabBarTestServer(t)

	code, _, body := doGet(t, srv, "/settings", srv.handleSettings)
	if code != http.StatusOK {
		t.Fatalf("GET /settings: status = %d, want 200", code)
	}
	for _, want := range []string{
		`name="deletion_sync_enabled"`,
		`name="default_view" value="normal" checked`,
		`name="return" value="settings"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("settings page missing %q", want)
		}
	}

	post := func(form string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleSettings(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /settings (%s): status = %d, want 303", form, rec.Code)
		}
		return rec.Header().Get("Location")
	}
	if loc := post("default_view=tree&return=settings"); !strings.HasPrefix(loc, "/settings?message=") {
		t.Fatalf("save from the settings screen should redirect to /settings, got %q", loc)
	}
	if loc := post("default_view=normal"); !strings.HasPrefix(loc, "/?message=") {
		t.Fatalf("save without the return field should redirect to /, got %q", loc)
	}
}

// お気に入りリストには設定フォームはもう埋め込まれとらへん：
// フォームは設定やんの画面だけに住んどる。せやからリストには
// そのフィールドは一切描かれたらあかんのや（タブバーの「設定やん」のリンクが
// そこへの道やで）。
func TestAdminPageHasNoSettingsForm(t *testing.T) {
	srv := newTabBarTestServer(t)

	_, _, body := doGet(t, srv, "/", srv.handleAdminPage)
	for _, unwanted := range []string{
		`action="/settings"`,
		`name="deletion_sync_enabled"`,
		`name="default_view"`,
		"削除同期やで",
	} {
		if strings.Contains(body, unwanted) {
			t.Fatalf("admin page should not contain the settings form fragment %q", unwanted)
		}
	}
}

// タブバーの全画面は no-store で配信されるで。せやから back/forward の
// 復元で再リクエストされて、バーの未読合計（それと設定やんの画面では
// 保存値）は今のものになるんや。リスト系ページは自分のテストで
// リスト系ページは自分のテストで主張済みや。ここで見るのは
// ゴミ箱やんと設定やんの画面やで。
func TestTabBarTrashAndSettingsServedNoStore(t *testing.T) {
	srv := newTabBarTestServer(t)

	for _, page := range []struct {
		name    string
		path    string
		handler func(http.ResponseWriter, *http.Request)
	}{
		{"trash", "/trash", srv.handleTrashPage},
		{"settings", "/settings", srv.handleSettings},
	} {
		_, header, _ := doGet(t, srv, page.path, page.handler)
		if got := header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s: Cache-Control = %q, want no-store", page.name, got)
		}
	}
}

// お気に入りリストのページ内編集と削除フローは、タブバーの
// サーバー描画の合計を、その行の差分で調整するんや。せやからバーが
// 次のページ読み込みまで行と食い違うことはあらへんのや。
func TestAdminPageScriptAdjustsTabUnreadTotal(t *testing.T) {
	srv := newTabBarTestServer(t)

	_, _, body := doGet(t, srv, "/", srv.handleAdminPage)
	for _, want := range []string{
		"function adjustTabUnreadTotal(delta)",
		"adjustTabUnreadTotal(-removedUnread)",
		"adjustTabUnreadTotal(unread - prevUnread)",
		"nav.tabbar .tab-count",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("admin page script missing %q (tab total would go stale after in-page edit/delete)", want)
		}
	}
}

// 板ページは「板やん」タブがアクティブでバーを描くで。未読合計は
// 保存済みお気に入りの分や。
func TestHandleBoardPageTabBar(t *testing.T) {
	srv := newBoardTestServer(t) // お気に入り1件や：既読 2 / 5 → 未読 3 や

	req := httptest.NewRequest(http.MethodGet, "/board?from="+url.QueryEscape(viewerThreadURL), nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<a href="/boards" class="active" aria-current="page">板やん</a>`) {
		t.Fatal("board page should render the tab bar with 板 active")
	}
	if !strings.Contains(body, `<span class="tab-count" data-total-unread="3">3</span>`) {
		t.Fatal("board page tab bar should show the total unread count 3")
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

// WishList 19: 未読一覧も生 URL の行を出さへん — タイトルと板名だけや。
func TestHandleUnreadPageHidesRawThreadURL(t *testing.T) {
	srv := newTabBarTestServer(t)

	code, _, body := doGet(t, srv, "/?unread=1", srv.handleAdminPage)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	for _, url := range []string{
		"https://example.com/test/read.cgi/software/200/",
		"https://example.com/test/read.cgi/game/300/",
	} {
		if strings.Contains(body, `<div class="url">`+url+`</div>`) {
			t.Errorf("unread page still shows the raw thread URL line %q", url)
		}
	}
	if !strings.Contains(body, "Beta thread") {
		t.Errorf("unread page should still list the thread title")
	}
}
