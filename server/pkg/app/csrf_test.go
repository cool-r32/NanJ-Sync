package app

// WishList 06 決定事項15: CSRF 対策を全経路に適用する。全 POST は
// トークン必須、GET の副作用 (既読進行・表示モード保存) は
// 同一オリジン遷移時のみ、同期 API は対象外とする。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

// 全 POST エンドポイントが、トークン無しだと 403 になり、
// cookie + フォーム欄 (or ヘッダ) が揃えば通る。
func TestCSRFRequiredOnAllPosts(t *testing.T) {
	srv := multiUserServer(t)
	handler := srv.handler()
	paths := []string{
		"/login",
		"/logout",
		"/signup",
		"/signup/verify",
		"/signup/password",
		"/password-reset",
		"/password-reset/complete",
		"/settings",
		"/settings/email",
		"/settings/email/verify",
		"/settings/withdraw",
		"/withdraw/confirm",
		"/settings/users",
		"/threads/check-fresh",
		"/threads/check-fresh-one",
		"/threads/viewed",
		"/threads/post",
		"/threads/post/confirm",
		"/threads/add",
		"/threads/delete",
		"/threads/star",
		"/threads/folder/move",
		"/threads/folder/delete",
		"/threads/show-archived",
		"/threads/update",
		"/threads/restore",
		"/threads/purge",
	}
	aliceSess := loginSessionCookie(t, srv, "alice", "alice-pass")
	for _, path := range paths {
		// トークン無し POST は 403 (認証済みでも同様)。
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(""))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(aliceSess)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("POST %s without CSRF = %d, want 403", path, rec.Code)
		}
		// cookie とフォーム欄が一致すれば CSRF では弾かれない
		// (ハンドラ側の検証で 400 等になるのは構わない)。
		req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(url.Values{"csrf": {"test-token"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(aliceSess)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "test-token"})
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "CSRF") {
			t.Errorf("POST %s with CSRF form token rejected: %d %s", path, rec.Code, rec.Body.String())
		}
		// ヘッダ提示でも通る (JS fetch 用)。
		req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(""))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(aliceSess)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "test-token"})
		req.Header.Set(csrfHeaderName, "test-token")
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "CSRF") {
			t.Errorf("POST %s with CSRF header rejected: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	// 同期 API は専ブラ用で対象外: トークン無しでも CSRF では
	// 弾かれない。
	for _, path := range []string{"/api/sync", "/api/sync1", "/api/sync3"} {
		req := basicAuthedRequest(http.MethodPost, path, "alice", "alice-pass", url.Values{})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusForbidden {
			t.Errorf("POST %s without CSRF = 403, want sync API exempt", path)
		}
	}
}

// GET ページではトークン cookie が発行され、フォームに
// hidden 欄として埋め込まれる。
func TestCSRFTokenIssuedAndEmbedded(t *testing.T) {
	srv := multiUserServer(t)
	handler := srv.handler()
	req := usersAuthedRequest(t, srv, http.MethodGet, "/settings", "alice", "alice-pass", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d, want 200", rec.Code)
	}
	var token string
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == csrfCookieName {
			token = cookie.Value
			if cookie.Path != "/" {
				t.Errorf("csrf cookie Path = %q, want /", cookie.Path)
			}
			if cookie.HttpOnly {
				t.Errorf("csrf cookie HttpOnly, want readable by JS")
			}
		}
	}
	if token == "" {
		t.Fatalf("no CSRF cookie issued on GET")
	}
	if !strings.Contains(rec.Body.String(), `name="csrf" value="`+token+`"`) {
		t.Errorf("settings form does not embed the CSRF token")
	}
}

func TestSameOriginRequest(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		target  string
		cookie  string
		want    bool
	}{
		{"same-origin", map[string]string{"Sec-Fetch-Site": "same-origin"}, "/thread", "", true},
		{"same-site", map[string]string{"Sec-Fetch-Site": "same-site"}, "/thread", "", true},
		{"none (bookmark)", map[string]string{"Sec-Fetch-Site": "none"}, "/thread", "", true},
		{"cross-site img", map[string]string{"Sec-Fetch-Site": "cross-site"}, "/thread", "", false},
		{"no header, no referer", nil, "/thread", "", true},
		{"no header, same referer", map[string]string{"Referer": "http://example.com/"}, "/thread", "", true},
		{"no header, cross referer", map[string]string{"Referer": "http://evil.example/"}, "/thread", "", false},
		{"cross-site but csrf query", map[string]string{"Sec-Fetch-Site": "cross-site"}, "/thread?csrf=tok", "tok", true},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.target, nil)
		for k, v := range tc.headers {
			req.Header.Set(k, v)
		}
		if tc.cookie != "" {
			req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: tc.cookie})
		}
		if got := sameOriginRequest(req); got != tc.want {
			t.Errorf("%s: sameOriginRequest = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// cross-site の GET (他サイトの <img> 等) では既読も表示モードも
// 進まない。同一オリジン遷移では従来通り進む。
func TestThreadViewCrossSiteGetHasNoSideEffects(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	seedViewerThread(t, srv) // 既読2 / レス5件

	get := func(headers map[string]string) {
		req := httptest.NewRequest(http.MethodGet,
			"/thread?url="+url.QueryEscape(viewerThreadURL)+"&view=tree", nil)
		attachDefaultSession(t, srv, req)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		srv.handleThreadView(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /thread = %d, want 200", rec.Code)
		}
	}
	readState := func() (int64, bool) {
		record, found, err := st.GetThread(context.Background(), "user", viewerThreadURL)
		if err != nil || !found {
			t.Fatalf("GetThread: found=%v err=%v", found, err)
		}
		tree, err := st.DefaultViewTree(context.Background(), "user")
		if err != nil {
			t.Fatalf("DefaultViewTree: %v", err)
		}
		return record.Read, tree
	}

	// cross-site: 表示は出るが副作用はない。
	get(map[string]string{"Sec-Fetch-Site": "cross-site"})
	if read, tree := readState(); read != 2 || tree {
		t.Fatalf("after cross-site GET: read=%d tree=%v, want read=2 tree=false", read, tree)
	}
	// 同一オリジン: 表示モードが保存される (ツリー表示の
	// 既読は表示報告経由のためここでは進まない)。
	get(map[string]string{"Sec-Fetch-Site": "same-origin"})
	if read, tree := readState(); read != 2 || !tree {
		t.Fatalf("after same-origin GET: read=%d tree=%v, want read=2 tree=true", read, tree)
	}
	// 通常表示の同一オリジン GET は既読を末尾まで進める。
	req := httptest.NewRequest(http.MethodGet,
		"/thread?url="+url.QueryEscape(viewerThreadURL)+"&view=normal", nil)
	attachDefaultSession(t, srv, req)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if read, _ := readState(); read != 5 {
		t.Fatalf("after same-origin normal GET: read=%d, want 5", read)
	}
}
