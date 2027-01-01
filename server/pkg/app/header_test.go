package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/post"
)

type headerTestDat struct {
	res *dat.Result
	err error
}

func (d headerTestDat) Fetch(context.Context, string) (*dat.Result, error) {
	return d.res, d.err
}

func (d headerTestDat) FetchCached(context.Context, string) (*dat.Result, bool, error) {
	return d.res, d.err == nil, d.err
}

func (d headerTestDat) ScanCachedRawByURLs(context.Context, []string, func(dat.Entry) error) error {
	return nil
}

type headerTestSubject struct {
	threads []dat.SubjectThread
	err     error
}

func (s headerTestSubject) FetchSubject(context.Context, string) ([]dat.SubjectThread, error) {
	return s.threads, s.err
}

func (s headerTestSubject) FetchSubjectForBoard(context.Context, dat.Location) ([]dat.SubjectThread, error) {
	return s.threads, s.err
}

type headerTestMenu struct {
	sections []dat.MenuSource
}

func (m headerTestMenu) FetchMenus(context.Context, string) []dat.MenuSource {
	return m.sections
}

func newHeaderTestServer(t *testing.T) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = headerTestDat{res: &dat.Result{
		Thread: &dat.Thread{
			Title: "Header Test Thread",
			Posts: []dat.Post{
				{Number: 1, Name: "名無しさん", Date: "2026/12/01(火) 12:00:00 ID:aaaa1111", Body: "本文やで"},
			},
		},
		Source: dat.SourceDat,
	}}
	srv.subject = headerTestSubject{threads: []dat.SubjectThread{
		{Key: "1740123456", Title: "Header Test Thread", Count: 1},
	}}
	srv.menu = headerTestMenu{sections: []dat.MenuSource{
		{URL: "https://menu.example/bbsmenu.html", Categories: []dat.MenuCategory{
			{Name: "テスト", Boards: []dat.MenuBoard{
				{Name: "ソフトウェア", Location: dat.Location{Scheme: "https", Host: "egg.5ch.io", Board: "software"}},
			}},
		}},
	}}
	srv.poster.factory = func(string) (threadPoster, error) {
		return &stubPoster{}, nil
	}
	if _, err := st.AddThread(context.Background(), "user", "https://egg.5ch.io/test/read.cgi/software/1740123456/", "Header Test Thread", "★", 1); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	return srv
}

func TestAppHeaderHTML(t *testing.T) {
	got := string(appHeaderHTML(`<script>"u"</script>`, `tok&"1"`))
	for _, want := range []string{
		`<header class="app-header">`,
		`<a class="app-header-brand" href="/">なんJ Sync <span style="white-space: nowrap;">(´・ω・｀)</span></a>`,
		`<span class="app-header-user" title="&lt;script&gt;&#34;u&#34;&lt;/script&gt;">&lt;script&gt;&#34;u&#34;&lt;/script&gt;</span>`,
		`<a class="app-header-help" href="/help">ヘルプやで</a>`,
		`<form class="app-header-logout" method="post" action="/logout">`,
		`<input type="hidden" name="csrf" value="tok&amp;&#34;1&#34;">`,
		`<button type="submit" class="app-header-logout-btn">ログオフやで</button>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("appHeaderHTML missing %q\ngot: %s", want, got)
		}
	}
	userIdx := strings.Index(got, `class="app-header-user"`)
	helpIdx := strings.Index(got, `class="app-header-help"`)
	logoutIdx := strings.Index(got, `class="app-header-logout"`)
	if !(userIdx >= 0 && userIdx < helpIdx && helpIdx < logoutIdx) {
		t.Errorf("appHeaderHTML element order must be user < help < logout: user=%d help=%d logout=%d\ngot: %s", userIdx, helpIdx, logoutIdx, got)
	}
	if strings.Contains(got, "<h1") {
		t.Errorf("appHeaderHTML must not use <h1>: %s", got)
	}

	emptyUser := string(appHeaderHTML("", "tok"))
	if strings.Contains(emptyUser, "app-header-user") {
		t.Errorf("appHeaderHTML with empty username should omit .app-header-user: %s", emptyUser)
	}
}

func TestAppHeaderCSSSticky(t *testing.T) {
	for _, want := range []string{
		`header.app-header { position: sticky; top: 0; z-index: 15;`,
		`header.app-header .app-header-help {`,
		`header.app-header a.app-header-help:hover { background: transparent; text-decoration: underline; }`,
		`@media (max-width: 480px) { header.app-header .app-header-user { display: none; } }`,
	} {
		if !strings.Contains(appHeaderCSS, want) {
			t.Errorf("appHeaderCSS missing %q\ngot:\n%s", want, appHeaderCSS)
		}
	}
}

func TestAppHeaderCSSHasNoColorLiterals(t *testing.T) {
	for _, pattern := range []string{`#[0-9a-fA-F]{3,8}\b`, `\brgba?\(`, `\bhsla?\(`} {
		re := regexp.MustCompile(pattern)
		if loc := re.FindString(appHeaderCSS); loc != "" {
			t.Errorf("appHeaderCSS must not contain color literal %q (matched %s)", loc, pattern)
		}
	}
}

func assertAppHeaderPresent(t *testing.T, label, body, csrfVal string) {
	t.Helper()
	csrfRe := regexp.MustCompile(`<form class="app-header-logout" method="post" action="/logout"><input type="hidden" name="csrf" value="([^"]+)">`)
	for _, want := range []string{
		`header.app-header {`,
		`<header class="app-header">`,
		`<span class="app-header-user" title="user">user</span>`,
		`<a class="app-header-help" href="/help">ヘルプやで</a>`,
		`action="/logout"`,
		`ログオフやで`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%s missing %q", label, want)
		}
	}
	m := csrfRe.FindStringSubmatch(body)
	if len(m) != 2 || m[1] != csrfVal {
		t.Errorf("%s header logout CSRF = %v, want %q", label, m, csrfVal)
	}
}

func TestAppHeaderRenderedOnAllTargetRoutes(t *testing.T) {
	srv := newHeaderTestServer(t)
	h := srv.handler()
	sessCookie := loginSessionCookie(t, srv, "user", "pass")
	const csrfVal = "header-test-csrf-token"

	threadURL := "https://egg.5ch.io/test/read.cgi/software/1740123456/"
	boardURL := "https://egg.5ch.io/software/"

	getRoutes := []struct {
		name     string
		path     string
		wantCode int
		datErr   bool
		subjErr  bool
		noPoster bool
	}{
		{"admin_list", "/", http.StatusOK, false, false, false},
		{"admin_unread", "/?unread=1", http.StatusOK, false, false, false},
		{"boards", "/boards", http.StatusOK, false, false, false},
		{"menu", "/boards/menu", http.StatusOK, false, false, false},
		{"board", "/board?from=" + url.QueryEscape(threadURL), http.StatusOK, false, false, false},
		{"trash", "/trash", http.StatusOK, false, false, false},
		{"history", "/history", http.StatusOK, false, false, false},
		{"search", "/search", http.StatusOK, false, false, false},
		{"search_query", "/search?q=%E6%9C%AC%E6%96%87", http.StatusOK, false, false, false},
		{"settings", "/settings", http.StatusOK, false, false, false},
		{"snapshots", "/settings/snapshots", http.StatusOK, false, false, false},
		{"api_password", "/settings/api-password", http.StatusOK, false, false, false},
		{"users", "/settings/users", http.StatusOK, false, false, false},
		{"help", "/help", http.StatusOK, false, false, false},
		{"viewer_normal", "/thread?url=" + url.QueryEscape(threadURL), http.StatusOK, false, false, false},
		{"viewer_tree", "/thread?url=" + url.QueryEscape(threadURL) + "&view=tree", http.StatusOK, false, false, false},
		{"viewer_error", "/thread?url=" + url.QueryEscape(threadURL), http.StatusBadGateway, true, false, false},
		{"board_error", "/board?from=" + url.QueryEscape(threadURL), http.StatusBadGateway, false, true, false},
		{"post_form", "/threads/post?url=" + url.QueryEscape(threadURL), http.StatusOK, false, false, false},
		{"newthread_form", "/threads/new?board=" + url.QueryEscape(boardURL), http.StatusOK, false, false, false},
	}

	okDat := srv.dat
	okSubject := srv.subject
	for _, rt := range getRoutes {
		srv.dat = okDat
		srv.subject = okSubject
		if rt.datErr {
			srv.dat = headerTestDat{err: os.ErrNotExist}
		}
		if rt.subjErr {
			srv.subject = headerTestSubject{err: os.ErrNotExist}
		}
		req := httptest.NewRequest(http.MethodGet, "http://example.local"+rt.path, nil)
		req.AddCookie(sessCookie)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrfVal})
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != rt.wantCode {
			t.Fatalf("GET %s (%s): status = %d, want %d: %s", rt.name, rt.path, rec.Code, rt.wantCode, rec.Body.String())
		}
		assertAppHeaderPresent(t, "GET "+rt.name, rec.Body.String(), csrfVal)
	}
	srv.dat = okDat
	srv.subject = okSubject

	// Dedicated server with no poster factory to test post_result_unavailable (503) without cached poster.
	unavailSrv := newHeaderTestServer(t)
	unavailSrv.poster.factory = nil
	unavailSess := loginSessionCookie(t, unavailSrv, "user", "pass")
	unavailReq := httptest.NewRequest(http.MethodGet, "http://example.local/threads/post?url="+url.QueryEscape(threadURL), nil)
	unavailReq.AddCookie(unavailSess)
	unavailReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrfVal})
	unavailReq.Header.Set("Sec-Fetch-Site", "same-origin")
	unavailReq.Header.Set("Sec-Fetch-Mode", "navigate")
	unavailRec := httptest.NewRecorder()
	unavailSrv.handler().ServeHTTP(unavailRec, unavailReq)
	if unavailRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET post_result_unavailable: status = %d, want 503: %s", unavailRec.Code, unavailRec.Body.String())
	}
	assertAppHeaderPresent(t, "GET post_result_unavailable", unavailRec.Body.String(), csrfVal)

	// Verify POST-rendered confirm and result screens carry the header (and CSP on confirm).
	postCases := []struct {
		name      string
		path      string
		form      url.Values
		poster    *stubPoster
		expectCSP bool
	}{
		{
			name: "post_confirm",
			path: "/threads/post",
			form: url.Values{"csrf": {csrfVal}, "url": {threadURL}, "message": {"本文やで"}},
			poster: &stubPoster{
				postResult: &post.Result{
					Kind:      post.KindConfirmation,
					ThreadURL: threadURL,
					Message:   "確認やで",
					Confirmation: &post.Confirmation{
						Token:       "tok-1",
						BodyHTML:    "確認本文",
						SubmitLabel: "書き込む",
					},
				},
			},
			expectCSP: true,
		},
		{
			name: "post_result_confirm_error",
			path: "/threads/post/confirm",
			form: url.Values{"csrf": {csrfVal}, "token": {"tok-1"}},
			poster: &stubPoster{
				confirmResult: &post.Result{
					Kind:      post.KindError,
					ThreadURL: threadURL,
					Message:   "確認エラーやで",
				},
			},
			expectCSP: false,
		},
		{
			name: "newthread_confirm",
			path: "/threads/new",
			form: url.Values{"csrf": {csrfVal}, "board": {boardURL}, "subject": {"新スレ"}, "message": {"本文やで"}},
			poster: &stubPoster{
				createResult: &post.Result{
					Kind:    post.KindConfirmation,
					Message: "スレ立て確認やで",
					Confirmation: &post.Confirmation{
						Token:       "tok-2",
						BodyHTML:    "確認本文",
						SubmitLabel: "立てる",
					},
				},
			},
			expectCSP: true,
		},
	}

	for _, tc := range postCases {
		srv.setPosterForTest(tc.poster)
		req := httptest.NewRequest(http.MethodPost, "http://example.local"+tc.path, strings.NewReader(tc.form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(sessCookie)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrfVal})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s (%s): status = %d, want 200: %s", tc.name, tc.path, rec.Code, rec.Body.String())
		}
		if tc.expectCSP && rec.Header().Get("Content-Security-Policy") != confirmPageCSP {
			t.Errorf("POST %s CSP = %q, want %q", tc.name, rec.Header().Get("Content-Security-Policy"), confirmPageCSP)
		}
		assertAppHeaderPresent(t, "POST "+tc.name, rec.Body.String(), csrfVal)
	}

	// Verify the header's logout form actually logs out and revokes the session.
	csrfRe := regexp.MustCompile(`<form class="app-header-logout" method="post" action="/logout"><input type="hidden" name="csrf" value="([^"]+)">`)
	getReq := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	getReq.AddCookie(sessCookie)
	getReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrfVal})
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	m := csrfRe.FindStringSubmatch(getRec.Body.String())
	if len(m) != 2 {
		t.Fatalf("GET / missing header logout form")
	}
	form := url.Values{"csrf": {m[1]}}
	outReq := httptest.NewRequest(http.MethodPost, "http://example.local/logout", strings.NewReader(form.Encode()))
	outReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	outReq.AddCookie(sessCookie)
	outReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrfVal})
	outRec := httptest.NewRecorder()
	h.ServeHTTP(outRec, outReq)
	if outRec.Code != http.StatusSeeOther || outRec.Header().Get("Location") != "/login" {
		t.Fatalf("header POST /logout = %d Location=%q, want 303 /login", outRec.Code, outRec.Header().Get("Location"))
	}
	afterReq := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	afterReq.Header.Set("Sec-Fetch-Mode", "navigate")
	afterReq.AddCookie(sessCookie)
	afterRec := httptest.NewRecorder()
	h.ServeHTTP(afterRec, afterReq)
	if afterRec.Code != http.StatusSeeOther || afterRec.Header().Get("Location") != "/login?next=%2F" {
		t.Fatalf("post-logout GET / = %d Location=%q, want 303 /login?next=%%2F", afterRec.Code, afterRec.Header().Get("Location"))
	}
}

func TestAppHeaderOmittedOnLoginRoute(t *testing.T) {
	srv := newHeaderTestServer(t)
	h := srv.handler()

	getReq := httptest.NewRequest(http.MethodGet, "http://example.local/login", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /login: status = %d, want 200", getRec.Code)
	}
	if strings.Contains(getRec.Body.String(), "app-header") || strings.Contains(getRec.Body.String(), "header.app-header") {
		t.Errorf("GET /login must not include app-header")
	}

	form := url.Values{"csrf": {"tok"}, "username": {"user"}, "password": {"wrong"}}
	postReq := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusUnauthorized {
		t.Fatalf("failed POST /login: status = %d, want 401", postRec.Code)
	}
	if strings.Contains(postRec.Body.String(), "app-header") || strings.Contains(postRec.Body.String(), "header.app-header") {
		t.Errorf("failed POST /login must not include app-header")
	}
}
