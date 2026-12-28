package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

// WishList 02: フォントサイズ設定は全画面を一括で拡大縮小する。
// 各ページには、ユーザーごとに1つだけの設定から作った root の
// font-size ルールが入っている。設定フォームから保存すると
// 全ページの描画が変わり、デフォルト（何も保存していない場合）は
// 100% である。
func TestFontSizeSettingAppliesToEveryPage(t *testing.T) {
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

	// デフォルト：設計どおりのサイズ。
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, "<style id=\"font-scale-style\">html { font-size: 100%; }</style>") {
		t.Errorf("admin page does not carry the 100%% font rule by default")
	}

	// 設定フォーム経由で 70% を保存する。
	form := url.Values{
		"deletion_sync_enabled": {""},
		"default_view":          {"normal"},
		"font_size":             {"70"},
		"return":                {"settings"},
	}
	req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req)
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

	// 設定フォームにはスライダーで保存した値が出る。
	settings := get("/settings", srv.handleSettingsPage)
	if !strings.Contains(settings, `type="range" name="font_size" min="50" max="100" step="5" value="70"`) {
		t.Errorf("settings form does not carry the 70%% slider value")
	}
	if !strings.Contains(settings, `<output id="font-size-value">70%</output>`) {
		t.Errorf("settings form does not show the 70%% value")
	}

	// 範囲外のフォーム値は、サポート範囲にクランプされて保存される
	// （それが store の契約）。生のままは保存されない。
	form.Set("font_size", "10")
	req = httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req)
	rec = httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings (clamp): status = %d, want 303", rec.Code)
	}
	if body := get("/", srv.handleAdminPage); !strings.Contains(body, "<style id=\"font-scale-style\">html { font-size: 50%; }</style>") {
		t.Errorf("admin page does not carry the clamped 50%% font rule")
	}
}

// サイズ設定は灰テーマでも効く：灰の断片はルートの
// font-size を決めないため、断片の 75% がそのままルートに
// なる。実測は実バイナリで行う (75% → 12px、100% → 16px)。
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
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		srv.handleSettings(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /settings: status = %d, want 303", rec.Code)
		}
	}
	get := func(path string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		srv.handleAdminPage(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, want 200", path, rec.Code)
		}
		return rec.Body.String()
	}

	// 灰 + 75%：サイズ断片が 75% で、テーマも灰。
	post("hai", "75")
	body := get("/")
	if !strings.Contains(body, `data-theme="hai"`) {
		t.Errorf("admin page does not carry data-theme=\"hai\"")
	}
	if !strings.Contains(body, "<style id=\"font-scale-style\">html { font-size: 75%; }</style>") {
		t.Errorf("admin page does not carry the 75%% font rule under hai")
	}

	// 灰 + 100%：サイズ断片が 100% に戻る。
	post("hai", "100")
	body = get("/")
	if !strings.Contains(body, "<style id=\"font-scale-style\">html { font-size: 100%; }</style>") {
		t.Errorf("admin page does not carry the 100%% font rule under hai")
	}
}

// fontScaleStyle は入力をクランプするため、壊れた設定でも
// 使えないページにはならない。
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
