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
	"github.com/romtenma/monasync/pkg/thumb"
)

type stubThumbService struct {
	img     thumb.Image
	err     error
	gotUser string
	gotURL  string
	deleted []string
	revived []string
}

func (s *stubThumbService) Fetch(_ context.Context, username, rawURL string) (thumb.Image, error) {
	s.gotUser = username
	s.gotURL = rawURL
	return s.img, s.err
}

func (s *stubThumbService) DeleteUserThumbs(_ context.Context, username string) error {
	s.deleted = append(s.deleted, username)
	return nil
}

func (s *stubThumbService) ReviveUserThumbs(username string) {
	s.revived = append(s.revived, username)
}

func newThumbTestServer(t *testing.T) (*Server, *stubThumbService) {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	stub := &stubThumbService{img: thumb.Image{Body: []byte{0x89, 'P', 'N', 'G'}, ContentType: "image/png"}}
	srv.thumbs = stub
	return srv, stub
}

func TestHandleThumb(t *testing.T) {
	srv, stub := newThumbTestServer(t)
	target := "/thumb?url=" + url.QueryEscape("https://example.com/a.png?x=1")

	// 認証なしは 401 や (無認証プロキシにせえへんのや)。
	rec := httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if stub.gotUser != "user" || stub.gotURL != "https://example.com/a.png?x=1" {
		t.Fatalf("Fetch got user=%q url=%q", stub.gotUser, stub.gotURL)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type = %q", ct)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("nosniff missing")
	}
	if rec.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Errorf("CSP sandbox missing")
	}
}

// 他サイトの <img> から被害者の資格で取得を発火させへんのや
// (決定事項15)。同一オリジンの <img> とアドレス直接入力は通るで。
func TestHandleThumbCrossSiteBlocked(t *testing.T) {
	srv, stub := newThumbTestServer(t)
	target := "/thumb?url=" + url.QueryEscape("https://example.com/a.png")

	// cross-site の <img> は認証が通っとっても 403 で、取得自体が
	// 走らへんのや (キャッシュ枠を埋められへんようにやで)。
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site status = %d, want 403", rec.Code)
	}
	if stub.gotURL != "" {
		t.Fatalf("Fetch called for cross-site request: %q", stub.gotURL)
	}

	// Fetch Metadata が無い古いブラウザでも、他ホストの Referer
	// なら弾くんや。
	req = httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	req.Header.Set("Referer", "https://evil.example/page")
	rec = httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site referer status = %d, want 403", rec.Code)
	}
	if stub.gotURL != "" {
		t.Fatalf("Fetch called for cross-site referer: %q", stub.gotURL)
	}

	// 同一オリジンの <img> (same-origin) とアドレス直接入力
	// (none) は従来通り通るんや。
	for _, site := range []string{"same-origin", "none"} {
		req = httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		req.Header.Set("Sec-Fetch-Site", site)
		rec = httptest.NewRecorder()
		srv.handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Sec-Fetch-Site %s status = %d, want 200", site, rec.Code)
		}
	}
	if stub.gotURL != "https://example.com/a.png" {
		t.Fatalf("Fetch not called for same-origin request: %q", stub.gotURL)
	}
}

func TestHandleThumbRejectsBadInput(t *testing.T) {
	srv, stub := newThumbTestServer(t)
	for _, target := range []string{
		"/thumb",
		"/thumb?url=" + url.QueryEscape("https://example.com/page.html"),
		"/thumb?url=" + url.QueryEscape("https://example.com/a.svg"),
		"/thumb?url=" + url.QueryEscape("file:///etc/passwd"),
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", target, rec.Code)
		}
	}
	if stub.gotURL != "" {
		t.Errorf("Fetch called for bad input: %q", stub.gotURL)
	}

	// POST は受け付けへんのや。
	req := httptest.NewRequest(http.MethodPost, "/thumb?url="+url.QueryEscape("https://example.com/a.png"), nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Errorf("POST status = %d, want rejection", rec.Code)
	}
}

func TestHandleThumbUpstreamErrors(t *testing.T) {
	srv, stub := newThumbTestServer(t)
	target := "/thumb?url=" + url.QueryEscape("https://example.com/a.png")

	stub.img = thumb.Image{}
	stub.err = thumb.ErrBlocked
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("blocked status = %d, want 400", rec.Code)
	}

	stub.err = errors.New("upstream boom")
	req = httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("upstream error status = %d, want 502", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "upstream boom") {
		t.Fatal("error detail leaked to response")
	}

	// 画像は取れたけどキャッシュ保存だけ失敗した場合は画像を返すんや。
	stub.img = thumb.Image{Body: []byte{0x89, 'P', 'N', 'G'}, ContentType: "image/png"}
	stub.err = errors.New("cache boom")
	req = httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cache-error status = %d, want 200", rec.Code)
	}
}

func TestHandleThumbDisabled(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	req := httptest.NewRequest(http.MethodGet, "/thumb?url="+url.QueryEscape("https://example.com/a.png"), nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled status = %d, want 503", rec.Code)
	}
}

// viewer が設定に従ってサムネイルを出すかどうかや (WishList 13)。
// 既定は表示 ON・モザイク ON、設定 OFF では出えへんし、
// 中継モジュールが無いサーバーでも出えへんのや。
func TestThreadViewThumbs(t *testing.T) {
	result := sampleDatResult()
	result.Thread.Posts[0].Body = "画像 https://example.com/a.jpg やで"

	render := func(t *testing.T, srv *Server) string {
		t.Helper()
		seedViewerThread(t, srv)
		req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleThreadView(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: result}
	srv.thumbs = &stubThumbService{}

	body := render(t, srv)
	if !strings.Contains(body, `class="thumb-wrap"`) || !strings.Contains(body, `class="thumb blurred"`) {
		t.Fatalf("default should render blurred thumb: %s", body)
	}

	// モザイク OFF やとぼかし無しや。
	if err := st.SetThumbMosaic(context.Background(), "user", false); err != nil {
		t.Fatalf("SetThumbMosaic: %v", err)
	}
	body = render(t, srv)
	if !strings.Contains(body, `class="thumb"`) || strings.Contains(body, `class="thumb blurred"`) {
		t.Fatalf("mosaic off should render clear thumb")
	}

	// サムネイル OFF やと要素自体が出えへんのや。
	if err := st.SetThumbEnabled(context.Background(), "user", false); err != nil {
		t.Fatalf("SetThumbEnabled: %v", err)
	}
	body = render(t, srv)
	if strings.Contains(body, `class="thumb-wrap"`) {
		t.Fatalf("thumbs off should not render thumb")
	}

	// 中継モジュール無しでも出えへんのや (設定 ON に戻してもや)。
	if err := st.SetThumbEnabled(context.Background(), "user", true); err != nil {
		t.Fatalf("SetThumbEnabled true: %v", err)
	}
	srv.thumbs = nil
	body = render(t, srv)
	if strings.Contains(body, `class="thumb-wrap"`) {
		t.Fatalf("no thumb service should not render thumb")
	}
}

// 設定画面の保存でサムネイル/モザイクがユーザー別に保存される
// かどうかや (WishList 13)。チェック無し = OFF やで。
func TestSettingsThumbSavedPerUser(t *testing.T) {
	srv := multiUserServer(t)
	ctx := context.Background()

	// alice はサムネイル ON・モザイク OFF で保存するんや。
	form := url.Values{
		"default_view":  {"normal"},
		"font_size":     {"100"},
		"thumb_enabled": {"1"},
		"return":        {"settings"},
	}
	req := usersAuthedRequest(http.MethodPost, "/settings", "alice", "alice-pass", form)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("alice POST /settings = %d: %s", rec.Code, rec.Body.String())
	}
	if enabled, _ := srv.store.ThumbEnabled(ctx, "alice"); !enabled {
		t.Fatal("alice thumb enabled = false, want true")
	}
	if mosaic, _ := srv.store.ThumbMosaic(ctx, "alice"); mosaic {
		t.Fatal("alice thumb mosaic = true, want false (unchecked)")
	}
	// bob は既定のままや。
	if enabled, _ := srv.store.ThumbEnabled(ctx, "bob"); !enabled {
		t.Fatal("bob thumb enabled = false, want default true")
	}
	if mosaic, _ := srv.store.ThumbMosaic(ctx, "bob"); !mosaic {
		t.Fatal("bob thumb mosaic = false, want default true")
	}

	// 設定画面にもチェック状態が出るんや。
	req = usersAuthedRequest(http.MethodGet, "/settings", "alice", "alice-pass", nil)
	rec = httptest.NewRecorder()
	srv.handleSettings(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, `name="thumb_enabled" value="1" checked`) {
		t.Fatal("settings page should show thumb_enabled checked for alice")
	}
	if strings.Contains(body, `name="thumb_mosaic" value="1" checked`) {
		t.Fatal("settings page should show thumb_mosaic unchecked for alice")
	}
}

// ユーザー削除でサムネイルキャッシュ無効化が走り、同名再作成の
// 成功で復活 (Revive) が呼ばれる配線や (WishList 13)。
func TestUserDeleteRecreateThumbWiring(t *testing.T) {
	srv := multiUserServer(t)
	stub := &stubThumbService{}
	srv.thumbs = stub

	post := func(form url.Values) {
		t.Helper()
		form.Set("csrf", "tok")
		req := usersAuthedRequest(http.MethodPost, "/settings/users", "bob", "bob-pass", form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		srv.handleUsers(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST %v = %d: %s", form.Get("action"), rec.Code, rec.Body.String())
		}
	}

	post(url.Values{"action": {"delete"}, "username": {"alice"}})
	if len(stub.deleted) != 1 || stub.deleted[0] != "alice" {
		t.Fatalf("deleted = %v, want [alice]", stub.deleted)
	}
	if len(stub.revived) != 0 {
		t.Fatalf("revived = %v, want [] after delete", stub.revived)
	}

	// 同名再作成: 前任者掃除 (Delete) の後に作成成功で Revive や。
	post(url.Values{"action": {"create"}, "username": {"alice"}, "password": {"alice2-pass"}})
	if len(stub.deleted) != 2 || stub.deleted[1] != "alice" {
		t.Fatalf("deleted = %v, want [alice alice]", stub.deleted)
	}
	if len(stub.revived) != 1 || stub.revived[0] != "alice" {
		t.Fatalf("revived = %v, want [alice]", stub.revived)
	}
}
