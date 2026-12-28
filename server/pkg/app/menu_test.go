package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
)

type stubMenuFetcher struct {
	sections   []dat.MenuSource
	configured string
}

func (s *stubMenuFetcher) FetchMenus(_ context.Context, configuredRaw string) []dat.MenuSource {
	s.configured = configuredRaw
	return s.sections
}

// WishList 05: メニューブラウザは、設定されたメニューの
// カテゴリと板を描画する。各板は板トップ URL で板ページへ
// リンクしている。（WishList 10: メニューはメニューごとの一覧の
// 1セクション。）
func TestHandleMenuPageListsBoards(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
		{URL: "https://menu.example/bbsmenu.html", Categories: []dat.MenuCategory{
			{Name: "コンピュータ", Boards: []dat.MenuBoard{
				{Name: "ソフトウェア", Location: dat.Location{Scheme: "https", Host: "egg.5ch.io", Board: "software"}},
				{Name: "プログラマー", Location: dat.Location{Scheme: "https", Host: "mao.5ch.io", Board: "programmer"}},
			}},
			{Name: "BBSPINK", Boards: []dat.MenuBoard{
				{Name: "ピンク板", Location: dat.Location{Scheme: "https", Host: "mercury.bbspink.com", Board: "pinkboard"}},
			}},
		}},
	}}

	req := httptest.NewRequest(http.MethodGet, "/boards/menu", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleMenuPage(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"コンピュータ", "ソフトウェア", "BBSPINK",
		"/board?boardurl=" + url.QueryEscape("https://egg.5ch.io/software/"),
		"/board?boardurl=" + url.QueryEscape("https://mercury.bbspink.com/pinkboard/"),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("menu page missing %q", want)
		}
	}
	// 板一覧はここへリンクしている。
	req = httptest.NewRequest(http.MethodGet, "/boards", nil)
	attachDefaultSession(t, srv, req)
	rec = httptest.NewRecorder()
	srv.handleBoardsPage(rec, req)
	if !strings.Contains(rec.Body.String(), `href="/boards/menu"`) {
		t.Errorf("boards page does not link to the menu browser")
	}
}

// WishList 05: メニューモードの板ページ（板トップ URL で指定、
// その板にお気に入りは無い）。板のスレを正規 read.cgi URL で
// 並べ、追加フォームは同じ
// 板ページへ戻る。
func TestHandleBoardPageMenuMode(t *testing.T) {
	srv := newBoardTestServer(t)

	boardURL := "https://example.com/board/"
	req := httptest.NewRequest(http.MethodGet, "/board?boardurl="+url.QueryEscape(boardURL), nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// スタブの subject リストのスレは、板の場所から組み立てた URL で出る
	// （標準の /test/read.cgi 形式）。
	if !strings.Contains(body, `value="`+boardThreadNew+`"`) {
		t.Errorf("menu-mode board page does not offer the canonical thread URL %s", boardThreadNew)
	}
	if !strings.Contains(body, `name="boardurl" value="`+boardURL+`"`) {
		t.Errorf("add form does not carry the boardurl return target")
	}

	// メニューモードから追加したら、メニューモードの板ページへ
	// リダイレクトで戻る。お気に入りリストの方ではない。
	form := url.Values{
		"url":      {boardThreadNew},
		"title":    {"brand new thread"},
		"count":    {"42"},
		"boardurl": {boardURL},
	}
	req = httptest.NewRequest(http.MethodPost, "/threads/add", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req)
	rec = httptest.NewRecorder()
	srv.handleAddThread(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("add status = %d, want 303", rec.Code)
	}
	location := rec.Header().Get("Location")
	if !strings.HasPrefix(location, "/board?boardurl="+url.QueryEscape(boardURL)) {
		t.Errorf("add redirect = %q, want back to the menu-mode board page", location)
	}

	// board top ではない boardurl は弾かれる。
	req = httptest.NewRequest(http.MethodGet, "/board?boardurl="+url.QueryEscape("https://example.com/test/read.cgi/board/1/"), nil)
	attachDefaultSession(t, srv, req)
	rec = httptest.NewRecorder()
	srv.handleBoardPage(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad boardurl status = %d, want 400", rec.Code)
	}
}

// WishList 04（アプリ側半分）。WishList 10 以降はリスト形式：
// 設定フォームが bbsmenu URL スロットを保存し、設定
// ページには保存値が各スロットに出る。
func TestSettingsSaveBBSMenuURL(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)

	form := url.Values{
		"default_view":  {"normal"},
		"font_size":     {"100"},
		"bbsmenu_url_1": {"https://example.com/custom-menu.html"},
		"return":        {"settings"},
	}
	req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings: status = %d, want 303", rec.Code)
	}

	got, err := st.BBSMenuURLs(req.Context(), "user")
	if err != nil || got != "https://example.com/custom-menu.html" {
		t.Fatalf("stored bbsmenu urls = %q, %v", got, err)
	}

	req = httptest.NewRequest(http.MethodGet, "/settings", nil)
	attachDefaultSession(t, srv, req)
	rec = httptest.NewRecorder()
	srv.handleSettingsPage(rec, req)
	if !strings.Contains(rec.Body.String(), `value="https://example.com/custom-menu.html"`) {
		t.Errorf("settings page does not show the stored bbsmenu URL")
	}
}

// WishList 10: メニューブラウザは板をメニューごとにグループ化する
// （設定順）。メニューの中ではカテゴリごと。メニュー間で
// 重複する板はメニューごとに載る。ChMate がサイトごとに
// 載せるのと同じ。
func TestHandleMenuPageTwoMenus(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	board := dat.MenuBoard{Name: "ソフトウェア", Location: dat.Location{Scheme: "https", Host: "egg.5ch.io", Board: "software"}}
	srv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
		{URL: "https://menu1.example/bbsmenu.html", Categories: []dat.MenuCategory{
			{Name: "コンピュータ", Boards: []dat.MenuBoard{board}},
		}},
		{URL: "https://menu2.example/bbsmenu.html", Categories: []dat.MenuCategory{
			{Name: "その他", Boards: []dat.MenuBoard{board}},
		}},
	}}

	req := httptest.NewRequest(http.MethodGet, "/boards/menu", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleMenuPage(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"https://menu1.example/bbsmenu.html", "https://menu2.example/bbsmenu.html",
		"コンピュータ", "その他",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("menu page missing %q", want)
		}
	}
	if got := strings.Count(body, "/board?boardurl="+url.QueryEscape("https://egg.5ch.io/software/")); got != 2 {
		t.Errorf("board link occurrences = %d, want 2 (once per menu, no cross-menu dedupe)", got)
	}
	if strings.Index(body, "menu1.example") > strings.Index(body, "menu2.example") {
		t.Errorf("menu sections out of configured order")
	}
}

// WishList 10: 失敗したメニュー1つは、自分のセクションに注記が出て、
// 読み込めたメニューのページはそのまま表示され続ける。
func TestHandleMenuPageOneMenuFailed(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
		{URL: "https://dead.example/bbsmenu.html", Failed: true},
		{URL: "https://menu2.example/bbsmenu.html", Categories: []dat.MenuCategory{
			{Name: "コンピュータ", Boards: []dat.MenuBoard{
				{Name: "ソフトウェア", Location: dat.Location{Scheme: "https", Host: "egg.5ch.io", Board: "software"}},
			}},
		}},
	}}

	req := httptest.NewRequest(http.MethodGet, "/boards/menu", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleMenuPage(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "このメニュー取れんかったわ") {
		t.Errorf("menu page missing the failure note for the dead menu")
	}
	if !strings.Contains(body, "ソフトウェア") {
		t.Errorf("menu page missing the surviving menu's boards")
	}
}

// WishList 10: 全メニューが失敗したら、ページは単一メニュー版が
// 持っていた全滅経路を取る（502 の板エラー）。空のセクションを
// 描くようなことはしない。
func TestHandleMenuPageAllMenusFailed(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
		{URL: "https://dead1.example/bbsmenu.html", Failed: true},
		{URL: "https://dead2.example/bbsmenu.html", Failed: true},
	}}

	req := httptest.NewRequest(http.MethodGet, "/boards/menu", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleMenuPage(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "BBSメニュー取れんかったわ") {
		t.Errorf("error page missing the menu failure message")
	}
}

// WishList 10: 設定ページはメニュー URL フィールドを5つ描画する。
// ChMate 風ラベル付きで、保存リストからスロット順に事前入力される
// （空スロットは空のまま、位置は保持される）。
func TestSettingsPageShowsFiveMenuSlots(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)

	stored := "https://a.example/menu.html\n\nhttps://c.example/menu.html"
	if err := st.SetBBSMenuURLs(context.Background(), "user", stored); err != nil {
		t.Fatalf("SetBBSMenuURLs: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleSettingsPage(rec, req)
	body := rec.Body.String()

	for _, want := range []string{
		"BBSMENU の URL 1", "BBSMENU の URL 2", "BBSMENU の URL 3", "BBSMENU の URL 4", "BBSMENU の URL 5",
		`name="bbsmenu_url_1" value="https://a.example/menu.html"`,
		`name="bbsmenu_url_2" value=""`,
		`name="bbsmenu_url_3" value="https://c.example/menu.html"`,
		`name="bbsmenu_url_4" value=""`,
		`name="bbsmenu_url_5" value=""`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("settings page missing %q", want)
		}
	}
	// 昔の単一フィールドはもう無い。
	if strings.Contains(body, `name="bbsmenu_url"`) {
		t.Errorf("settings page still renders the old single bbsmenu_url field")
	}
}

// WishList 10 のフォローアップ：何も保存されていない時は、
// 実効メニューは組み込みデフォルト — スロット1がその旨を
// 示している。dat.DefaultMenuURL で事前入力され、全フィールドが
// 空で描かれることはない。スロット2–5は空のまま。
// フォームをそのまま保存するとデフォルトが明示的に保存される
// （実効リストは同じ）。全スロットを空にして保存すると、
// デフォルトの事前入力が戻ってくる（"empty = default, shown"）。
func TestSettingsPagePrefillsDefaultMenuURL(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)
	ctx := context.Background()

	get := func() string {
		req := httptest.NewRequest(http.MethodGet, "/settings", nil)
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		srv.handleSettingsPage(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /settings: status = %d, want 200", rec.Code)
		}
		return rec.Body.String()
	}
	post := func(form url.Values) {
		req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		srv.handleSettings(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /settings: status = %d, want 303", rec.Code)
		}
	}

	// 新規 store：スロット1にはデフォルト、残りは空。
	body := get()
	for _, want := range []string{
		`name="bbsmenu_url_1" value="` + dat.DefaultMenuURL + `"`,
		`name="bbsmenu_url_2" value=""`,
		`name="bbsmenu_url_3" value=""`,
		`name="bbsmenu_url_4" value=""`,
		`name="bbsmenu_url_5" value=""`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fresh settings page missing %q", want)
		}
	}

	// 描画されたとおりにフォームを保存すると、デフォルトが
	// スロット1として保存され、再描画は変わらない。
	post(url.Values{
		"default_view":  {"normal"},
		"font_size":     {"100"},
		"bbsmenu_url_1": {dat.DefaultMenuURL},
		"return":        {"settings"},
	})
	got, err := st.BBSMenuURLs(ctx, "user")
	if err != nil || got != dat.DefaultMenuURL {
		t.Fatalf("stored bbsmenu urls = %q, %v; want the default stored explicitly", got, err)
	}
	if body := get(); !strings.Contains(body, `name="bbsmenu_url_1" value="`+dat.DefaultMenuURL+`"`) {
		t.Errorf("settings page after save no longer shows the default in slot 1")
	}

	// 全スロットを空にすると空リストが保存される。次の
	// 描画ではスロット1に再びデフォルトが出る。
	post(url.Values{
		"default_view": {"normal"},
		"font_size":    {"100"},
		"return":       {"settings"},
	})
	got, err = st.BBSMenuURLs(ctx, "user")
	if err != nil || got != "" {
		t.Fatalf("stored bbsmenu urls after clearing = %q, %v; want empty", got, err)
	}
	if body := get(); !strings.Contains(body, `name="bbsmenu_url_1" value="`+dat.DefaultMenuURL+`"`) {
		t.Errorf("settings page after clearing does not show the default in slot 1")
	}
}

// WishList 10: 5スロットを保存すると順序どおりに保存される。
// リスト化前のキー（WishList 04）で保存された値はスロット1として
// 出てくる — 移行は fetcher だけでなく
// フォームにも届いている。
func TestSettingsSaveMultipleMenuURLs(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)
	ctx := context.Background()

	// フォームレベルでの移行：保存されているのは従来の単一 URL
	// のみ。設定ページはそれをスロット1に事前入力する必要がある。
	if err := st.SetBBSMenuURL(ctx, "user", "https://legacy.example/menu.html"); err != nil {
		t.Fatalf("SetBBSMenuURL: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleSettingsPage(rec, req)
	if !strings.Contains(rec.Body.String(), `name="bbsmenu_url_1" value="https://legacy.example/menu.html"`) {
		t.Fatalf("settings page does not prefill the legacy URL into slot 1")
	}

	// スロット1と3を保存する（2は空のまま）：保存リストは位置を
	// 保持し、往復すると同じ
	// スロットに戻って出る。
	form := url.Values{
		"default_view":  {"normal"},
		"font_size":     {"100"},
		"bbsmenu_url_1": {"https://a.example/menu.html"},
		"bbsmenu_url_3": {"https://c.example/menu.html"},
		"return":        {"settings"},
	}
	req = httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req)
	rec = httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings: status = %d, want 303", rec.Code)
	}
	got, err := st.BBSMenuURLs(ctx, "user")
	if err != nil || got != "https://a.example/menu.html\n\nhttps://c.example/menu.html" {
		t.Fatalf("stored bbsmenu urls = %q, %v; want slot order with slot 2 blank", got, err)
	}

	req = httptest.NewRequest(http.MethodGet, "/settings", nil)
	attachDefaultSession(t, srv, req)
	rec = httptest.NewRecorder()
	srv.handleSettingsPage(rec, req)
	body := rec.Body.String()
	for _, want := range []string{
		`name="bbsmenu_url_1" value="https://a.example/menu.html"`,
		`name="bbsmenu_url_3" value="https://c.example/menu.html"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("settings page after save missing %q", want)
		}
	}
}

// WishList 10: リスト化より前のフォーム（WishList 04 の単一
// bbsmenu_url フィールドだけを post するもの — 例えばアップグレードを
// 跨いで開きっぱなしだった設定ページ）はスロット1として読まれる。
// そのため、その保存で設定済みリストが黙って消えることはない。
func TestSettingsSaveLegacySingleField(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)

	form := url.Values{
		"default_view": {"normal"},
		"font_size":    {"100"},
		"bbsmenu_url":  {"https://old-form.example/menu.html"},
		"return":       {"settings"},
	}
	req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings: status = %d, want 303", rec.Code)
	}
	got, err := st.BBSMenuURLs(req.Context(), "user")
	if err != nil || got != "https://old-form.example/menu.html" {
		t.Fatalf("stored bbsmenu urls = %q, %v; want the legacy field as slot 1", got, err)
	}
}

// WishList 10 のレビュー修正：保存リストは改行で join されているため、
// 1スロットの値に紛れ込んだ改行は余分な保存行を作ってしまう
// — 実効メニューが増え、後ろの全スロットの事前入力がずれる。
// 保存時は各スロット値から CR/LF を除去する：スロット1は
// ちょうど1エントリのままで、再描画されたフォームには
// 各スロット自身の値がその場に出る。
func TestSettingsSaveMenuSlotNewlineStripped(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)
	ctx := context.Background()

	form := url.Values{
		"default_view":  {"normal"},
		"font_size":     {"100"},
		"bbsmenu_url_1": {"https://a.example/menu.html\nhttps://evil.example/menu.html"},
		"bbsmenu_url_2": {"https://b.example/menu.html"},
		"return":        {"settings"},
	}
	req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings: status = %d, want 303", rec.Code)
	}

	// スロット1の2つの部分は保存行1本に join される；
	// スロット2は自分の行を保つ — 改行は合計ちょうど1つ。
	// 注入された値だけでは2つになっていたところ。
	got, err := st.BBSMenuURLs(ctx, "user")
	want := "https://a.example/menu.htmlhttps://evil.example/menu.html\nhttps://b.example/menu.html"
	if err != nil || got != want {
		t.Fatalf("stored bbsmenu urls = %q, %v; want %q (one entry for slot 1)", got, err, want)
	}
	if menus := dat.ConfiguredMenuURLs(got); len(menus) != 2 {
		t.Fatalf("effective menus = %v, want 2 (the stripped slot counts once)", menus)
	}

	// 再描画されたフォームは各値を自分のスロットに事前入力する：
	// スロット1には join された1行の値、スロット2には
	// 自分の URL、スロット3はまだ空。
	req = httptest.NewRequest(http.MethodGet, "/settings", nil)
	attachDefaultSession(t, srv, req)
	rec = httptest.NewRecorder()
	srv.handleSettingsPage(rec, req)
	body := rec.Body.String()
	for _, want := range []string{
		`name="bbsmenu_url_1" value="https://a.example/menu.htmlhttps://evil.example/menu.html"`,
		`name="bbsmenu_url_2" value="https://b.example/menu.html"`,
		`name="bbsmenu_url_3" value=""`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("settings page after newline save missing %q", want)
		}
	}
}
