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
}
