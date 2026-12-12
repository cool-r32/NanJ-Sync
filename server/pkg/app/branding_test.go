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
		req.Header.Set("Authorization", basicAuth("user", "pass"))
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
		"<h1>なんJ Sync",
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
		`href="https://github.com/romtenma/monasync"`,
		`href="https://github.com/cool-r32/NanJ-Sync"`,
	} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings page missing %q", want)
		}
	}

	boards := get("/boards", srv.handleBoardsPage)
	if !strings.Contains(boards, "<title>なんJ Sync — 板一覧やで</title>") {
		t.Errorf("boards page title not renamed")
	}

	trash := get("/trash", srv.handleTrashPage)
	if !strings.Contains(trash, "<title>なんJ Sync — ゴミ箱やで</title>") {
		t.Errorf("trash page title not renamed")
	}

	unread := get("/unread", srv.handleUnreadPage)
	if !strings.Contains(unread, "<title>なんJ Sync — 未読やで</title>") {
		t.Errorf("unread page title not renamed")
	}
}
