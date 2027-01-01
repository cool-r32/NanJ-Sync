package app

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/store"
)

// loginSessionCookie は /login の GET で CSRF cookie を取得し、POST /login で
// 有効なセッション Cookie を発行して返すテストヘルパー。
func loginSessionCookie(t *testing.T, srv *Server, username, password string) *http.Cookie {
	t.Helper()
	h := srv.handler()

	getReq := httptest.NewRequest(http.MethodGet, "http://example.local/login", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /login = %d, want 200: %s", getRec.Code, getRec.Body.String())
	}
	var csrf string
	for _, c := range getRec.Result().Cookies() {
		if c.Name == csrfCookieName {
			csrf = c.Value
		}
	}
	if csrf == "" {
		t.Fatalf("GET /login did not issue CSRF cookie")
	}

	form := url.Values{
		"username": {username},
		"password": {password},
		"csrf":     {csrf},
		"next":     {"/"},
	}
	postReq := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /login(%s) = %d, want 303: %s", username, postRec.Code, postRec.Body.String())
	}
	for _, c := range postRec.Result().Cookies() {
		if c.Name == sessionCookieName && c.Value != "" {
			return c
		}
	}
	t.Fatalf("POST /login(%s) did not issue session cookie", username)
	return nil
}

func attachSession(t *testing.T, srv *Server, req *http.Request, username, password string) {
	t.Helper()
	if username == "" {
		return
	}
	req.AddCookie(loginSessionCookie(t, srv, username, password))
}

func attachDefaultSession(t *testing.T, srv *Server, req *http.Request) {
	t.Helper()
	attachSession(t, srv, req, srv.cfg.User, srv.cfg.Password)
}

func TestSanitizeNext(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", "/"},
		{"/", "/"},
		{"/?unread=1", "/?unread=1"},
		{"/settings?message=ok", "/settings?message=ok"},
		{"/thread?url=https%3A%2F%2Fegg.5ch.io%2Ftest%2Fread.cgi%2Fb%2F1%2F", "/thread?url=https%3A%2F%2Fegg.5ch.io%2Ftest%2Fread.cgi%2Fb%2F1%2F"},
		{"//evil.example/", "/"},
		{"///evil.example/", "/"},
		{"/\\evil.example/", "/"},
		{"/./\\evil.example/", "/"},
		{"/../\\evil.example/", "/"},
		{"/a/../\\evil.example/", "/"},
		{"/a/../%5cevil.example/", "/"},
		{"/login", "/"},
		{"/logout", "/"},
		{"https://evil.example/", "/"},
		{"http://evil.example/settings", "/"},
		{"javascript:alert(1)", "/"},
		{"settings", "/"},
		{"/foo\r\nSet-Cookie: a=b", "/"},
	}
	for _, tc := range cases {
		if got := sanitizeNext(tc.raw); got != tc.want {
			t.Errorf("sanitizeNext(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestLoginPageAndCookieFlags(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	// GET /login は固定 light パレットでタブバーなし、CSRF と next を埋め込む。
	req := httptest.NewRequest(http.MethodGet, "http://example.local/login?next=%2Fsettings", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /login = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-theme="light"`,
		`name="next" value="/settings"`,
		`ログインするで`,
		`class="save-button"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /login missing %q", want)
		}
	}
	if strings.Contains(body, `class="tabbar"`) {
		t.Errorf("GET /login should not render tabbar")
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("GET /login Cache-Control = %q, want no-store", got)
	}
	var csrf string
	for _, c := range rec.Result().Cookies() {
		if c.Name == csrfCookieName {
			csrf = c.Value
			if c.SameSite != http.SameSiteStrictMode {
				t.Errorf("CSRF cookie SameSite = %v, want Strict", c.SameSite)
			}
		}
	}
	if csrf == "" {
		t.Fatalf("GET /login missing CSRF cookie")
	}

	// CSRF 無しの POST /login は 403。
	noCSRF := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader("username=user&password=pass"))
	noCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noCSRFRec := httptest.NewRecorder()
	h.ServeHTTP(noCSRFRec, noCSRF)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("POST /login without CSRF = %d, want 403", noCSRFRec.Code)
	}

	// TLS 時の POST /login 成功で Cookie 属性（HttpOnly, Lax, Secure, MaxAge）が正しく付く。
	form := url.Values{"username": {"alice"}, "password": {"alice-pass"}, "csrf": {csrf}, "next": {"/settings"}}
	loginReq := httptest.NewRequest(http.MethodPost, "https://example.local/login", strings.NewReader(form.Encode()))
	loginReq.TLS = &tls.ConnectionState{}
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /login = %d, want 303: %s", loginRec.Code, loginRec.Body.String())
	}
	if loc := loginRec.Header().Get("Location"); loc != "/settings" {
		t.Fatalf("POST /login Location = %q, want /settings", loc)
	}
	var sessCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatalf("POST /login did not set %s cookie", sessionCookieName)
	}
	if !sessCookie.HttpOnly || !sessCookie.Secure || sessCookie.SameSite != http.SameSiteLaxMode || sessCookie.Path != "/" {
		t.Errorf("unexpected cookie attrs: %+v", sessCookie)
	}
	if wantMaxAge := int(store.SessionTTL / time.Second); sessCookie.MaxAge != wantMaxAge {
		t.Errorf("MaxAge = %d, want %d", sessCookie.MaxAge, wantMaxAge)
	}

	// 既に有効なセッションがある状態で GET /login すると "/" へ 303。
	already := httptest.NewRequest(http.MethodGet, "http://example.local/login", nil)
	already.AddCookie(sessCookie)
	alreadyRec := httptest.NewRecorder()
	h.ServeHTTP(alreadyRec, already)
	if alreadyRec.Code != http.StatusSeeOther || alreadyRec.Header().Get("Location") != "/" {
		t.Fatalf("logged-in GET /login = %d Location=%q, want 303 /", alreadyRec.Code, alreadyRec.Header().Get("Location"))
	}

	// 外部 URL の next は "/" へ倒れる。
	evilForm := url.Values{"username": {"alice"}, "password": {"alice-pass"}, "csrf": {csrf}, "next": {"//evil.example/"}}
	evilReq := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(evilForm.Encode()))
	evilReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	evilReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
	evilRec := httptest.NewRecorder()
	h.ServeHTTP(evilRec, evilReq)
	if evilRec.Code != http.StatusSeeOther || evilRec.Header().Get("Location") != "/" {
		t.Fatalf("evil next login = %d Location=%q, want 303 /", evilRec.Code, evilRec.Header().Get("Location"))
	}
}

func TestLoginFailureNoWWWAuthenticateAndRateLimit(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	// 環境変数ユーザーが未設定のサーバーでは、空ユーザー/パスワードで環境変数経路を通さない。
	emptyEnvSrv := New(config.Config{DailyLimit: 99}, srv.store)
	emptyForm := url.Values{"username": {""}, "password": {""}, "csrf": {"tok"}, "next": {"/"}}
	emptyReq := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(emptyForm.Encode()))
	emptyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	emptyReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	emptyRec := httptest.NewRecorder()
	emptyEnvSrv.handler().ServeHTTP(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusUnauthorized {
		t.Fatalf("empty env user login = %d, want 401", emptyRec.Code)
	}

	// 失敗は 401、WWW-Authenticate なし、汎用エラー文言、レート制限に記録される。
	for i := 0; i < authFailMaxPerWindow; i++ {
		form := url.Values{"username": {"alice"}, "password": {"wrong"}, "csrf": {"tok"}, "next": {"/settings"}}
		req := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(form.Encode()))
		req.RemoteAddr = "[2001:db8:1111:2222::1]:1234"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
		if got := rec.Header().Get("WWW-Authenticate"); got != "" {
			t.Fatalf("login failure returned WWW-Authenticate=%q", got)
		}
		if !strings.Contains(rec.Body.String(), loginErrorMessage) {
			t.Fatalf("login failure body missing %q", loginErrorMessage)
		}
	}

	// 上限到達後は正しい資格でも同一 /64 から 429。
	form := url.Values{"username": {"user"}, "password": {"pass"}, "csrf": {"tok"}, "next": {"/"}}
	req := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(form.Encode()))
	req.RemoteAddr = "[2001:db8:1111:2222::99]:5678"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited login status = %d, want 429", rec.Code)
	}
}

func TestLogoutDeletesSessionAndRequiresPostAndCSRF(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	sess := loginSessionCookie(t, srv, "alice", "alice-pass")

	// GET /logout は 405。
	getReq := httptest.NewRequest(http.MethodGet, "http://example.local/logout", nil)
	getReq.AddCookie(sess)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /logout = %d, want 405", getRec.Code)
	}

	// CSRF 無し POST /logout は 403、セッションは生きている。
	noCSRF := httptest.NewRequest(http.MethodPost, "http://example.local/logout", nil)
	noCSRF.AddCookie(sess)
	noCSRFRec := httptest.NewRecorder()
	h.ServeHTTP(noCSRFRec, noCSRF)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("POST /logout without CSRF = %d, want 403", noCSRFRec.Code)
	}
	if _, ok, _ := srv.store.GetSession(context.Background(), sess.Value); !ok {
		t.Fatalf("session deleted despite CSRF failure")
	}

	// 正常ログオフはセッションを削除し Cookie を失効させて /login へ 303。
	outReq := httptest.NewRequest(http.MethodPost, "http://example.local/logout", strings.NewReader("csrf=tok"))
	outReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	outReq.AddCookie(sess)
	outReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	outRec := httptest.NewRecorder()
	h.ServeHTTP(outRec, outReq)
	if outRec.Code != http.StatusSeeOther || outRec.Header().Get("Location") != "/login" {
		t.Fatalf("POST /logout = %d Location=%q, want 303 /login", outRec.Code, outRec.Header().Get("Location"))
	}
	if _, ok, _ := srv.store.GetSession(context.Background(), sess.Value); ok {
		t.Fatalf("session survived logout")
	}
	var cleared *http.Cookie
	for _, c := range outRec.Result().Cookies() {
		if c.Name == sessionCookieName {
			cleared = c
		}
	}
	if cleared == nil || cleared.MaxAge >= 0 || cleared.Value != "" {
		t.Fatalf("logout did not clear session cookie: %+v", cleared)
	}
}

func TestAuthenticateSessionBehavior(t *testing.T) {
	srv := multiUserServer(t)

	// Basic 認証ヘッダがあってもセッション無しなら拒否される。
	navReq := httptest.NewRequest(http.MethodGet, "http://example.local/settings?foo=bar", nil)
	navReq.Header.Set("Sec-Fetch-Mode", "navigate")
	navReq.Header.Set("Authorization", basicAuth("user", "pass"))
	navRec := httptest.NewRecorder()
	if _, ok := srv.authenticateSession(navRec, navReq); ok {
		t.Fatalf("authenticateSession accepted Basic auth without session cookie")
	}
	if navRec.Code != http.StatusSeeOther || navRec.Header().Get("Location") != "/login?next=%2Fsettings%3Ffoo%3Dbar" {
		t.Fatalf("navigate unauth = %d Location=%q", navRec.Code, navRec.Header().Get("Location"))
	}
	if got := navRec.Header().Get("WWW-Authenticate"); got != "" {
		t.Fatalf("authenticateSession set WWW-Authenticate=%q", got)
	}

	// fetch の GET や POST はリダイレクトではなく 401。
	fetchReq := httptest.NewRequest(http.MethodGet, "http://example.local/settings/theme", nil)
	fetchReq.Header.Set("Authorization", basicAuth("user", "pass"))
	fetchRec := httptest.NewRecorder()
	if _, ok := srv.authenticateSession(fetchRec, fetchReq); ok {
		t.Fatalf("authenticateSession accepted Basic auth on fetch GET")
	}
	if fetchRec.Code != http.StatusUnauthorized || fetchRec.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("fetch GET unauth = %d WWW-Authenticate=%q", fetchRec.Code, fetchRec.Header().Get("WWW-Authenticate"))
	}

	postReq := httptest.NewRequest(http.MethodPost, "http://example.local/settings", nil)
	postReq.Header.Set("Sec-Fetch-Mode", "navigate")
	postRec := httptest.NewRecorder()
	if _, ok := srv.authenticateSession(postRec, postReq); ok {
		t.Fatalf("authenticateSession accepted unauth POST")
	}
	if postRec.Code != http.StatusUnauthorized {
		t.Fatalf("POST unauth = %d, want 401", postRec.Code)
	}

	// 環境変数管理者 bob は管理者として解決され、DB の is_admin=1 ユーザーは一般扱いになること。
	bobSess := loginSessionCookie(t, srv, "bob", "bob-pass")
	checkReq := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	checkReq.AddCookie(bobSess)
	if _, ok := srv.authenticateSession(httptest.NewRecorder(), checkReq); !ok || !isAdminFromContext(checkReq.Context()) {
		t.Fatalf("env admin bob should be admin")
	}
	if err := srv.store.CreateUser(context.Background(), "dbadmin", "dbadmin-pass", true); err != nil {
		t.Fatalf("create dbadmin: %v", err)
	}
	dbAdminSess := loginSessionCookie(t, srv, "dbadmin", "dbadmin-pass")
	checkReq2 := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	checkReq2.AddCookie(dbAdminSess)
	if _, ok := srv.authenticateSession(httptest.NewRecorder(), checkReq2); !ok || isAdminFromContext(checkReq2.Context()) {
		t.Fatalf("DB user with is_admin=1 must not be treated as admin")
	}

	// 削除されたユーザーのセッションは無効になること。
	aliceSess := loginSessionCookie(t, srv, "alice", "alice-pass")
	if err := srv.store.DeleteUser(context.Background(), "alice"); err != nil {
		t.Fatalf("delete alice: %v", err)
	}
	delReq := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	delReq.AddCookie(aliceSess)
	delRec := httptest.NewRecorder()
	if _, ok := srv.authenticateSession(delRec, delReq); ok || delRec.Code != http.StatusUnauthorized {
		t.Fatalf("deleted user session accepted: ok=%v code=%d", ok, delRec.Code)
	}
}

func TestWebUIUnauthenticatedAndBasicAuthRejected(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	// 未ログインおよび有効な Basic 資格情報付き（セッションなし）の navigate GET は
	// すべて /login?next=... へ 303 リダイレクトされ、WWW-Authenticate を返さない。
	navPaths := []string{
		"/",
		"/?unread=1",
		"/settings",
		"/boards",
		"/trash",
		"/history",
		"/settings/users",
		"/unread",
	}
	for _, path := range navPaths {
		for _, withBasic := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodGet, "http://example.local"+path, nil)
			req.Header.Set("Sec-Fetch-Mode", "navigate")
			if withBasic {
				req.SetBasicAuth("user", "pass")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			wantLoc := "/login?next=" + url.QueryEscape(path)
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != wantLoc {
				t.Errorf("navigate GET %s (basic=%v) = %d Location=%q, want 303 %q",
					path, withBasic, rec.Code, rec.Header().Get("Location"), wantLoc)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "" {
				t.Errorf("navigate GET %s (basic=%v) returned WWW-Authenticate=%q", path, withBasic, got)
			}
		}
	}

	// fetch GET や POST は未ログイン・Basic 付きともに 401（WWW-Authenticate なし）。
	fetchPaths := []string{
		"/",
		"/settings/theme",
		"/threads/check-fresh/status",
		"/threads/summarize/status?job_id=abc",
		"/thumb?url=" + url.QueryEscape("https://example.com/a.png"),
	}
	for _, path := range fetchPaths {
		for _, withBasic := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodGet, "http://example.local"+path, nil)
			if withBasic {
				req.SetBasicAuth("user", "pass")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("fetch GET %s (basic=%v) = %d, want 401", path, withBasic, rec.Code)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "" {
				t.Errorf("fetch GET %s (basic=%v) returned WWW-Authenticate=%q", path, withBasic, got)
			}
		}
	}
	for _, path := range []string{"/settings", "/threads/delete"} {
		for _, withBasic := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodPost, "http://example.local"+path, strings.NewReader("csrf=tok"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
			if withBasic {
				req.SetBasicAuth("user", "pass")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("POST %s (basic=%v) = %d, want 401", path, withBasic, rec.Code)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "" {
				t.Errorf("POST %s (basic=%v) returned WWW-Authenticate=%q", path, withBasic, got)
			}
		}
	}

	// /healthz は無認証のまま 200。
	healthReq := httptest.NewRequest(http.MethodGet, "http://example.local/healthz", nil)
	healthRec := httptest.NewRecorder()
	h.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK {
		t.Errorf("GET /healthz = %d, want 200", healthRec.Code)
	}
}

func TestWebUILoginScreensLogoutAndUserSwitch(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	// 1. 管理者 user でログインして主要全画面が 200 で開けること。
	userSess := loginSessionCookie(t, srv, "user", "pass")
	for _, path := range []string{"/", "/?unread=1", "/boards", "/trash", "/history", "/settings", "/settings/users"} {
		req := httptest.NewRequest(http.MethodGet, "http://example.local"+path, nil)
		req.AddCookie(userSess)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("user GET %s = %d, want 200: %s", path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, want := range []string{`<header class="app-header">`, `action="/logout"`, `ログオフやで`, `name="csrf"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", path, want)
			}
		}
		if path == "/settings" {
			for _, unwanted := range []string{`アカウントやで`, `ログオフするで`, "button.sub {\n      padding: 10px 18px;"} {
				if strings.Contains(body, unwanted) {
					t.Errorf("settings page should no longer contain %q", unwanted)
				}
			}
			if strings.Contains(rawSettingsPageTmpl, "button.sub") {
				t.Errorf("raw settings template should no longer contain page-local button.sub rule")
			}
		}
	}

	// 2. ログオフ後は同じセッション Cookie では弾かれること。
	outReq := httptest.NewRequest(http.MethodPost, "http://example.local/logout", strings.NewReader("csrf=tok"))
	outReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	outReq.AddCookie(userSess)
	outReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	outRec := httptest.NewRecorder()
	h.ServeHTTP(outRec, outReq)
	if outRec.Code != http.StatusSeeOther || outRec.Header().Get("Location") != "/login" {
		t.Fatalf("logout = %d Location=%q, want 303 /login", outRec.Code, outRec.Header().Get("Location"))
	}
	reReq := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	reReq.Header.Set("Sec-Fetch-Mode", "navigate")
	reReq.AddCookie(userSess)
	reRec := httptest.NewRecorder()
	h.ServeHTTP(reRec, reReq)
	if reRec.Code != http.StatusSeeOther || reRec.Header().Get("Location") != "/login?next=%2F" {
		t.Fatalf("post-logout GET / = %d Location=%q, want 303 /login?next=%%2F", reRec.Code, reRec.Header().Get("Location"))
	}

	// 3. 一般ユーザー alice に切り替えると一覧に alice が出て、ユーザー管理は 403。
	aliceSess := loginSessionCookie(t, srv, "alice", "alice-pass")
	aliceHome := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	aliceHome.AddCookie(aliceSess)
	aliceHomeRec := httptest.NewRecorder()
	h.ServeHTTP(aliceHomeRec, aliceHome)
	if aliceHomeRec.Code != http.StatusOK || !strings.Contains(aliceHomeRec.Body.String(), `data-username="alice"`) {
		t.Fatalf("alice home unexpected: code=%d", aliceHomeRec.Code)
	}
	aliceUsers := httptest.NewRequest(http.MethodGet, "http://example.local/settings/users", nil)
	aliceUsers.AddCookie(aliceSess)
	aliceUsersRec := httptest.NewRecorder()
	h.ServeHTTP(aliceUsersRec, aliceUsers)
	if aliceUsersRec.Code != http.StatusForbidden {
		t.Fatalf("alice GET /settings/users = %d, want 403", aliceUsersRec.Code)
	}

	// 4. 管理者 bob に切り替えるとユーザー管理が 200。
	bobSess := loginSessionCookie(t, srv, "bob", "bob-pass")
	bobUsers := httptest.NewRequest(http.MethodGet, "http://example.local/settings/users", nil)
	bobUsers.AddCookie(bobSess)
	bobUsersRec := httptest.NewRecorder()
	h.ServeHTTP(bobUsersRec, bobUsers)
	if bobUsersRec.Code != http.StatusOK {
		t.Fatalf("bob GET /settings/users = %d, want 200", bobUsersRec.Code)
	}
}

func TestSessionRevokedByAdminActionsAndDemotionImmediate(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	if err := srv.store.CreateUser(context.Background(), "carol", "carol-pass", true); err != nil {
		t.Fatalf("CreateUser carol: %v", err)
	}
	bobSess := loginSessionCookie(t, srv, "bob", "bob-pass")
	aliceSess := loginSessionCookie(t, srv, "alice", "alice-pass")
	carolSess := loginSessionCookie(t, srv, "carol", "carol-pass")

	postAdmin := func(form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		form.Set("csrf", "tok")
		req := httptest.NewRequest(http.MethodPost, "http://example.local/settings/users", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(bobSess)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// パスワード変更で alice の既存セッションが即座に無効化されること。
	if rec := postAdmin(url.Values{"action": {"password"}, "username": {"alice"}, "password": {"A9#mP2$vL7@q"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("password change = %d, want 303", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	req.AddCookie(aliceSess)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("alice old session after password change = %d, want 401", rec.Code)
	}

	// DB 側で is_admin=1 でも carol は一般ユーザー扱いで /settings/users は 403、/ は 200。
	cuReq := httptest.NewRequest(http.MethodGet, "http://example.local/settings/users", nil)
	cuReq.AddCookie(carolSess)
	cuRec := httptest.NewRecorder()
	h.ServeHTTP(cuRec, cuReq)
	if cuRec.Code != http.StatusForbidden {
		t.Fatalf("db is_admin=1 carol GET /settings/users = %d, want 403", cuRec.Code)
	}
	chReq := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	chReq.AddCookie(carolSess)
	chRec := httptest.NewRecorder()
	h.ServeHTTP(chRec, chReq)
	if chRec.Code != http.StatusOK {
		t.Fatalf("carol GET / = %d, want 200", chRec.Code)
	}

	// ユーザー削除で carol の既存セッションが即座に無効化されること。
	if rec := postAdmin(url.Values{"action": {"delete"}, "username": {"carol"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete carol = %d, want 303", rec.Code)
	}
	cdReq := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	cdReq.AddCookie(carolSess)
	cdRec := httptest.NewRecorder()
	h.ServeHTTP(cdRec, cdReq)
	if cdRec.Code != http.StatusUnauthorized {
		t.Fatalf("deleted carol old session = %d, want 401", cdRec.Code)
	}
}

func TestSyncAPIRoundTripStillWorksWithBasicAuth(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	for _, tc := range []struct {
		name     string
		path     string
		username string
		password string
		body     string
		wantSub  string
	}{
		{
			name:     "env user legacy /api/sync",
			path:     "/api/sync",
			username: "user",
			password: "pass",
			body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="0" client_id="0" client_name="ChMate" client_version="0.8.10" os="Android">
  <thread_group category="favorite">
    <dir name="★">
      <thread url="https://egg.5ch.io/test/read.cgi/software/1740123456/" title="sync test" read="2" now="2" count="5"/>
    </dir>
  </thread_group>
</sync2ch_request>`,
			wantSub: `read="2" now="2" count="5"`,
		},
		{
			name:     "db user /api/sync3",
			path:     "/api/sync3",
			username: "alice",
			password: "alice-pass",
			body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="0" client_id="0" client_name="Siki" client_version="1.0" os="Windows">
  <entities>
    <th id="1" url="https://egg.5ch.io/test/read.cgi/software/1740123999/" title="alice sync" read="3" now="3" count="10"/>
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★" id_list="1"/>
  </thread_group>
</sync2ch_request>`,
			wantSub: `read="3" now="3" count="10"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://example.local"+tc.path, strings.NewReader(tc.body))
			req.SetBasicAuth(tc.username, tc.password)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST %s = %d, want 200: %s", tc.path, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantSub) {
				t.Fatalf("POST %s response missing %q: %s", tc.path, tc.wantSub, rec.Body.String())
			}
			// 未読数（count - read）が DB に保持されていること。
			threads, err := srv.store.ListThreads(context.Background(), tc.username)
			if err != nil || len(threads) != 1 || threads[0].Unread() != threads[0].Count-threads[0].Read {
				t.Fatalf("stored threads for %s = %+v, err=%v", tc.username, threads, err)
			}
		})
	}
}

func TestAuthenticateSessionNavigationAcceptHeader(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	// (a) Sec-Fetch-Mode 無しでも Accept に text/html を含む GET は /login へ 303（Basic 付きでも同様）。
	navCases := []struct {
		name      string
		path      string
		accept    string
		withBasic bool
		wantLoc   string
	}{
		{"root browser accept", "/", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", false, "/login?next=%2F"},
		{"settings query uppercase accept", "/settings?foo=bar", "TEXT/HTML", false, "/login?next=%2Fsettings%3Ffoo%3Dbar"},
		{"root accept with basic", "/", "text/html", true, "/login?next=%2F"},
	}
	for _, tc := range navCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://example.local"+tc.path, nil)
			req.Header.Set("Accept", tc.accept)
			if tc.withBasic {
				req.SetBasicAuth("user", "pass")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != tc.wantLoc {
				t.Fatalf("GET %s (Accept=%q, basic=%v) = %d Location=%q, want 303 %q",
					tc.path, tc.accept, tc.withBasic, rec.Code, rec.Header().Get("Location"), tc.wantLoc)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "" {
				t.Fatalf("GET %s returned WWW-Authenticate=%q", tc.path, got)
			}
		})
	}

	// (b) Accept に text/html を含まない GET や、POST（Accept: text/html でも）は従来どおり 401。
	fetchCases := []struct {
		name   string
		method string
		path   string
		accept string
	}{
		{"root wildcard", http.MethodGet, "/", "*/*"},
		{"root json", http.MethodGet, "/", "application/json"},
		{"root image", http.MethodGet, "/", "image/webp,*/*"},
		{"theme wildcard", http.MethodGet, "/settings/theme", "*/*"},
		{"theme json", http.MethodGet, "/settings/theme", "application/json"},
		{"theme image", http.MethodGet, "/settings/theme", "image/webp,*/*"},
		{"post with html accept", http.MethodPost, "/settings", "text/html"},
	}
	for _, tc := range fetchCases {
		t.Run(tc.name, func(t *testing.T) {
			var body *strings.Reader
			if tc.method == http.MethodPost {
				body = strings.NewReader("csrf=tok")
			} else {
				body = strings.NewReader("")
			}
			req := httptest.NewRequest(tc.method, "http://example.local"+tc.path, body)
			req.Header.Set("Accept", tc.accept)
			if tc.method == http.MethodPost {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s (Accept=%q) = %d, want 401", tc.method, tc.path, tc.accept, rec.Code)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "" {
				t.Fatalf("%s %s returned WWW-Authenticate=%q", tc.method, tc.path, got)
			}
		})
	}

	// (c) 既存の Sec-Fetch-Mode: navigate（Accept 無し）は引き続き 303。
	t.Run("sec-fetch-mode navigate without accept", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?next=%2F" {
			t.Fatalf("navigate GET / = %d Location=%q, want 303 /login?next=%%2F", rec.Code, rec.Header().Get("Location"))
		}
		if got := rec.Header().Get("WWW-Authenticate"); got != "" {
			t.Fatalf("navigate GET / returned WWW-Authenticate=%q", got)
		}
	})
}

func TestLoginPageMailFeatureLinks(t *testing.T) {
	// SMTP 未設定時はログイン画面に新規登録・パスワード再設定の導線を出さない。
	srvNoMail := multiUserServer(t)
	req := httptest.NewRequest(http.MethodGet, "http://example.local/login", nil)
	rec := httptest.NewRecorder()
	srvNoMail.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /login (no mail) = %d", rec.Code)
	}
	for _, hidden := range []string{"新規登録はこちら", "パスワードを忘れた場合", `href="/signup"`, `href="/password-reset"`} {
		if strings.Contains(rec.Body.String(), hidden) {
			t.Errorf("GET /login (no mail) should hide %q", hidden)
		}
	}

	// SMTP 設定時は導線 2 本を表示する（GET /login およびログイン失敗再描画の両方）。
	srvWithMail, _ := newMailEnabledServer(t)
	h := srvWithMail.handler()
	req2 := httptest.NewRequest(http.MethodGet, "http://example.local/login", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET /login (with mail) = %d", rec2.Code)
	}
	for _, want := range []string{`<a href="/signup">新規登録はこちら</a>`, `<a href="/password-reset">パスワードを忘れた場合</a>`} {
		if !strings.Contains(rec2.Body.String(), want) {
			t.Errorf("GET /login (with mail) missing %q", want)
		}
	}

	failForm := url.Values{"username": {"alice"}, "password": {"wrong"}, "csrf": {"tok"}, "next": {"/"}}
	failReq := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(failForm.Encode()))
	failReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	failReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	failRec := httptest.NewRecorder()
	h.ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /login fail = %d, want 401", failRec.Code)
	}
	for _, want := range []string{`<a href="/signup">新規登録はこちら</a>`, `<a href="/password-reset">パスワードを忘れた場合</a>`} {
		if !strings.Contains(failRec.Body.String(), want) {
			t.Errorf("failed POST /login (with mail) missing %q", want)
		}
	}
}
