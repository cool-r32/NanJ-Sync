package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
)

// WishList 01: WebUI は「なんJ Sync やで — MonaSync のフォークや」と名乗る。
// ページタイトルには新しい名前が入り、メイン画面にはフォークの
// クレジットが載る。上流プロジェクトへのリンクと、このフォークの
// リポジトリへのリンク付き。他のソフトがキーにしている識別子
// （sync API や User-Agent 文字列など）は改名では触らない。
// このテストが見ているのは目に見えるページの方だけ。
func TestPagesCarrySync2chServerBranding(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)

	get := func(path string, handler http.HandlerFunc) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, want 200", path, rec.Code)
		}
		return rec.Body.String()
	}

	admin := get("/", srv.handleAdminPage)
	for _, want := range []string{
		"<title>なんJ Sync</title>",
		"<h1>スレ一覧やで</h1>",
		`<header class="app-header">`,
		`<a class="app-header-brand" href="/">なんJ Sync`,
		// フォークのクレジット：上流へのリンクと、このフォークのリポジトリ。
		`href="https://github.com/romtenma/monasync"`,
		`href="https://github.com/cool-r32/NanJ-Sync"`,
		">MonaSync</a> のフォークや",
	} {
		if !strings.Contains(admin, want) {
			t.Errorf("admin page missing %q", want)
		}
	}
	if strings.Contains(admin, "<title>MonaSync") || strings.Contains(admin, "<h1>MonaSync") {
		t.Errorf("admin page still titled MonaSync")
	}

	settings := get("/settings", srv.handleSettingsPage)
	for _, want := range []string{
		"<title>なんJ Sync — 設定やで</title>",
		`<header class="app-header">`,
		`<a class="app-header-brand" href="/">なんJ Sync`,
		`href="https://github.com/romtenma/monasync"`,
		`href="https://github.com/cool-r32/NanJ-Sync"`,
	} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings page missing %q", want)
		}
	}

	boards := get("/boards", srv.handleBoardsPage)
	if !strings.Contains(boards, `<header class="app-header">`) || !strings.Contains(boards, `<a class="app-header-brand" href="/">なんJ Sync`) {
		t.Errorf("boards page missing app header branding")
	}
	if !strings.Contains(boards, "<title>なんJ Sync — 板一覧やで</title>") {
		t.Errorf("boards page title not renamed")
	}

	trash := get("/trash", srv.handleTrashPage)
	if !strings.Contains(trash, `<header class="app-header">`) || !strings.Contains(trash, `<a class="app-header-brand" href="/">なんJ Sync`) {
		t.Errorf("trash page missing app header branding")
	}
	if !strings.Contains(trash, "<title>なんJ Sync — ゴミ箱やで</title>") {
		t.Errorf("trash page title not renamed")
	}

	unread := get("/?unread=1", srv.handleAdminPage)
	if !strings.Contains(unread, `<header class="app-header">`) || !strings.Contains(unread, `<a class="app-header-brand" href="/">なんJ Sync`) {
		t.Errorf("unread page missing app header branding")
	}
	if !strings.Contains(unread, "<title>なんJ Sync — 未読やで</title>") {
		t.Errorf("unread page title not renamed")
	}

	srv.dat = headerTestDat{}
	search := get("/search", srv.handleSearchPage)
	for _, want := range []string{
		"<title>なんJ Sync — 保存ログ検索やで</title>",
		`<header class="app-header">`,
		`<a class="app-header-brand" href="/">なんJ Sync`,
		`href="https://github.com/romtenma/monasync"`,
		`href="https://github.com/cool-r32/NanJ-Sync"`,
	} {
		if !strings.Contains(search, want) {
			t.Errorf("search page missing %q", want)
		}
	}
}

// ヒーローの見出しは顔文字の途中で折れてはいけない。
// 2026-12-19 に実機タブレット（CSS 幅 853px）で
// 「なんJ Sync (´・ω・」と「)」に割れて表示されたため、
// 顔文字を nowrap の span でくるんだ。見出しは 1.65rem で
// 1行に収まる。
//
// 上部ボタン統一での書き換え（§4.2）: 以前は "@media
// (max-width: 960px)" の存在を 2 箇所で確かめていたが、
// §2.6.1 で theme.go の media query (旧 :300-302) を削除した
// （ヒーロー右ブロックが常に左寄せになったため）ので、その
// 期待値は削除に合わせて書き換えた。media query を消しても
// ヒーローの縦積み自体はベース .hero { display: block }
// (theme.go の baseThemeRules) で常に残るため、縦積みと
// 顔文字が割れないことの確認はそちらで確かめる。
// 実ブラウザでの再確認は §5 で行う。
func TestHeroTitleDoesNotBreakKaomoji(t *testing.T) {
	srv := newTabBarTestServer(t)

	list := getAdminBody(t, srv)
	if !strings.Contains(list, `<a class="app-header-brand" href="/">なんJ Sync <span style="white-space: nowrap;">(´・ω・｀)</span></a>`) {
		t.Errorf("app header brand should wrap the kaomoji in a nowrap span")
	}
	if !strings.Contains(list, `<h1>スレ一覧やで</h1>`) {
		t.Errorf("list h1 should be スレ一覧やで")
	}
	// media query は削除済みであること（§2.6.1・§2.6.2）。
	// ステップ1・2 では admin.go 自身の media query が残っていた
	// ため、不在確認はテーマ断片 (themeStyleHTML) に対してに
	// 留めていた。ステップ3で admin.go 側も削除したため、
	// 不在確認を描画ページ全体に戻す（ページ CSS 側の残存も
	// 見逃さないため）。
	// なお "@media (max-width: 960px)" の文字列自体は、カード
	// 並び（§10.10、threadcards.go）が正規に使うようになった
	// ため、文字列の不在では確かめられない。不在確認は
	// ヒーロー規則そのもの（.hero > div:last-child）に絞る
	// （未読側の確認と同じ形）。
	if strings.Contains(list, ".hero > div:last-child") {
		t.Errorf("hero media rule should be removed from the whole page; stacking is always via .hero display:block")
	}
	// ヒーローはベース規則で常に縦積み (display: block) であること。
	if !strings.Contains(list, ".hero") || !strings.Contains(list, "display: block; margin-bottom: 20px;") {
		t.Errorf("hero should always stack via the base .hero display:block rule")
	}
	// 未読表示の見出しは短いため顔文字は無いが、同じヒーローで
	// 縦積みになることを確認する。テーマ断片は未読でも同じため、
	// media query の不在と縦積み規則は断片側で確かめる。
	_, _, unread := doGet(t, srv, "/?unread=1", srv.handleAdminPage)
	// こちらもステップ3でページ全体の確認に戻した（理由は上と同じ）。
	if strings.Contains(unread, ".hero > div:last-child") {
		t.Errorf("unread mode: hero last-child media rule should be removed from the whole page")
	}
	if !strings.Contains(unread, ".hero") || !strings.Contains(unread, "display: block; margin-bottom: 20px;") {
		t.Errorf("unread mode should stack the hero via the base .hero display:block rule")
	}
}

func TestFooterWordingByPublicMode(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	check := func(publicMode bool, want, forbid string) {
		t.Helper()
		srv := New(config.Config{
			User:       "user",
			Password:   "pass",
			DailyLimit: 30,
			PublicMode: publicMode,
		}, st)
		srv.subject = stubSubjectFetcher{threads: []dat.SubjectThread{
			{Key: "100", Title: "viewer thread", Count: 5},
		}}
		srv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
			{URL: "https://menu.example/bbsmenu.html", Categories: []dat.MenuCategory{
				{Name: "テスト", Boards: []dat.MenuBoard{
					{Name: "板", Location: dat.Location{Scheme: "https", Host: "example.com", Board: "board"}},
				}},
			}},
		}}
		seedViewerThread(t, srv)
		pages := []struct {
			name    string
			path    string
			handler http.HandlerFunc
		}{
			{"admin", "/", srv.handleAdminPage},
			{"unread", "/?unread=1", srv.handleAdminPage},
			{"board", "/board?from=" + viewerThreadURL, srv.handleBoardPage},
			{"menu", "/boards/menu", srv.handleMenuPage},
			{"settings", "/settings", srv.handleSettingsPage},
			{"boards", "/boards", srv.handleBoardsPage},
			{"trash", "/trash", srv.handleTrashPage},
			{"history", "/history", srv.handleHistoryPage},
			{"replies", "/replies", srv.handleRepliesPage},
			{"search", "/search", srv.handleSearchPage},
			{"snapshots", "/settings/snapshots", srv.handleSnapshotsPage},
			{"api_password", "/settings/api-password", srv.handleAPIPassword},
			{"users", "/settings/users", srv.handleUsers},
		}
		for _, tc := range pages {
			if tc.name == "search" {
				srv.dat = headerTestDat{}
			}
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			attachDefaultSession(t, srv, req)
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			if tc.name == "search" {
				srv.dat = nil
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("publicMode=%v %s: status = %d, want 200", publicMode, tc.name, rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(body, want) {
				t.Errorf("publicMode=%v %s: missing %q", publicMode, tc.name, want)
			}
			if strings.Contains(body, forbid) {
				t.Errorf("publicMode=%v %s: must not contain %q", publicMode, tc.name, forbid)
			}
			if !strings.Contains(body, `· v`+Version+` · <a href="/about" style="color: var(--accent-strong); font-weight: 700;">このサイトについてやで</a></footer>`) {
				t.Errorf("publicMode=%v %s: missing version footer", publicMode, tc.name)
			}
		}
	}

	check(false, `ソースは <a href="https://github.com/cool-r32/NanJ-Sync"`, `自分で立てるローカル版は`)
	check(true, `自分で立てるローカル版は <a href="https://github.com/cool-r32/NanJ-Sync"`, `ソースは <a href="https://github.com/cool-r32/NanJ-Sync"`)
}

// WishList 67 (バッチ6): MONASYNC_PUBLIC_MODE が有効な場合に限り、
// スレッド追加の導線（板ページ両モード・BBSメニュー・板一覧）に
// machi.to と open2ch が取得できない旨の注意書きを表示し、
// 非公開モードおよび他画面では一切表示しない。既存の公開モード切替
// （フッター文言・ユーザー管理の .env 案内非表示）とも衝突しないことを確認する。
func TestThreadAddPagesDisclaimerByPublicMode(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	const disclaimer = `<div class="sub">このサーバーからは machi.to と open2ch のスレは取れへんで</div>`
	const disclaimerSubstr = "machi.to と open2ch のスレは取れへんで"

	for _, publicMode := range []bool{false, true} {
		srv := New(config.Config{
			User:       "user",
			Password:   "pass",
			DailyLimit: 30,
			PublicMode: publicMode,
			EnvAccounts: []config.EnvAccount{
				{Username: "user", Password: "pass", IsSuperAdmin: true},
			},
		}, st)
		srv.subject = stubSubjectFetcher{threads: []dat.SubjectThread{
			{Key: "100", Title: "viewer thread", Count: 5},
			{Key: "200", Title: "new thread", Count: 12},
		}}
		srv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
			{URL: "https://menu.example/bbsmenu.html", Categories: []dat.MenuCategory{
				{Name: "テスト", Boards: []dat.MenuBoard{
					{Name: "板", Location: dat.Location{Scheme: "https", Host: "example.com", Board: "board"}},
				}},
			}},
		}}
		seedViewerThread(t, srv)

		pages := []struct {
			name         string
			path         string
			handler      http.HandlerFunc
			isThreadAdd  bool
			wantUplift   bool
		}{
			{"board (from)", "/board?from=" + viewerThreadURL, srv.handleBoardPage, true, false},
			{"board (boardurl)", "/board?boardurl=https%3A%2F%2Fexample.com%2Fboard%2F", srv.handleBoardPage, true, false},
			{"menu", "/boards/menu", srv.handleMenuPage, true, false},
			{"boards", "/boards", srv.handleBoardsPage, true, false},
			{"admin", "/", srv.handleAdminPage, false, false},
			{"unread", "/?unread=1", srv.handleAdminPage, false, false},
			{"settings", "/settings", srv.handleSettingsPage, false, false},
			{"trash", "/trash", srv.handleTrashPage, false, false},
			{"history", "/history", srv.handleHistoryPage, false, false},
			{"replies", "/replies", srv.handleRepliesPage, false, false},
			{"search", "/search", srv.handleSearchPage, false, false},
			{"snapshots", "/settings/snapshots", srv.handleSnapshotsPage, false, false},
			{"api_password", "/settings/api-password", srv.handleAPIPassword, false, false},
			{"users", "/settings/users", srv.handleUsers, false, !publicMode},
		}

		for _, tc := range pages {
			if tc.name == "search" {
				srv.dat = headerTestDat{}
			}
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			attachDefaultSession(t, srv, req)
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			if tc.name == "search" {
				srv.dat = nil
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("publicMode=%v %s: status = %d, want 200", publicMode, tc.name, rec.Code)
			}
			body := rec.Body.String()
			wantDisclaimer := publicMode && tc.isThreadAdd
			if wantDisclaimer {
				if !strings.Contains(body, disclaimer) {
					t.Errorf("publicMode=%v %s: missing disclaimer %q", publicMode, tc.name, disclaimer)
				}
			} else if strings.Contains(body, disclaimerSubstr) {
				t.Errorf("publicMode=%v %s: must not contain disclaimer %q", publicMode, tc.name, disclaimerSubstr)
			}
			// 既存の公開モード文言切替と衝突しないこと。
			if publicMode {
				if !strings.Contains(body, `自分で立てるローカル版は <a href="https://github.com/cool-r32/NanJ-Sync"`) {
					t.Errorf("publicMode=true %s: missing public footer wording", tc.name)
				}
			} else {
				if !strings.Contains(body, `ソースは <a href="https://github.com/cool-r32/NanJ-Sync"`) {
					t.Errorf("publicMode=false %s: missing local footer wording", tc.name)
				}
			}
			if tc.name == "users" {
				if got := strings.Contains(body, "UPLIFT_EMAIL_"); got != tc.wantUplift {
					t.Errorf("publicMode=%v users: UPLIFT_EMAIL_ hint = %v, want %v", publicMode, got, tc.wantUplift)
				}
			}
		}
	}
}
