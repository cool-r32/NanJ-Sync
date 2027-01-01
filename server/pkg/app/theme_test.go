package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/post"
)

// WishList 20: テーマ設定は全画面の見た目を一気に切り替える。
// 各ページには、ユーザーごとに1つだけの設定から決まる
// data-theme 属性が <html> に付き、ダーク用の上書きルール断片が
// <head> に入っている。設定フォームから保存すると全ページの
// 描画が変わり、デフォルト（何も保存していない場合）は light。
func TestThemeSettingAppliesToEveryPage(t *testing.T) {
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
	post := func(form url.Values) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		srv.handleSettings(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /settings: status = %d, want 303", rec.Code)
		}
	}

	pages := map[string]http.HandlerFunc{
		"/":          srv.handleAdminPage,
		"/settings":  srv.handleSettingsPage,
		"/boards":    srv.handleBoardsPage,
		"/trash":     srv.handleTrashPage,
		"/?unread=1": srv.handleAdminPage,
	}

	// デフォルト：現在の見た目 (light)。フッターにバージョンも出る。
	for path, handler := range pages {
		body := get(path, handler)
		if !strings.Contains(body, `<html lang="en" data-theme="light">`) && !strings.Contains(body, `<html lang="ja" data-theme="light">`) {
			t.Errorf("GET %s does not carry data-theme=\"light\" by default", path)
		}
	}
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, `· v1.9.0 · <a href="/about"`) {
		t.Errorf("admin page footer does not show the app version")
	}

	// 設定フォーム経由でダークを保存する。
	form := url.Values{
		"deletion_sync_enabled": {""},
		"default_view":          {"normal"},
		"font_size":             {"100"},
		"theme":                 {"dark"},
		"return":                {"settings"},
	}
	post(form)
	for path, handler := range pages {
		body := get(path, handler)
		if !strings.Contains(body, `data-theme="dark"`) {
			t.Errorf("GET %s does not carry data-theme=\"dark\" after saving", path)
		}
		if !strings.Contains(body, "--ink: #ede6da") {
			t.Errorf("GET %s does not carry the dark palette fragment", path)
		}
	}

	// 設定フォームには保存した値が選択済みで出る。
	settings := get("/settings", srv.handleSettingsPage)
	if !strings.Contains(settings, `<option value="dark" selected>ダーク</option>`) {
		t.Errorf("settings form does not mark dark as selected")
	}

	// 未知のフォーム値は light へ正規化されて保存される
	// （store の契約）。生のままは保存されない。
	form.Set("theme", "banana")
	post(form)
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, `data-theme="light"`) {
		t.Errorf("admin page does not fall back to data-theme=\"light\" after an unknown theme value")
	}

	// 自動は端末の設定に合わせる (prefers-color-scheme)。
	form.Set("theme", "auto")
	post(form)
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, `data-theme="auto"`) {
		t.Errorf("admin page does not carry data-theme=\"auto\" after saving")
	}
	if !strings.Contains(themeStyleHTML, "@media (prefers-color-scheme: dark)") {
		t.Errorf("theme fragment does not carry the prefers-color-scheme rule for auto")
	}
	if !strings.Contains(themeStyleHTML, `html[data-theme="auto"]`) {
		t.Errorf("theme fragment does not carry the auto selector")
	}

	// 灰は 4 つ目の選択肢：2005 年の見た目で、色もフォントも
	// 一緒に変わる。自動には含まれない (手動で選ぶテーマ)。
	form.Set("theme", "hai")
	post(form)
	for path, handler := range pages {
		body := get(path, handler)
		if !strings.Contains(body, `data-theme="hai"`) {
			t.Errorf("GET %s does not carry data-theme=\"hai\" after saving", path)
		}
		if !strings.Contains(body, "--accent: #FF9900") {
			t.Errorf("GET %s does not carry the hai palette fragment", path)
		}
	}

	// 設定フォームには灰が選択済みで出る。
	settings = get("/settings", srv.handleSettingsPage)
	if !strings.Contains(settings, `<option value="hai" selected>灰</option>`) {
		t.Errorf("settings form does not mark hai as selected")
	}
	if !strings.Contains(settings, `<option value="light">ライト</option>`) ||
		!strings.Contains(settings, `<option value="dark">ダーク</option>`) ||
		!strings.Contains(settings, `<option value="auto">自動（端末に合わせる）</option>`) {
		t.Errorf("settings form does not carry all four theme choices")
	}
}

// themeStyleHTML は決まったダーク配色を持つ：
// 背景 #1c1815、文字 #ede6da、ボタン #14b8a6、リンク #2dd4bf、
// 警告赤 #fca5a5、未読カード #322c27。
func TestThemeFragmentPalette(t *testing.T) {
	for _, want := range []string{
		"--ink: #ede6da",
		"--muted: #a89d8d",
		"--accent: #14b8a6",
		"--accent-strong: #2dd4bf",
		"#1c1815",
		"#fca5a5",
		"#322c27",
		"color-scheme: dark",
		"--input-bg: #fff",
	} {
		if !strings.Contains(themeStyleHTML, want) {
			t.Errorf("theme fragment does not contain %q", want)
		}
	}
	// ライトの既定 (入力欄の白と下部バーの色) も断片が決める。
	// 下部バーは現在はパネル色そのまま (#fffbf5)。
	if !strings.Contains(themeStyleHTML, "--input-bg: #fff") {
		t.Errorf("theme fragment does not define the light input background")
	}
	if !strings.Contains(themeStyleHTML, "--bar-bg: #fffbf5") {
		t.Errorf("theme fragment does not define the light bar background")
	}
}

// themeStyleHTML は灰の配色も持つ：2005 年の
// 灰テーマの 8 色 (試作で検証済みの値そのまま)。
// ページ #808080、パネル #999999、明るいパネル #C0C0C0、
// アクセント #FF9900、リンク白 #FFFFFF、済み #995522、
// 全既読 #666666、未読 #a3a3a3、入力欄 #888888、Tahoma。
// 構造は全テーマ共通のベースで、色はここで決めるパレット変数
// (--page-bg / --panel / --card-bg 等) で決まる：
// 灰では --accent が #FF9900 なので、見た目は今までと同じ。
// サイズはここでは決めない (サイズ設定の断片が決める)。
func TestThemeFragmentHaiPalette(t *testing.T) {
	for _, want := range []string{
		`html[data-theme="hai"]`,
		"--accent: #FF9900",
		"--ink: #000000",
		"--paper: #999999",
		"--input-bg: #888888",
		"--page-bg: #808080",
		"--panel: #999999",
		"--panel-light: #C0C0C0",
		"--on-accent: #000000",
		"--visited: #995522",
		"--card-bg: #666666",
		"--card-unread-bg: #a3a3a3",
		"--h1-size: 2em",
		`"Tahoma", "MS UI Gothic"`,
		// 構造はベースの規則で、色は変数 (直書きはしない)。
		".thread-card.has-unread { background: var(--card-unread-bg); }",
		".thread-card { background: var(--card-bg);",
		".unread-badge { background: transparent; color: var(--accent);",
		"border-left: 10px solid var(--accent)",
		// 板・メニューの見出しは 2005 年の形：本文色＋オレンジ左罫
		// (h2.menu-src は --ink の黒で正しいため外す)。
		"h2:not(.menu-src)",
	} {
		if !strings.Contains(themeStyleHTML, want) {
			t.Errorf("theme fragment does not contain %q", want)
		}
	}
	// 灰のルート規則に font-size はない：ルートのサイズは
	// サイズ設定の断片だけが決める。灰が 75% を付けていると
	// 詳細度で断片に勝って、サイズ設定が無効になるため。
	// h1 の 2em や見出しの 1rem は em/rem なので、
	// ルートに従って連動するのが正しい。
	if strings.Contains(themeStyleHTML, "font-size: 75%") {
		t.Errorf("theme fragment still forces font-size: 75%%; the size setting must win under hai")
	}
	if idx := strings.Index(themeStyleHTML, `html[data-theme="hai"] {`); idx >= 0 {
		rest := themeStyleHTML[idx:]
		if end := strings.Index(rest, "}\n"); end >= 0 && strings.Contains(rest[:end], "font-size") {
			t.Errorf("hai root rule must not set font-size")
		}
	} else {
		t.Errorf("theme fragment does not contain the hai root rule")
	}
	// 灰は自動には含まれない：auto のメディアクエリの中に
	// hai のセレクタがあると、端末がダークのときに灰が
	// 勝手に適用されてしまうため。
	if idx := strings.Index(themeStyleHTML, "@media (prefers-color-scheme: dark)"); idx >= 0 {
		if strings.Contains(themeStyleHTML[idx:], `html[data-theme="hai"]`) {
			t.Errorf("hai selector must not be inside the prefers-color-scheme block for auto")
		}
	}
}

// フォントファミリーはテーマごとの --font-family 変数で
// 決める：ライト既定 (:root) とダーク/自動は本番の
// スタック、灰は Tahoma。ベースの body 規則と入力欄規則は
// var(--font-family) を使う。サイズはどのテーマのルート規則も
// 決めない — ルートの font-size はサイズ設定の断片だけが決める。
func TestThemeFragmentFontFamily(t *testing.T) {
	const stack = `-apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif`
	for _, want := range []string{
		// ライト既定とダークの --font-family は本番のスタック。
		"--font-family: " + stack,
		// 灰は Tahoma。
		`--font-family: "Tahoma", "MS UI Gothic"`,
		// ベースの body 規則はテーマのフォントを使う。
		"body { margin: 0; min-height: 100vh; padding-bottom: 88px; line-height: 150%; font-family: var(--font-family);",
		// ベースの入力欄規則もテーマのフォントを使う。
		"textarea { font-family: var(--font-family); }",
	} {
		if !strings.Contains(themeStyleHTML, want) {
			t.Errorf("theme fragment does not contain %q", want)
		}
	}
	// どのテーマのルート規則も font-size を書かないこと。
	// 書いていると詳細度でサイズ設定の断片に勝ってしまうため。
	for _, sel := range []string{
		`html[data-theme="light"]`,
		`html[data-theme="dark"]`,
		`html[data-theme="auto"]`,
		`html[data-theme="hai"]`,
	} {
		idx := strings.Index(themeStyleHTML, sel+` {`)
		if idx < 0 {
			continue // ルート規則そのものが無い (ライト) のは問題ない
		}
		rest := themeStyleHTML[idx:]
		if end := strings.Index(rest, "}\n"); end >= 0 && strings.Contains(rest[:end], "font-size") {
			t.Errorf("%s root rule must not set font-size", sel)
		}
	}
}

// ダークの濃色文字はティール塗りのボタンだけ：
// 塗りつぶしでないボタンまで拾う catch-all (button:not(.danger):
// not(.sub)) は、.edit-toggle（「編集やで」/「新着チェックやで」）と
// .delete-button（「消すで」）を濃色 #1c1815 にして、濃い背景の
// 上で 1.10:1 / 1.27:1 になって読めなかった (スクショで確認)。
// 修正後は「編集やで」が #ede6da で 12.97:1、「消すで」が #fca5a5 で
// 7.34:1。
//
// 上部ボタン統一での更新（§4.2）: ダークの列挙規則
// (theme.go 旧 :115) と .save-button の背景・hover (旧 :120-121)
// は削除し、主操作の色はベースの B 規則が --on-accent で
// 全テーマ共通に決めるようになった。そのため壊れる期待値は
// 削除した：
//   - "form.stack button { color: #1c1815"（列挙規則の削除で消える。
//     B 規則は color: var(--on-accent) で #1c1815 のリテラルは残らない）
//   - ".save-button { background: var(--accent); }"（単独規則の削除で
//     消える。B 規則は複数セレクタの規則でこの形にはならない）
//   - ".save-button:hover { background: var(--accent-strong); }"（同上。
//     B の hover は複数セレクタで .save-button:hover 単独ではない）
//
// 壊れない期待値は残す："table.users button:not(.danger):not(.sub)"
// は B 規則のセレクタ一覧に含まれるため残る。冒頭の catch-all
// ガードも残す：B 規則では "table.users button:not(.danger):not(.sub)
// { background: ..." となるため、"{ color" の形にはならず引き続き通る。
func TestThemeDarkButtonContrast(t *testing.T) {
	if strings.Contains(themeStyleHTML, "button:not(.danger):not(.sub) { color") {
		t.Errorf("theme fragment still carries the unscoped button catch-all that made ghost buttons unreadable in dark mode")
	}
	for _, want := range []string{
		// B 規則のセレクタに含まれる期待値（danger -> delete-button 統一済み）。
		"table.users button:not(.delete-button):not(.sub)",
		// 代わりにベースの B 規則（§4.1 TestTopbarRoleStyles と同じ
		// 決め方）を確かめる：主操作はアクセント塗り＋ --on-accent。
		"background: var(--accent); color: var(--on-accent); border: 1px solid var(--accent); border-radius: 0; padding: 10px 18px;",
	} {
		if !strings.Contains(themeStyleHTML, want) {
			t.Errorf("theme fragment does not contain %q", want)
		}
	}
}

// カード式の一覧で増えた白ベタの面も、ダークでは濃色にする必要がある。
// .thread-card と .sort-bar button はそのままだとダークで
// 白っぽい面に薄色文字が乗って読めない (カード約 2.5:1、
// ソートボタン約 1.5:1)。色は試作のダーク配色で決める：
// 全既読カードはページの端色 #1c1815 に沈ませ、未読カードは
// パネルよりほんの少し明るい #322c27。構造は全テーマ共通の
// ベースが決める。ティール塗りの .sort-bar button.active は
// ベースの規則が詳細度で勝つ (button.active は button より
// 詳細度が高い) ため、昔の :not(.active) の回避策は不要
// になった。
func TestThemeDarkThreadCards(t *testing.T) {
	for _, want := range []string{
		"--card-bg: #1c1815",
		"--card-unread-bg: #322c27",
		".thread-card { background: var(--card-bg);",
		".thread-card.has-unread { background: var(--card-unread-bg); }",
		"padding: 6px 14px; background: var(--input-bg); color: var(--ink);",
		`.sort-bar button.active { background: var(--accent);`,
		`.sort-bar button.active, `,
	} {
		if !strings.Contains(themeStyleHTML, want) {
			t.Errorf("theme fragment does not contain %q", want)
		}
	}
	if strings.Contains(themeStyleHTML, ".sort-bar button:not(.active)") {
		t.Errorf("the :not(.active) workaround is gone; the shared base rule and the active rule's higher specificity handle it")
	}
}

func probeWantTheme(t *testing.T, name string, code int, body string) {
	t.Helper()
	if code != http.StatusOK && code != http.StatusBadGateway && code != http.StatusServiceUnavailable {
		t.Errorf("%s: status = %d", name, code)
	}
	if !strings.Contains(body, `data-theme="dark"`) {
		t.Errorf("%s: missing data-theme=\"dark\"", name)
	}
}

// テーマ属性は全ページに届く必要がある。
// TestThemeSettingAppliesToEveryPage が描画しないページも含める：
// 板（両モード）、板エラー、メニュー、スレ表示、スレエラー、
// 書き込みフォーム、書き込み確認、書き込み結果、およびユーザー管理、
// 新規スレ立てフォーム、スレ立て確認。
func TestThemeOnRemainingPages(t *testing.T) {
	ctx := context.Background()

	bsrv := newBoardTestServer(t)
	if err := bsrv.store.SetTheme(ctx, "user", "dark"); err != nil {
		t.Fatal(err)
	}
	code, body := probeGet(t, bsrv, bsrv.handleBoardPage, "/board?from="+url.QueryEscape(viewerThreadURL))
	probeWantTheme(t, "board page (from)", code, body)
	code, body = probeGet(t, bsrv, bsrv.handleBoardPage, "/board?boardurl="+url.QueryEscape("https://example.com/board/"))
	probeWantTheme(t, "board page (menu mode)", code, body)

	esrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, bsrv.store)
	esrv.subject = stubSubjectFetcher{err: errors.New("boom")}
	code, body = probeGet(t, esrv, esrv.handleBoardPage, "/board?from="+url.QueryEscape(viewerThreadURL))
	probeWantTheme(t, "board error page", code, body)

	msrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, bsrv.store)
	msrv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
		{URL: "https://menu.example/bbsmenu.html", Categories: []dat.MenuCategory{
			{Name: "テスト", Boards: []dat.MenuBoard{{Name: "板", Location: dat.Location{Scheme: "https", Host: "example.com", Board: "board"}}}},
		}},
	}}
	code, body = probeGet(t, msrv, msrv.handleMenuPage, "/boards/menu")
	probeWantTheme(t, "menu page", code, body)

	vsrv := newFilterTestServer(t)
	if err := vsrv.store.SetTheme(ctx, "user", "dark"); err != nil {
		t.Fatal(err)
	}
	code, body = probeGet(t, vsrv, vsrv.handleThreadView, "/thread?url="+url.QueryEscape(viewerThreadURL))
	probeWantTheme(t, "thread view", code, body)

	vsrv.dat = stubDatFetcher{err: errors.New("boom")}
	code, body = probeGet(t, vsrv, vsrv.handleThreadView, "/thread?url="+url.QueryEscape(viewerThreadURL))
	probeWantTheme(t, "thread error page", code, body)

	// 履歴ページ (WishList 18) もダークで描画できること。20 の
	// レビューで見つかった「5ページの総ざらい漏れ」と同じ轍は
	// 踏まない (新しいページはここへ足す決まり)。
	hsrv := newTabBarTestServer(t)
	if err := hsrv.store.SetTheme(ctx, "user", "dark"); err != nil {
		t.Fatal(err)
	}
	code, body = probeGet(t, hsrv, hsrv.handleHistoryPage, "/history")
	probeWantTheme(t, "history page (read)", code, body)
	code, body = probeGet(t, hsrv, hsrv.handleHistoryPage, "/history?kind=post")
	probeWantTheme(t, "history page (post)", code, body)
	code, body = probeGet(t, hsrv, hsrv.handleRepliesPage, "/replies")
	probeWantTheme(t, "replies page", code, body)
	code, body = probeGet(t, hsrv, hsrv.handleRepliesPage, "/replies?all=1")
	probeWantTheme(t, "replies page (all)", code, body)
	code, body = probeGet(t, hsrv, hsrv.handleSearchPage, "/search")
	probeWantTheme(t, "search page (unavailable)", code, body)
	hsrv.dat = headerTestDat{}
	code, body = probeGet(t, hsrv, hsrv.handleSearchPage, "/search")
	probeWantTheme(t, "search page", code, body)
	hsrv.dat = nil
	code, body = probeGet(t, hsrv, hsrv.handleSnapshotsPage, "/settings/snapshots")
	probeWantTheme(t, "snapshots page", code, body)
	code, body = probeGet(t, hsrv, hsrv.handleAPIPassword, "/settings/api-password")
	probeWantTheme(t, "api password page", code, body)
	code, body = probeGet(t, hsrv, hsrv.handleHelpPage, "/help")
	probeWantTheme(t, "help page", code, body)

	poster := &stubPoster{postResult: &post.Result{
		Kind:      post.KindConfirmation,
		ThreadURL: postableThreadURL,
		Message:   "confirm",
		Confirmation: &post.Confirmation{
			BodyHTML:    "confirm",
			Token:       "tok",
			SubmitLabel: "書き込むで",
		},
	}}
	psrv, _ := newPostingServer(t, poster)
	if err := psrv.store.SetTheme(ctx, "user", "dark"); err != nil {
		t.Fatal(err)
	}
	code, body = probeGet(t, psrv, psrv.handlePostForm, "/threads/post?url="+url.QueryEscape(postableThreadURL))
	probeWantTheme(t, "post form", code, body)

	form := url.Values{"name": {""}, "mail": {""}, "message": {"hello"}}
	req := httptest.NewRequest(http.MethodPost, "/threads/post?url="+url.QueryEscape(postableThreadURL), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, psrv, req)
	rec := httptest.NewRecorder()
	psrv.handlePostSubmit(rec, req)
	probeWantTheme(t, "post confirm", rec.Code, rec.Body.String())

	// 新規スレ立てフォームとスレ立て確認 (WishList 16) もダークで
	// 描画できること。
	poster.createResult = &post.Result{
		Kind:      post.KindConfirmation,
		ThreadURL: "https://example.com/board/",
		Message:   "confirm",
		Confirmation: &post.Confirmation{
			BodyHTML:    "confirm",
			Token:       "tok-1",
			SubmitLabel: "スレを立てるで",
		},
	}
	code, body = probeGet(t, psrv, psrv.handleNewThreadForm, "/threads/new?board="+url.QueryEscape("https://example.com/board/"))
	probeWantTheme(t, "new thread form", code, body)

	nform := url.Values{"board": {"https://example.com/board/"}, "subject": {"タイトル"}, "name": {""}, "mail": {""}, "message": {"hello"}}
	nreq := httptest.NewRequest(http.MethodPost, "/threads/new", strings.NewReader(nform.Encode()))
	nreq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, psrv, nreq)
	nrec := httptest.NewRecorder()
	psrv.handleNewThreadSubmit(nrec, nreq)
	probeWantTheme(t, "new thread confirm", nrec.Code, nrec.Body.String())

	nsrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, psrv.store)
	seedPostingThread(t, nsrv)
	code, body = probeGet(t, nsrv, nsrv.handlePostForm, "/threads/post?url="+url.QueryEscape(postableThreadURL))
	probeWantTheme(t, "post result (unavailable)", code, body)

	usrv := multiUserServer(t)
	if err := usrv.store.SetTheme(ctx, "user", "dark"); err != nil {
		t.Fatal(err)
	}
	ureq := usersAuthedRequest(t, usrv, http.MethodGet, "/settings/users", "user", "pass", nil)
	urec := httptest.NewRecorder()
	usrv.handleUsers(urec, ureq)
	probeWantTheme(t, "users page", urec.Code, urec.Body.String())

	// 設定画面フッターのバージョン表示。
	_, sbody := probeGet(t, bsrv, bsrv.handleSettingsPage, "/settings")
	if !strings.Contains(sbody, `· v1.9.0 · <a href="/about"`) {
		t.Errorf("settings page footer does not show the app version")
	}

	// 保存メッセージにテーマ名が入る。
	sform := url.Values{
		"deletion_sync_enabled": {""},
		"default_view":          {"normal"},
		"font_size":             {"100"},
		"theme":                 {"dark"},
		"return":                {"settings"},
	}
	preq := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(sform.Encode()))
	preq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, bsrv, preq)
	prec := httptest.NewRecorder()
	bsrv.handleSettings(prec, preq)
	if prec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings: status = %d, want 303", prec.Code)
	}
	loc, _ := url.QueryUnescape(prec.Header().Get("Location"))
	if !strings.Contains(loc, "テーマは ダーク") {
		t.Errorf("save redirect does not mention the theme label: %q", loc)
	}
}

// 設定画面は「自動」のときに実効テーマを出す (M1 案 A)。
// select の現在値と matchMedia の change の両方に追従する。
func TestSettingsPageShowsEffectiveTheme(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)

	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleSettingsPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings: status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="theme-select"`,
		`id="effective-theme"`,
		`matchMedia('(prefers-color-scheme: dark)')`,
		"いまはダークで表示しとるで",
		"いまはライトで表示しとるで",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("settings page should contain %q", want)
		}
	}
}

// GET /settings/theme は保存値 (auto 含む) をそのまま返す (M1 案 B-1)。
// 認証必須で、フォントサイズも一緒に返す。
func TestSettingsThemeEndpoint(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)
	ctx := context.Background()
	if err := st.SetTheme(ctx, "user", "auto"); err != nil {
		t.Fatalf("SetTheme: %v", err)
	}
	if err := st.SetFontSizePercent(ctx, "user", 75); err != nil {
		t.Fatalf("SetFontSizePercent: %v", err)
	}

	// 認証なしは 401。
	unauth := httptest.NewRequest(http.MethodGet, "/settings/theme", nil)
	unauthRec := httptest.NewRecorder()
	srv.handleSettingsTheme(unauthRec, unauth)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /settings/theme without auth: status = %d, want 401", unauthRec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/settings/theme", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleSettingsTheme(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings/theme: status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var decoded map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode theme JSON: %v", err)
	}
	if decoded["theme"] != "auto" {
		t.Fatalf("theme = %v, want auto (saved value, not resolved)", decoded["theme"])
	}
	if decoded["font_size_percent"] != float64(75) {
		t.Fatalf("font_size_percent = %v, want 75", decoded["font_size_percent"])
	}

	// POST は 405。
	post := httptest.NewRequest(http.MethodPost, "/settings/theme", nil)
	attachDefaultSession(t, srv, post)
	postRec := httptest.NewRecorder()
	srv.handleSettingsTheme(postRec, post)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /settings/theme: status = %d, want 405", postRec.Code)
	}
}

// スレ画面は bfcache 復元時にテーマを描き直すスクリプトを持つ
// (M1 案 B-1)。{{if .Tree}} の外・無条件のため、通常表示でも効く。
func TestThreadViewHasThemeRepaintOnPageshow(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv)

	// 通常表示のスレ画面。
	req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape("https://example.com/test/read.cgi/board/200/"), nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /thread: status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`fetch('/settings/theme'`,
		`event.persisted`,
		`font-scale-style`,
		`setAttribute('data-theme'`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("thread view (normal) should contain %q", want)
		}
	}
}
