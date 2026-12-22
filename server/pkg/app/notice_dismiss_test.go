package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

// 一時的なお知らせは 8 秒でフェードして消えるで：
// 一覧のメッセージ・新着チェックの結果・設定のメッセージ・
// スレ削除の「消したで」。スレ画面のメッセージとおんなじ扱いや。
// 状態の表示（DAT落ち・1000件・抽出中・あぼーん件数・チェック中の
// 進捗）は消えへん。
func TestTransientNoticesAutoDismiss(t *testing.T) {
	srv := newTabBarTestServer(t)
	srv.updateFreshStatus("user", func(st *freshCheckStatus) {
		st.EverRan = true
		st.WithNew = 2
		st.Total = 5
		st.Checked = 5
	})

	_, _, body := doGet(t, srv, "/?message="+url.QueryEscape("保存したで"), srv.handleAdminPage)
	for _, want := range []string{
		`<p class="notice" id="admin-message">保存したで</p>`,
		`<p class="notice" id="fresh-result">新着チェック終わったで: 新着あったスレ 2 件`,
		`getElementById('admin-message')`,
		`getElementById('fresh-result')`,
		// スレ削除のお知らせ（threadcards の showNotice）も同じ 8 秒で消える。
		`el._dismissTimer`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("admin page missing %q", want)
		}
	}
	if !strings.Contains(body, `}, 8000);`) {
		t.Errorf("admin page should dismiss transient notices after 8000ms")
	}

	// 設定のメッセージも同じ扱いや。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	settingsSrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)
	req := httptest.NewRequest(http.MethodGet, "/settings?message="+url.QueryEscape("保存したで"), nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	settingsSrv.handleSettingsPage(rec, req)
	settingsBody := rec.Body.String()
	for _, want := range []string{
		`<p class="notice" id="settings-message">保存したで</p>`,
		`getElementById('settings-message')`,
		`}, 8000);`,
	} {
		if !strings.Contains(settingsBody, want) {
			t.Errorf("settings page missing %q", want)
		}
	}
	if !strings.Contains(settingsBody, `history.replaceState`) {
		t.Errorf("settings page should strip message query via history.replaceState")
	}
}

// 表示直後に URL クエリから message だけを history.replaceState で落とし、
// 他のクエリやハッシュを保持する仕組みが全 6 画面に入っとることを確かめるで。
func TestMessageQueryStrippedOnAllPages(t *testing.T) {
	check := func(t *testing.T, name, body string) {
		t.Helper()
		for _, want := range []string{
			`window.history.replaceState`,
			`u.searchParams.delete('message')`,
			`u.hash`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s page missing %q", name, want)
			}
		}
	}

	t.Run("admin", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		_, _, body := doGet(t, srv, "/?message="+url.QueryEscape("新着チェック始めたで"), srv.handleAdminPage)
		check(t, "admin", body)
	})
	t.Run("board", func(t *testing.T) {
		srv := newBoardTestServer(t)
		_, _, body := doGet(t, srv, "/board?from="+url.QueryEscape(viewerThreadURL)+"&message="+url.QueryEscape("追加したで"), srv.handleBoardPage)
		check(t, "board", body)
	})
	t.Run("settings", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		_, _, body := doGet(t, srv, "/settings?message="+url.QueryEscape("保存したで"), srv.handleSettings)
		check(t, "settings", body)
	})
	t.Run("trash", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		_, _, body := doGet(t, srv, "/trash?message="+url.QueryEscape("戻したで"), srv.handleTrashPage)
		check(t, "trash", body)
	})
	t.Run("users", func(t *testing.T) {
		srv := multiUserServer(t)
		req := usersAuthedRequest(http.MethodGet, "/settings/users?message="+url.QueryEscape("追加したで"), "bob", "bob-pass", nil)
		rec := httptest.NewRecorder()
		srv.handleUsers(rec, req)
		check(t, "users", rec.Body.String())
	})
	t.Run("viewer", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		seedViewerThread(t, srv)
		body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&message="+url.QueryEscape("NG追加できへんかったわ"))
		check(t, "viewer", body)
	})
}
