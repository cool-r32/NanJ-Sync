package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

// WishList 02: フォントサイズ設定は全画面を一気に拡大縮小するんや。
// 各ページには、ユーザーごとに1つだけの設定から作った root の
// font-size ルールが入っとる。設定フォームから保存したら
// 全ページの描画が変わるし、デフォルト（何も保存しとらん場合）は
// 100% やで。
func TestFontSizeSettingAppliesToEveryPage(t *testing.T) {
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

	// デフォルトや：設計どおりのサイズやで。
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, "<style>html { font-size: 100%; }</style>") {
		t.Errorf("admin page does not carry the 100%% font rule by default")
	}

	// 設定フォーム経由で 70% を保存するで。
	form := url.Values{
		"deletion_sync_enabled": {""},
		"default_view":          {"normal"},
		"font_size":             {"70"},
		"return":                {"settings"},
	}
	req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings: status = %d, want 303", rec.Code)
	}

	pages := map[string]http.HandlerFunc{
		"/":         srv.handleAdminPage,
		"/settings": srv.handleSettingsPage,
		"/boards":   srv.handleBoardsPage,
		"/trash":    srv.handleTrashPage,
		"/unread":   srv.handleUnreadPage,
	}
	for path, handler := range pages {
		if body := get(path, handler); !strings.Contains(body, "<style>html { font-size: 70%; }</style>") {
			t.Errorf("GET %s does not carry the 70%% font rule after saving", path)
		}
	}

	// 設定フォームには保存した値が選択済みで出るんや。
	settings := get("/settings", srv.handleSettingsPage)
	if !strings.Contains(settings, `<option value="70" selected>70%</option>`) {
		t.Errorf("settings form does not mark 70%% as selected")
	}

	// 範囲外のフォーム値は、サポート範囲にクランプされて保存されるで
	// （それが store の契約や）。生のままは保存されへん。
	form.Set("font_size", "10")
	req = httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings (clamp): status = %d, want 303", rec.Code)
	}
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, "<style>html { font-size: 50%; }</style>") {
		t.Errorf("admin page does not carry the clamped 50%% font rule")
	}
}

// fontScaleStyle は入力をクランプするから、壊れた設定でも
// 使えんページにはならへんで。
func TestFontScaleStyleClamps(t *testing.T) {
	if got := fontScaleStyle(70); got != "<style>html { font-size: 70%; }</style>" {
		t.Errorf("fontScaleStyle(70) = %q", got)
	}
	if got := fontScaleStyle(5); got != "<style>html { font-size: 50%; }</style>" {
		t.Errorf("fontScaleStyle(5) = %q, want the 50%% floor", got)
	}
	if got := fontScaleStyle(900); got != "<style>html { font-size: 100%; }</style>" {
		t.Errorf("fontScaleStyle(900) = %q, want the 100%% ceiling", got)
	}
}
