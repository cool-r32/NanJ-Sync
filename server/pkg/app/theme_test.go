package app

import (
	"context"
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

// WishList 20: テーマ設定は全画面の見た目を一気に切り替えるんや。
// 各ページには、ユーザーごとに1つだけの設定から決まる
// data-theme 属性が <html> に付き、ダーク用の上書きルール断片が
// <head> に入っとる。設定フォームから保存したら全ページの
// 描画が変わるし、デフォルト（何も保存しとらん場合）は light やで。
func TestThemeSettingAppliesToEveryPage(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)

	get := func(path string, handler http.HandlerFunc) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", basicAuth("user", "pass"))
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
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleSettings(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /settings: status = %d, want 303", rec.Code)
		}
	}

	pages := map[string]http.HandlerFunc{
		"/":         srv.handleAdminPage,
		"/settings": srv.handleSettingsPage,
		"/boards":   srv.handleBoardsPage,
		"/trash":    srv.handleTrashPage,
		"/unread":   srv.handleUnreadPage,
	}

	// デフォルトや：今の見た目 (light) やで。フッターにバージョンも出る。
	for path, handler := range pages {
		body := get(path, handler)
		if !strings.Contains(body, `<html lang="en" data-theme="light">`) && !strings.Contains(body, `<html lang="ja" data-theme="light">`) {
			t.Errorf("GET %s does not carry data-theme=\"light\" by default", path)
		}
	}
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, "· v1.1.0</footer>") {
		t.Errorf("admin page footer does not show the app version")
	}

	// 設定フォーム経由でダークを保存するで。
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

	// 設定フォームには保存した値が選択済みで出るんや。
	settings := get("/settings", srv.handleSettingsPage)
	if !strings.Contains(settings, `<option value="dark" selected>ダーク</option>`) {
		t.Errorf("settings form does not mark dark as selected")
	}

	// 知らんフォーム値は light へ正規化されて保存されるで
	// （それが store の契約や）。生のままは保存されへん。
	form.Set("theme", "banana")
	post(form)
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, `data-theme="light"`) {
		t.Errorf("admin page does not fall back to data-theme=\"light\" after an unknown theme value")
	}

	// 自動は端末の設定に合わせる (prefers-color-scheme) で。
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
}

// themeStyleHTML は決まったダーク配色を持つとるはずや：
// 背景 #1c1815、文字 #ede6da、ボタン #14b8a6、リンク #2dd4bf、
// 警告赤 #fca5a5、未読ハイライト rgba(45, 212, 191, 0.08) やで。
func TestThemeFragmentPalette(t *testing.T) {
	for _, want := range []string{
		"--ink: #ede6da",
		"--muted: #a89d8d",
		"--accent: #14b8a6",
		"--accent-strong: #2dd4bf",
		"#1c1815",
		"#fca5a5",
		"rgba(45, 212, 191, 0.08)",
		"color-scheme: dark",
		"--input-bg: #fff",
	} {
		if !strings.Contains(themeStyleHTML, want) {
			t.Errorf("theme fragment does not contain %q", want)
		}
	}
	// ライトの既定 (入力欄の白と下部バーの色) も断片が決めとるんや。
	if !strings.Contains(themeStyleHTML, "--input-bg: #fff") {
		t.Errorf("theme fragment does not define the light input background")
	}
	if !strings.Contains(themeStyleHTML, "--bar-bg: rgba(251, 246, 238, 0.97)") {
		t.Errorf("theme fragment does not define the light bar background")
	}
}

// ダークの濃色文字はティール塗りのボタンだけや：
// 塗りつぶしやないボタンまで拾う catch-all (button:not(.danger):
// not(.sub)) は、.edit-toggle (編集やで/新着チェックやで) と
// .delete-button (消すで) を濃色 #1c1815 にして、濃い背景の
// 上で 1.10:1 / 1.27:1 になって読めへんかった (スクショで確認)。
// 直したら編集やでは #ede6da で 12.97:1、消すでは #fca5a5 で
// 7.34:1 や。ユーザー管理ページのボタンはページ CSS が
// button 全体をティール塗りにしとるから、table.users /
// form.stack で絞って残すで。
func TestThemeDarkButtonContrast(t *testing.T) {
	if strings.Contains(themeStyleHTML, "button:not(.danger):not(.sub) { color") {
		t.Errorf("theme fragment still carries the unscoped button catch-all that made ghost buttons unreadable in dark mode")
	}
	for _, want := range []string{
		"table.users button:not(.danger):not(.sub)",
		"form.stack button { color: #1c1815",
		".save-button { background: var(--accent); }",
		".save-button:hover { background: var(--accent-strong); }",
	} {
		if !strings.Contains(themeStyleHTML, want) {
			t.Errorf("theme fragment does not contain %q", want)
		}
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

// テーマ属性は全ページに届かなあかんのや。
// TestThemeSettingAppliesToEveryPage が描かへんページも含めてな：
// 板（両モード）、板エラー、メニュー、スレ表示、スレエラー、
// 書き込みフォーム、書き込み確認、書き込み結果、それとユーザー管理、
// 新規スレ立てフォーム、スレ立て確認や。
func TestThemeOnRemainingPages(t *testing.T) {
	ctx := context.Background()

	bsrv := newBoardTestServer(t)
	if err := bsrv.store.SetTheme(ctx, "user", "dark"); err != nil {
		t.Fatal(err)
	}
	code, body := probeGet(t, bsrv.handleBoardPage, "/board?from="+url.QueryEscape(viewerThreadURL))
	probeWantTheme(t, "board page (from)", code, body)
	code, body = probeGet(t, bsrv.handleBoardPage, "/board?boardurl="+url.QueryEscape("https://example.com/board/"))
	probeWantTheme(t, "board page (menu mode)", code, body)

	esrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, bsrv.store)
	esrv.subject = stubSubjectFetcher{err: errors.New("boom")}
	code, body = probeGet(t, esrv.handleBoardPage, "/board?from="+url.QueryEscape(viewerThreadURL))
	probeWantTheme(t, "board error page", code, body)

	msrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, bsrv.store)
	msrv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
		{URL: "https://menu.example/bbsmenu.html", Categories: []dat.MenuCategory{
			{Name: "テスト", Boards: []dat.MenuBoard{{Name: "板", Location: dat.Location{Scheme: "https", Host: "example.com", Board: "board"}}}},
		}},
	}}
	code, body = probeGet(t, msrv.handleMenuPage, "/boards/menu")
	probeWantTheme(t, "menu page", code, body)

	vsrv := newFilterTestServer(t)
	if err := vsrv.store.SetTheme(ctx, "user", "dark"); err != nil {
		t.Fatal(err)
	}
	code, body = probeGet(t, vsrv.handleThreadView, "/thread?url="+url.QueryEscape(viewerThreadURL))
	probeWantTheme(t, "thread view", code, body)

	vsrv.dat = stubDatFetcher{err: errors.New("boom")}
	code, body = probeGet(t, vsrv.handleThreadView, "/thread?url="+url.QueryEscape(viewerThreadURL))
	probeWantTheme(t, "thread error page", code, body)

	// 履歴ページ (WishList 18) もダークで描けることや。20 の
	// レビューで見つかった「5ページの総ざらい漏れ」と同じ轍は
	// 踏まへん (新しいページはここへ足す決まりや)
	hsrv := newTabBarTestServer(t)
	if err := hsrv.store.SetTheme(ctx, "user", "dark"); err != nil {
		t.Fatal(err)
	}
	code, body = probeGet(t, hsrv.handleHistoryPage, "/history")
	probeWantTheme(t, "history page (read)", code, body)
	code, body = probeGet(t, hsrv.handleHistoryPage, "/history?kind=post")
	probeWantTheme(t, "history page (post)", code, body)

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
	code, body = probeGet(t, psrv.handlePostForm, "/threads/post?url="+url.QueryEscape(postableThreadURL))
	probeWantTheme(t, "post form", code, body)

	form := url.Values{"name": {""}, "mail": {""}, "message": {"hello"}}
	req := httptest.NewRequest(http.MethodPost, "/threads/post?url="+url.QueryEscape(postableThreadURL), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	psrv.handlePostSubmit(rec, req)
	probeWantTheme(t, "post confirm", rec.Code, rec.Body.String())

	// 新規スレ立てフォームとスレ立て確認 (WishList 16) もダークで
	// 描けることや。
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
	code, body = probeGet(t, psrv.handleNewThreadForm, "/threads/new?board="+url.QueryEscape("https://example.com/board/"))
	probeWantTheme(t, "new thread form", code, body)

	nform := url.Values{"board": {"https://example.com/board/"}, "subject": {"タイトル"}, "name": {""}, "mail": {""}, "message": {"hello"}}
	nreq := httptest.NewRequest(http.MethodPost, "/threads/new", strings.NewReader(nform.Encode()))
	nreq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	nreq.Header.Set("Authorization", basicAuth("user", "pass"))
	nrec := httptest.NewRecorder()
	psrv.handleNewThreadSubmit(nrec, nreq)
	probeWantTheme(t, "new thread confirm", nrec.Code, nrec.Body.String())

	nsrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, psrv.store)
	seedPostingThread(t, nsrv)
	code, body = probeGet(t, nsrv.handlePostForm, "/threads/post?url="+url.QueryEscape(postableThreadURL))
	probeWantTheme(t, "post result (unavailable)", code, body)

	usrv := multiUserServer(t)
	if err := usrv.store.SetTheme(ctx, "user", "dark"); err != nil {
		t.Fatal(err)
	}
	ureq := usersAuthedRequest(http.MethodGet, "/settings/users", "user", "pass", nil)
	urec := httptest.NewRecorder()
	usrv.handleUsers(urec, ureq)
	probeWantTheme(t, "users page", urec.Code, urec.Body.String())

	// 設定画面フッターのバージョン表示や。
	_, sbody := probeGet(t, bsrv.handleSettingsPage, "/settings")
	if !strings.Contains(sbody, "· v1.1.0</footer>") {
		t.Errorf("settings page footer does not show the app version")
	}

	// 保存メッセージにテーマ名が入るんや。
	sform := url.Values{
		"deletion_sync_enabled": {""},
		"default_view":          {"normal"},
		"font_size":             {"100"},
		"theme":                 {"dark"},
		"return":                {"settings"},
	}
	preq := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(sform.Encode()))
	preq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	preq.Header.Set("Authorization", basicAuth("user", "pass"))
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
