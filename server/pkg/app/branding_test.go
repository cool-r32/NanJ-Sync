package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

// WishList 01: WebUI は「なんJ Sync やで — MonaSync のフォークや」と名乗るんや。
// ページタイトルには新しい名前が入って、メイン画面にはフォークの
// クレジットが載るで。上流プロジェクトへのリンクと、このフォークの
// リポジトリへのリンク付きや。他のソフトがキーにしとる識別子
// （sync API とか User-Agent 文字列とか）は改名では触らへん。
// このテストが見とるのは目に見えるページの方だけやで。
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
		// フォークのクレジットや：上流へのリンクと、このフォークのリポジトリやで。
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
