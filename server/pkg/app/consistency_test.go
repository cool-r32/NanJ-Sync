package app

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

// 統一性レビュー（2026-12-20、F1〜F16）の回帰テストや。
// 既存テスト（topbar_test.go 等）と同じ流儀で、themeStyleHTML
// 断片の文字列と、ハンドラの描画 HTML で確かめる。

// F2: 灰テーマの「戻すで」（B”'）の地は灰パレットのグレー
// （--panel-light）にする。light のティール tint と dark の
// ティール tint は変えへん。
func TestConsistencyHaiRestoreIsPanelLight(t *testing.T) {
	if !hasTopbarRule(`html[data-theme="hai"] button.restore`, "background: var(--panel-light);") {
		t.Errorf("hai button.restore should be overridden to var(--panel-light) (consistency F2)")
	}
	if !strings.Contains(themeStyleHTML, "button.restore { background: rgba(45, 212, 191, 0.12); }") {
		t.Errorf("dark button.restore teal tint should remain (consistency F2: light/dark unchanged)")
	}
	// light はページ CSS のティール tint のまま。
	srv := newTabBarTestServer(t)
	code, _, body := doGet(t, srv, "/trash", srv.handleTrashPage)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if !strings.Contains(body, "button.restore { border: 0; padding: 10px 14px; background: rgba(15,118,110,0.12);") {
		t.Errorf("trash page CSS should keep the light teal tint for button.restore (consistency F2)")
	}
}

// F3: 灰テーマでは名前・トリップ・ID リンクの :active も、
// レス番号ボタンと同じオレンジの押下フィードバックにする。
func TestConsistencyHaiNameLinkActive(t *testing.T) {
	for _, sel := range []string{"a.name-link:active", "a.trip-link:active", "a.filter-link:active"} {
		if !hasTopbarRule(`html[data-theme="hai"] .post-head `+sel, "background: rgba(255, 153, 0, 0.16);") {
			t.Errorf("hai override for .post-head %s should use rgba(255, 153, 0, 0.16) (consistency F3)", sel)
		}
	}
}

// F5: ラジオボタン・チェックボックスの選択色はテーマの
// アクセントにする（ブラウザ既定の青にしない）。
func TestConsistencyAccentColor(t *testing.T) {
	if !hasTopbarRule("input", "accent-color: var(--accent);") {
		t.Errorf("base rules should set accent-color: var(--accent) on input (consistency F5)")
	}
}

// F6: B／B'／B” の役割規則に font: inherit を明示し、
// ボタンの文字サイズを全ページ rem 連動に統一する。
func TestConsistencyRoleFontInherit(t *testing.T) {
	if !lineContainingAll(".save-button", "font: inherit;", "background: var(--accent);") {
		t.Errorf("base B rule should carry font: inherit (consistency F6)")
	}
	if !hasTopbarRule("button.sub", "font: inherit;") {
		t.Errorf("base B' rule (button.sub) should carry font: inherit (consistency F6)")
	}
	if !hasTopbarRule(".delete-button", "font: inherit;") {
		t.Errorf("base B'' rule (.delete-button) should carry font: inherit (consistency F6)")
	}
}

// F1・F12: 誘導リンク（板一覧のメニュー誘導、設定の
// ユーザー管理リンク）も h1 の上の nav.links に置き、
// 全ページの上部構造を リンク → h1 → .sub → メッセージ の
// 順に統一する。
func TestConsistencyTopOrder(t *testing.T) {
	assertOrder := func(t *testing.T, body string, markers []string) {
		t.Helper()
		pos := -1
		for _, marker := range markers {
			next := strings.Index(body[pos+1:], marker)
			if next < 0 {
				t.Fatalf("marker %q not found (in order) in page", marker)
			}
			pos += next + 1
		}
	}

	t.Run("boards", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		code, _, body := doGet(t, srv, "/boards", srv.handleBoardsPage)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		assertOrder(t, body, []string{
			`<nav class="links"><a href="/boards/menu">メニューから板を探すで →</a></nav>`,
			`<h1>板一覧やで</h1>`,
			`<div class="sub">`,
		})
	})

	t.Run("settings", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		code, _, body := doGet(t, srv, "/settings?message="+url.QueryEscape("保存したで"), srv.handleSettings)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		assertOrder(t, body, []string{
			`<nav class="links"><a href="/settings/users">ユーザー管理やで（管理者だけや）</a></nav>`,
			`<h1>設定やで</h1>`,
			`<p class="notice" id="settings-message">`,
		})
	})
}

// F7: 危険ボタン（B”）の padding は全て 10px 14px に統一する。
// ゴミ箱の purge が対象（users の danger は
// TestUsersSubDangerPadding、カードの .delete-button は
// TestTopbarRoleStyles が見る）。同じ行に並ぶ restore（B”'）も
// 相方に合わせて 10px 14px にする。
// なお後の §10.8（決定 2026-12-20）で、スレカード行内の
// 「消すで」だけは行の高さを揃えるため 6px 10px の例外に
// なった（TestCardRowButtonsMatchFormSize が見る）。ここで
// 見るゴミ箱・ユーザー管理は基準どおり 10px 14px のまま。
func TestConsistencyTrashDangerPadding(t *testing.T) {
	srv := newTabBarTestServer(t)
	code, _, body := doGet(t, srv, "/trash", srv.handleTrashPage)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if !strings.Contains(body, "button.purge { border: 0; padding: 10px 14px;") {
		t.Errorf("trash purge button should use padding: 10px 14px (consistency F7)")
	}
	if !strings.Contains(body, "button.restore { border: 0; padding: 10px 14px;") {
		t.Errorf("trash restore button should match its row partner at padding: 10px 14px (consistency F7)")
	}
	if strings.Contains(body, "padding: 8px 14px; background: var(--danger-bg)") {
		t.Errorf("trash purge button should not keep the old 8px 14px padding (consistency F7)")
	}
}

// F16: .notice の font-size はページ CSS に残さず、全ページ
// 本文サイズに統一する。描画 HTML に 0.92rem のページ規則が
// 残っていないことを、規則があった全ページで確かめる。
func TestConsistencyNoticeFontSizeUnified(t *testing.T) {
	const oldRule = ".notice { font-size: 0.92rem; }"
	assertNoOldRule := func(t *testing.T, name, body string) {
		t.Helper()
		if strings.Contains(body, oldRule) {
			t.Errorf("%s should not keep the page-level .notice font-size rule (consistency F16)", name)
		}
	}

	t.Run("trash", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		_, _, body := doGet(t, srv, "/trash", srv.handleTrashPage)
		assertNoOldRule(t, "trash", body)
	})
	t.Run("settings", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		_, _, body := doGet(t, srv, "/settings", srv.handleSettings)
		assertNoOldRule(t, "settings", body)
	})
	t.Run("users", func(t *testing.T) {
		srv := multiUserServer(t)
		req := usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "bob", "bob-pass", nil)
		rec := httptest.NewRecorder()
		srv.handleUsers(rec, req)
		assertNoOldRule(t, "users", rec.Body.String())
	})
	t.Run("board", func(t *testing.T) {
		srv := newBoardTestServer(t)
		_, _, body := doGet(t, srv, "/board?from="+url.QueryEscape(viewerThreadURL), srv.handleBoardPage)
		assertNoOldRule(t, "board", body)
	})
	t.Run("viewer", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		seedViewerThread(t, srv)
		assertNoOldRule(t, "viewer", getThreadView(t, srv, "/thread?url="+viewerThreadURL))
	})
	t.Run("newthread form", func(t *testing.T) {
		srv, _ := newPostingServer(t, &stubPoster{})
		rec := httptest.NewRecorder()
		srv.handleNewThread(rec, authedRequest(t, srv, http.MethodGet, "/threads/new?board="+url.QueryEscape(newThreadBoardURL), nil))
		assertNoOldRule(t, "newthread form", rec.Body.String())
	})
	t.Run("post form", func(t *testing.T) {
		srv, _ := newPostingServer(t, &stubPoster{})
		rec := httptest.NewRecorder()
		srv.handlePost(rec, authedRequest(t, srv, http.MethodGet, "/threads/post?url="+url.QueryEscape(postableThreadURL), nil))
		assertNoOldRule(t, "post form", rec.Body.String())
	})
	t.Run("newthread confirm", func(t *testing.T) {
		var buf bytes.Buffer
		if err := newThreadConfirmTmpl.Execute(&buf, newThreadConfirmData{Subject: "s", BoardURL: newThreadBoardURL, Message: "m", Theme: "light"}); err != nil {
			t.Fatalf("newThreadConfirmTmpl.Execute: %v", err)
		}
		assertNoOldRule(t, "newthread confirm", buf.String())
	})
	t.Run("post confirm", func(t *testing.T) {
		var buf bytes.Buffer
		if err := postConfirmTmpl.Execute(&buf, postConfirmData{Title: "t", URL: postableThreadURL, Message: "m", Theme: "light"}); err != nil {
			t.Fatalf("postConfirmTmpl.Execute: %v", err)
		}
		assertNoOldRule(t, "post confirm", buf.String())
	})
}

// F15: 「← は来た画面への帰還にだけ付ける」定義を適用し、
// エラー画面（板・スレ）のホームリンクは ← なしにする。
// 帰還の意味を持つページ（ゴミ箱）の ← は残す。
func TestConsistencyErrorHomeLinkHasNoArrow(t *testing.T) {
	var buf bytes.Buffer
	if err := boardErrorTmpl.Execute(&buf, boardErrorData{Message: "あかんかったわ", Theme: "light"}); err != nil {
		t.Fatalf("boardErrorTmpl.Execute: %v", err)
	}
	if !strings.Contains(buf.String(), `<nav class="links"><a href="/">お気に入り一覧やで</a></nav>`) {
		t.Errorf("board error home link should have no ← (consistency F15)")
	}

	buf.Reset()
	if err := viewerErrorTmpl.Execute(&buf, viewerErrorData{URL: "https://example.com/test/read.cgi/board/1/", Message: "あかんかったわ", Theme: "light"}); err != nil {
		t.Fatalf("viewerErrorTmpl.Execute: %v", err)
	}
	if !strings.Contains(buf.String(), `<nav class="links"><a href="/">お気に入り一覧やで</a></nav>`) {
		t.Errorf("thread error home link should have no ← (consistency F15)")
	}

	srv := newTabBarTestServer(t)
	_, _, body := doGet(t, srv, "/trash", srv.handleTrashPage)
	if !strings.Contains(body, `<nav class="links"><a href="/">← お気に入り一覧やで</a></nav>`) {
		t.Errorf("trash back link should keep the ← (it returns to the screen the user came from; consistency F15)")
	}
}

// F4: threadcards.go の直書きティールを、実際に勝っていた
// 変数（--card-unread-bg / --panel）に置き換える。
// エラー画面テンプレートの a の色も --accent-strong にする。
func TestConsistencyHardcodedTealRemoved(t *testing.T) {
	if strings.Contains(threadCardsCSS, "rgba(15, 118, 110") {
		t.Errorf("threadCardsCSS should not keep hardcoded teal backgrounds (consistency F4)")
	}
	if !strings.Contains(threadCardsCSS, ".thread-card.has-unread {\n      background: var(--card-unread-bg);") {
		t.Errorf("unread card background should be var(--card-unread-bg) (consistency F4)")
	}
	var buf bytes.Buffer
	if err := boardErrorTmpl.Execute(&buf, boardErrorData{Message: "あかんかったわ", Theme: "light"}); err != nil {
		t.Fatalf("boardErrorTmpl.Execute: %v", err)
	}
	if !strings.Contains(buf.String(), "a { color: var(--accent-strong); font-weight: 700; }") {
		t.Errorf("board error link color should be var(--accent-strong) (consistency F4)")
	}
	buf.Reset()
	if err := viewerErrorTmpl.Execute(&buf, viewerErrorData{URL: "https://example.com/test/read.cgi/board/1/", Message: "あかんかったわ", Theme: "light"}); err != nil {
		t.Fatalf("viewerErrorTmpl.Execute: %v", err)
	}
	if !strings.Contains(buf.String(), "a { color: var(--accent-strong); font-weight: 700; }") {
		t.Errorf("thread error link color should be var(--accent-strong) (consistency F4)")
	}
}

// F9: 履歴の種別切替の非選択側も、一覧のソートバーと同じ
// ボタン形（入力欄色の地・本文色）にする。
func TestConsistencyKindSwitchShape(t *testing.T) {
	srv := newTabBarTestServer(t)
	code, _, body := doGet(t, srv, "/history", srv.handleHistoryPage)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	// ページ CSS の規則は "{" の直後に改行が入る形で特定する
	// （ベース規則は 1 行で書かれているため区別できる）。
	rule := body[strings.Index(body, ".kind-switch a {\n"):]
	rule = rule[:strings.Index(rule, "}")]
	if !strings.Contains(rule, "background: var(--input-bg);") || !strings.Contains(rule, "color: var(--ink);") {
		t.Errorf("kind-switch unselected side should be button-shaped (input-bg fill, ink text); rule = %s", rule)
	}
}

// F10: スレ画面の h1 リンクは、ベースの a:link に負けない
// 詳細度で本文色（inherit）に固定する。
func TestConsistencyThreadH1InkColor(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)
	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	if !strings.Contains(body, "h1 a, h1 a:link, h1 a:visited { color: inherit; text-decoration: none; }") {
		t.Errorf("thread h1 link should be pinned to the ink color with :link/:visited specificity (consistency F10)")
	}
	if !strings.Contains(body, "h1 a:hover { text-decoration: underline; }") {
		t.Errorf("thread h1 link should show link-ness on hover (consistency F10)")
	}
}
