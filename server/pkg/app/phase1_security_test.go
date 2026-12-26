package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/store"
)

func TestHandleSyncRejectsCrossSiteAndOversizedGzip(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	cfg := config.Config{User: "admin", Password: "secret", DailyLimit: -1}
	srv := New(cfg, st)
	h := srv.handler()

	// Cross-site Sec-Fetch-Site は 403
	req := httptest.NewRequest(http.MethodPost, "http://example.local/api/sync", strings.NewReader(`<sync2ch_request sync_number="0"/>`))
	req.SetBasicAuth("admin", "secret")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site /api/sync status = %d, want 403", rec.Code)
	}

	// クロスオリジン Origin は 403
	req = httptest.NewRequest(http.MethodPost, "http://example.local/api/sync", strings.NewReader(`<sync2ch_request sync_number="0"/>`))
	req.SetBasicAuth("admin", "secret")
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin /api/sync status = %d, want 403", rec.Code)
	}

	// Gzip 展開サイズが 32 MiB 超なら 413
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	zeros := make([]byte, 1<<20)
	for i := 0; i < 33; i++ {
		_, _ = gw.Write(zeros)
	}
	_ = gw.Close()
	req = httptest.NewRequest(http.MethodPost, "http://example.local/api/sync", bytes.NewReader(gzBuf.Bytes()))
	req.SetBasicAuth("admin", "secret")
	req.Header.Set("Content-Encoding", "gzip")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("gzip bomb status = %d, want 413", rec.Code)
	}
}

func TestCSRFRejectsMultipartBeforeAuth(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	srv := New(config.Config{User: "admin", Password: "secret"}, st)
	req := httptest.NewRequest(http.MethodPost, "http://example.local/settings", strings.NewReader("--b--\r\n"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	rec := httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("multipart POST status = %d, want 415", rec.Code)
	}
}

func TestUsersCreateCaseCollisionDoesNotDeleteExistingJar(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.CreateUser(ctx, "admin", "secret", true); err != nil {
		t.Fatalf("CreateUser admin: %v", err)
	}
	if err := st.CreateUser(ctx, "alice", "pw", false); err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}

	cfg := config.Config{
		User:           "admin",
		Password:       "secret",
		PostCookiePath: filepath.Join(dir, "post_cookies.json"),
	}
	aliceJar := cfg.PostCookiePathFor("alice")
	if err := os.WriteFile(aliceJar, []byte(`{"cookies":[]}`), 0o600); err != nil {
		t.Fatalf("WriteFile jar: %v", err)
	}

	srv := New(cfg, st)
	h := srv.handler()

	// 初回 GET /settings/users で Set-Cookie が1回だけ発行されること (L2)
	adminSess := loginSessionCookie(t, srv, "admin", "secret")
	getReq := httptest.NewRequest(http.MethodGet, "http://example.local/settings/users", nil)
	getReq.AddCookie(adminSess)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if got := len(getRec.Result().Cookies()); got != 1 {
		t.Fatalf("Set-Cookie count = %d, want 1", got)
	}
	tok := getRec.Result().Cookies()[0].Value

	// "Alice" (大文字小文字衝突) の作成を試みても alice の jar が消えないこと (M2)
	form := url.Values{"action": {"create"}, "username": {"Alice"}, "password": {"pw2"}, "csrf": {tok}}
	postReq := httptest.NewRequest(http.MethodPost, "http://example.local/settings/users", strings.NewReader(form.Encode()))
	postReq.AddCookie(adminSess)
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: tok})
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if _, err := os.Stat(aliceJar); err != nil {
		t.Fatalf("existing user's cookie jar was deleted on collision: %v", err)
	}
}

func TestExtractExtraGroupsSelfClosingFavorite(t *testing.T) {
	xmlBody := `<sync2ch_request sync_number="1"><thread_group category="favorite" /><thread_group category='label'><dir name="x"/></thread_group></sync2ch_request>`
	got := extractExtraGroups([]byte(xmlBody))
	if !strings.Contains(got, `category='label'`) || strings.Contains(got, `category="favorite"`) {
		t.Fatalf("extractExtraGroups = %q, want only label group", got)
	}
}

func TestSuperAdminRateLimitedAndIPv6PrefixCap(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	srv := New(config.Config{User: "admin", Password: "secret"}, st)
	h := srv.handler()

	// 同一 /64 プレフィックス内の別 /128 から 30 回失敗するとレート制限されること (同期 API Basic 認証)
	for i := 0; i < authFailMaxPerWindow; i++ {
		req := httptest.NewRequest(http.MethodPost, "http://example.local/api/sync", strings.NewReader(`<sync2ch_request sync_number="0"/>`))
		req.RemoteAddr = "[2001:db8:abcd:1234::1]:12345"
		req.SetBasicAuth("admin", "wrong")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
	}
	// スーパー管理者の正しい資格であっても同一 /64 からは 429 で遮断されること
	req := httptest.NewRequest(http.MethodPost, "http://example.local/api/sync", strings.NewReader(`<sync2ch_request sync_number="0"/>`))
	req.RemoteAddr = "[2001:db8:abcd:1234::99]:54321"
	req.SetBasicAuth("admin", "secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited super-admin status = %d, want 429", rec.Code)
	}

	// authFails マップが authFailMaxBuckets を超えて膨張しないこと
	for i := 0; i < authFailMaxBuckets+50; i++ {
		srv.recordAuthFailure(fmt.Sprintf("198.51.100.%d_%d", i%256, i))
	}
	srv.authFail.mu.Lock()
	n := len(srv.authFail.fails)
	srv.authFail.mu.Unlock()
	if n > authFailMaxBuckets {
		t.Fatalf("authFails size = %d, want <= %d", n, authFailMaxBuckets)
	}
}

func TestNGAddReturnToRejectsUserinfo(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	srv := New(config.Config{User: "admin", Password: "secret"}, st)
	h := srv.handler()

	adminSess := loginSessionCookie(t, srv, "admin", "secret")
	getReq := httptest.NewRequest(http.MethodGet, "http://example.local/settings", nil)
	getReq.AddCookie(adminSess)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	tok := getRec.Result().Cookies()[0].Value

	form := url.Values{
		"kind":      {"word"},
		"value":     {"spam"},
		"return_to": {"//evil@/thread?url=https://egg.5ch.io/test/read.cgi/b/1/"},
		"csrf":      {tok},
	}
	postReq := httptest.NewRequest(http.MethodPost, "http://example.local/settings/ng/add", strings.NewReader(form.Encode()))
	postReq.AddCookie(adminSess)
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: tok})
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	loc := postRec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/settings?") {
		t.Fatalf("unsafe return_to was accepted: Location=%q", loc)
	}
}

func TestSecurityHeadersAppliedToAllResponses(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hdr.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	srv := New(config.Config{User: "admin", Password: "secret"}, st)
	h := srv.handler()

	adminSess := loginSessionCookie(t, srv, "admin", "secret")
	for _, path := range []string{"/healthz", "/login", "/", "/settings"} {
		req := httptest.NewRequest(http.MethodGet, "http://example.local"+path, nil)
		req.AddCookie(adminSess)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options = %q, want nosniff", path, got)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s: X-Frame-Options = %q, want DENY", path, got)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s: Referrer-Policy = %q, want no-referrer", path, got)
		}
	}
}
