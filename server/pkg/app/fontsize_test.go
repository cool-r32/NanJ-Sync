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
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, "<style id=\"font-scale-style\">html { font-size: 100%; }</style>") {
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
		"/":          srv.handleAdminPage,
		"/settings":  srv.handleSettingsPage,
		"/boards":    srv.handleBoardsPage,
		"/trash":     srv.handleTrashPage,
		"/?unread=1": srv.handleAdminPage,
	}
	for path, handler := range pages {
		if body := get(path, handler); !strings.Contains(body, "<style id=\"font-scale-style\">html { font-size: 70%; }</style>") {
			t.Errorf("GET %s does not carry the 70%% font rule after saving", path)
		}
	}

	// 設定フォームにはスライダーで保存した値が出るんや。
	settings := get("/settings", srv.handleSettingsPage)
	if !strings.Contains(settings, `type="range" name="font_size" min="50" max="100" step="5" value="70"`) {
		t.Errorf("settings form does not carry the 70%% slider value")
	}
	if !strings.Contains(settings, `<output id="font-size-value">70%</output>`) {
		t.Errorf("settings form does not show the 70%% value")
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
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, "<style id=\"font-scale-style\">html { font-size: 50%; }</style>") {
		t.Errorf("admin page does not carry the clamped 50%% font rule")
	}
}

// サイズ設定は灰の下でも効くんや：灰の断片はルートの
// font-size を決めへんから、断片の 75% がそのままルートに
// なる。実測は実バイナリでやる (75% → 12px、100% → 16px)。
func TestFontSizeSettingWinsUnderHai(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)

	post := func(theme, size string) {
		t.Helper()
		form := url.Values{
			"deletion_sync_enabled": {""},
			"default_view":          {"normal"},
			"font_size":             {size},
			"theme":                 {theme},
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
	}
	get := func(path string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleAdminPage(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, want 200", path, rec.Code)
		}
		return rec.Body.String()
	}

	// 灰 + 75% や：サイズ断片が 75% で、テーマも灰やで。
	post("hai", "75")
	body := get("/")
	if !strings.Contains(body, `data-theme="hai"`) {
		t.Errorf("admin page does not carry data-theme=\"hai\"")
	}
	if !strings.Contains(body, "<style id=\"font-scale-style\">html { font-size: 75%; }</style>") {
		t.Errorf("admin page does not carry the 75%% font rule under hai")
	}

	// 灰 + 100% や：サイズ断片が 100% に戻るで。
	post("hai", "100")
	body = get("/")
	if !strings.Contains(body, "<style id=\"font-scale-style\">html { font-size: 100%; }</style>") {
		t.Errorf("admin page does not carry the 100%% font rule under hai")
	}
}

// fontScaleStyle は入力をクランプするから、壊れた設定でも
// 使えんページにはならへんで。
func TestFontScaleStyleClamps(t *testing.T) {
	if got := fontScaleStyle(70); got != "<style id=\"font-scale-style\">html { font-size: 70%; }</style>" {
		t.Errorf("fontScaleStyle(70) = %q", got)
	}
	if got := fontScaleStyle(5); got != "<style id=\"font-scale-style\">html { font-size: 50%; }</style>" {
		t.Errorf("fontScaleStyle(5) = %q, want the 50%% floor", got)
	}
	if got := fontScaleStyle(900); got != "<style id=\"font-scale-style\">html { font-size: 100%; }</style>" {
		t.Errorf("fontScaleStyle(900) = %q, want the 100%% ceiling", got)
	}
}
