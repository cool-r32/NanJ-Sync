package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/store"
)

func TestAboutPageUnauthenticatedAndSections(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{
		User:       "user",
		Password:   "pass",
		DailyLimit: 30,
	}, st)
	h := srv.handler()

	// 未ログインで 200 を返す。
	req := httptest.NewRequest(http.MethodGet, "http://example.local/about", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /about (unauth): status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("GET /about X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("GET /about X-Frame-Options = %q, want DENY", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("GET /about Referrer-Policy = %q, want no-referrer", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("GET /about Cache-Control = %q, want no-store", got)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<html lang="ja" data-theme="light">`,
		`<style id="font-scale-style">html { font-size: 100%; }</style>`,
		`<title>なんJ Sync — このサイトについてやで</title>`,
		`<nav class="links"><a href="/login" onclick="if (history.length > 1) { history.back(); return false; }">← 戻る</a></nav>`,
		`<h1>このサイトについてやで</h1>`,
		`<h2>このサイトについて</h2>`,
		`href="/help">ヘルプやで</a>`,
		`<h2>運営の方針やで</h2>`,
		`<h2>免責やで</h2>`,
		`<h2>自分で立てる場合やで</h2>`,
		`https://github.com/cool-r32/NanJ-Sync`,
		`なんJ Sync v` + Version,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /about missing %q", want)
		}
	}
	for _, forbid := range []string{
		`<header class="app-header">`,
		`<nav class="tabbar">`,
		`<h2>お問い合わせやで</h2>`,
		`同期は 1 日`,
		`解禁された一般ユーザーの書き込み`,
	} {
		if strings.Contains(body, forbid) {
			t.Errorf("GET /about (default) must not contain %q", forbid)
		}
	}

	// ログイン済みでも同じ単独ページが 200 で返る。
	sess := loginSessionCookie(t, srv, "user", "pass")
	authReq := httptest.NewRequest(http.MethodGet, "http://example.local/about", nil)
	authReq.AddCookie(sess)
	authRec := httptest.NewRecorder()
	h.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("GET /about (auth): status = %d, want 200", authRec.Code)
	}
	if strings.Contains(authRec.Body.String(), `<header class="app-header">`) {
		t.Errorf("GET /about (auth) must not render app-header")
	}

	// GET 以外は 405。
	postReq := httptest.NewRequest(http.MethodPost, "http://example.local/about", strings.NewReader("csrf=tok"))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /about: status = %d, want 405", postRec.Code)
	}
}

func TestAboutPageFontSizeBySession(t *testing.T) {
	ctx := context.Background()
	srv := multiUserServer(t)
	h := srv.handler()

	// 未ログインは 200・100%・no-store。
	unauthReq := httptest.NewRequest(http.MethodGet, "http://example.local/about", nil)
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusOK {
		t.Fatalf("unauth GET /about: status = %d, want 200", unauthRec.Code)
	}
	if got := unauthRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("unauth GET /about Cache-Control = %q, want no-store", got)
	}
	if !strings.Contains(unauthRec.Body.String(), `<style id="font-scale-style">html { font-size: 100%; }</style>`) {
		t.Errorf("unauth GET /about should use default 100%% font size")
	}

	// 無効なセッション Cookie でも 200・100%（ログイン画面へは飛ばさない）。
	badReq := httptest.NewRequest(http.MethodGet, "http://example.local/about", nil)
	badReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "invalid-token"})
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusOK {
		t.Fatalf("invalid cookie GET /about: status = %d, want 200", badRec.Code)
	}
	if !strings.Contains(badRec.Body.String(), `<style id="font-scale-style">html { font-size: 100%; }</style>`) {
		t.Errorf("invalid cookie GET /about should fall back to 100%% font size")
	}

	// .env ユーザーでフォントサイズ 75%・テーマ dark を保存 → /about は 75% 反映かつ light 維持。
	if err := srv.store.SetFontSizePercent(ctx, "user", 75); err != nil {
		t.Fatalf("SetFontSizePercent(user): %v", err)
	}
	if err := srv.store.SetTheme(ctx, "user", "dark"); err != nil {
		t.Fatalf("SetTheme(user): %v", err)
	}
	envSess := loginSessionCookie(t, srv, "user", "pass")
	envReq := httptest.NewRequest(http.MethodGet, "http://example.local/about", nil)
	envReq.AddCookie(envSess)
	envRec := httptest.NewRecorder()
	h.ServeHTTP(envRec, envReq)
	if envRec.Code != http.StatusOK {
		t.Fatalf("env GET /about: status = %d, want 200", envRec.Code)
	}
	if got := envRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("env GET /about Cache-Control = %q, want no-store", got)
	}
	envBody := envRec.Body.String()
	for _, want := range []string{
		`<html lang="ja" data-theme="light">`,
		`<style id="font-scale-style">html { font-size: 75%; }</style>`,
	} {
		if !strings.Contains(envBody, want) {
			t.Errorf("env GET /about missing %q", want)
		}
	}
	if strings.Contains(envBody, `<header class="app-header">`) {
		t.Errorf("env GET /about must not render app-header")
	}

	// DB ユーザー（alice）で 60% を保存 → ユーザー別に 60% が反映される。
	if err := srv.store.SetFontSizePercent(ctx, "alice", 60); err != nil {
		t.Fatalf("SetFontSizePercent(alice): %v", err)
	}
	aliceSess := loginSessionCookie(t, srv, "alice", "alice-pass")
	aliceReq := httptest.NewRequest(http.MethodGet, "http://example.local/about", nil)
	aliceReq.AddCookie(aliceSess)
	aliceRec := httptest.NewRecorder()
	h.ServeHTTP(aliceRec, aliceReq)
	if aliceRec.Code != http.StatusOK {
		t.Fatalf("alice GET /about: status = %d, want 200", aliceRec.Code)
	}
	if !strings.Contains(aliceRec.Body.String(), `<style id="font-scale-style">html { font-size: 60%; }</style>`) {
		t.Errorf("alice GET /about should use 60%% font size")
	}
}

func TestAboutPageContactEmailAndPublicMode(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	// 問い合わせ先あり + 公開モードあり（DailyLimit の実効値が反映される）。
	wantPostLimit := store.UnlockedUserDailyPostLimit
	for _, limit := range []int64{42, 77} {
		srv := New(config.Config{
			User:         "user",
			Password:     "pass",
			DailyLimit:   limit,
			PublicMode:   true,
			ContactEmail: "contact@example.com",
		}, st)
		req := httptest.NewRequest(http.MethodGet, "http://example.local/about", nil)
		rec := httptest.NewRecorder()
		srv.handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /about (limit=%d): status = %d, want 200", limit, rec.Code)
		}
		body := rec.Body.String()
		wantLimit := fmt.Sprintf("<li>同期は 1 日 %d 回まで（アカウント単位）、解禁された一般ユーザーの書き込みは 1 日 %d 件までやで。</li>", limit, wantPostLimit)
		for _, want := range []string{
			`<h2>お問い合わせやで</h2>`,
			`<strong>contact@example.com</strong>`,
			`パスワードや API パスワードは絶対に送らんでや。`,
			wantLimit,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("GET /about (public + contact, limit=%d) missing %q", limit, want)
			}
		}
	}

	// DailyLimit < 0（無制限）時は「上限は無し」を表示し負数を出さない。
	unlimSrv := New(config.Config{
		User:       "user",
		Password:   "pass",
		DailyLimit: -1,
		PublicMode: true,
	}, st)
	unlimReq := httptest.NewRequest(http.MethodGet, "http://example.local/about", nil)
	unlimRec := httptest.NewRecorder()
	unlimSrv.handler().ServeHTTP(unlimRec, unlimReq)
	if unlimRec.Code != http.StatusOK {
		t.Fatalf("GET /about (unlimited): status = %d, want 200", unlimRec.Code)
	}
	unlimBody := unlimRec.Body.String()
	wantUnlim := fmt.Sprintf("<li>同期の回数上限は無し、解禁された一般ユーザーの書き込みは 1 日 %d 件までやで。</li>", wantPostLimit)
	if !strings.Contains(unlimBody, wantUnlim) {
		t.Errorf("GET /about (unlimited) missing %q", wantUnlim)
	}
	if strings.Contains(unlimBody, "-1 回まで") {
		t.Errorf("GET /about (unlimited) must not render -1 回まで")
	}

	// HTML 特殊文字がエスケープされること。
	escSrv := New(config.Config{
		User:         "user",
		Password:     "pass",
		ContactEmail: `<script>alert(1)</script>`,
	}, st)
	escReq := httptest.NewRequest(http.MethodGet, "http://example.local/about", nil)
	escRec := httptest.NewRecorder()
	escSrv.handler().ServeHTTP(escRec, escReq)
	if strings.Contains(escRec.Body.String(), `<script>alert(1)</script>`) {
		t.Errorf("ContactEmail must be HTML-escaped")
	}
	if !strings.Contains(escRec.Body.String(), `&lt;script&gt;alert(1)&lt;/script&gt;`) {
		t.Errorf("expected escaped ContactEmail in body")
	}

	// 問い合わせ先なし + 通常モード。
	plainSrv := New(config.Config{
		User:       "user",
		Password:   "pass",
		DailyLimit: 42,
		PublicMode: false,
	}, st)
	plainReq := httptest.NewRequest(http.MethodGet, "http://example.local/about", nil)
	plainRec := httptest.NewRecorder()
	plainSrv.handler().ServeHTTP(plainRec, plainReq)
	plainBody := plainRec.Body.String()
	if strings.Contains(plainBody, `お問い合わせやで`) {
		t.Errorf("contact section must be hidden when ContactEmail is empty")
	}
	if strings.Contains(plainBody, `同期は 1 日`) || strings.Contains(plainBody, `解禁された一般ユーザーの書き込み`) {
		t.Errorf("limit line must be hidden when PublicMode is false")
	}
}

func TestHelpPageAuthAndSections(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{
		User:       "user",
		Password:   "pass",
		DailyLimit: 30,
	}, st)
	srv.poster.factory = func(string) (threadPoster, error) {
		return &stubPoster{}, nil
	}
	h := srv.handler()

	// 未ログイン非ナビ GET は 401。
	unauth := httptest.NewRequest(http.MethodGet, "http://example.local/help", nil)
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, unauth)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /help: status = %d, want 401", unauthRec.Code)
	}

	// 未ログインブラウザナビ GET は /login?next=%2Fhelp へ 303。
	nav := httptest.NewRequest(http.MethodGet, "http://example.local/help", nil)
	nav.Header.Set("Sec-Fetch-Mode", "navigate")
	navRec := httptest.NewRecorder()
	h.ServeHTTP(navRec, nav)
	if navRec.Code != http.StatusSeeOther || navRec.Header().Get("Location") != "/login?next=%2Fhelp" {
		t.Fatalf("unauth nav GET /help = %d Location=%q, want 303 /login?next=%%2Fhelp", navRec.Code, navRec.Header().Get("Location"))
	}

	// Accept: text/html の未ログイン GET も /login?next=%2Fhelp へ 303。
	htmlNav := httptest.NewRequest(http.MethodGet, "http://example.local/help", nil)
	htmlNav.Header.Set("Accept", "text/html")
	htmlNavRec := httptest.NewRecorder()
	h.ServeHTTP(htmlNavRec, htmlNav)
	if htmlNavRec.Code != http.StatusSeeOther || htmlNavRec.Header().Get("Location") != "/login?next=%2Fhelp" {
		t.Fatalf("unauth HTML GET /help = %d Location=%q, want 303 /login?next=%%2Fhelp", htmlNavRec.Code, htmlNavRec.Header().Get("Location"))
	}

	// ログイン済み（既定テーマ light）で 200 とセキュリティヘッダ。
	sess := loginSessionCookie(t, srv, "user", "pass")
	lightReq := httptest.NewRequest(http.MethodGet, "http://example.local/help", nil)
	lightReq.AddCookie(sess)
	lightRec := httptest.NewRecorder()
	h.ServeHTTP(lightRec, lightReq)
	if lightRec.Code != http.StatusOK {
		t.Fatalf("auth GET /help (light): status = %d, want 200", lightRec.Code)
	}
	if !strings.Contains(lightRec.Body.String(), `<html lang="ja" data-theme="light">`) {
		t.Errorf("GET /help (default) missing data-theme=\"light\"")
	}
	if got := lightRec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("GET /help X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := lightRec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("GET /help X-Frame-Options = %q, want DENY", got)
	}
	if got := lightRec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("GET /help Referrer-Policy = %q, want no-referrer", got)
	}

	// 灰テーマで全 13 節・目次・ヘッダ・タブバー（アクティブなし）・フッターが出る。
	if err := st.SetTheme(context.Background(), "user", "hai"); err != nil {
		t.Fatalf("SetTheme: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://example.local/help", nil)
	req.AddCookie(sess)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("auth GET /help: status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("GET /help Cache-Control = %q, want no-store", got)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<html lang="ja" data-theme="hai">`,
		`<title>なんJ Sync — ヘルプやで</title>`,
		`<header class="app-header">`,
		`<nav class="links"><a href="/" onclick="if (history.length > 1) { history.back(); return false; }">← 戻る</a></nav>`,
		`<h1>ヘルプやで</h1>`,
		`<nav class="toc">`,
		`<span class="warn">間違えて /api/sync3 を入れるとお気に入りが消える</span>`,
		`書き込み解禁`,
		`.env アカウントだけが対象`,
		`「完全削除や」は完全削除で`,
		`上限 60 件／5 MB`,
		`自動（端末に合わせる）`,
		`href="/about"`,
		`<nav class="tabbar">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /help missing %q", want)
		}
	}
	if strings.Contains(body, `「消すで」は完全削除で`) {
		t.Errorf("GET /help must use 「完全削除や」 instead of 「消すで」")
	}
	for _, secID := range []string{
		"sync", "list", "view", "post", "search", "history",
		"ng", "snapshot", "next", "api", "account", "display", "limit",
	} {
		if !strings.Contains(body, `href="#`+secID+`"`) {
			t.Errorf("GET /help TOC missing #%s", secID)
		}
		if !strings.Contains(body, `id="`+secID+`"`) {
			t.Errorf("GET /help missing section id=%q", secID)
		}
	}
	tabStart := strings.Index(body, `<nav class="tabbar">`)
	if tabStart >= 0 {
		tabEnd := strings.Index(body[tabStart:], `</nav>`)
		if tabEnd > 0 && strings.Contains(body[tabStart:tabStart+tabEnd], `class="active"`) {
			t.Errorf("GET /help tabbar must not mark any tab active")
		}
	}

	// GET 以外は 405。
	postReq := httptest.NewRequest(http.MethodPost, "http://example.local/help", strings.NewReader("csrf=tok"))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.AddCookie(sess)
	postReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /help: status = %d, want 405", postRec.Code)
	}
}

func TestHelpPagePublicModeLimitWording(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	wantPostLimit := store.UnlockedUserDailyPostLimit
	cases := []struct {
		name       string
		publicMode bool
		dailyLimit int64
		want       string
		forbid     []string
	}{
		{
			name:       "public mode shows configured limit 42",
			publicMode: true,
			dailyLimit: 42,
			want:       fmt.Sprintf("同期は 1 日 42 回まで（アカウント単位）、解禁された一般ユーザーの書き込みは 1 日 %d 件までやで。", wantPostLimit),
			forbid:     []string{"サーバーの運用設定によっては", "同期は 1 日 30 回まで"},
		},
		{
			name:       "public mode follows configured limit 77",
			publicMode: true,
			dailyLimit: 77,
			want:       fmt.Sprintf("同期は 1 日 77 回まで（アカウント単位）、解禁された一般ユーザーの書き込みは 1 日 %d 件までやで。", wantPostLimit),
			forbid:     []string{"サーバーの運用設定によっては", "同期は 1 日 42 回まで"},
		},
		{
			name:       "public mode zero limit shows 0",
			publicMode: true,
			dailyLimit: 0,
			want:       fmt.Sprintf("同期は 1 日 0 回まで（アカウント単位）、解禁された一般ユーザーの書き込みは 1 日 %d 件までやで。", wantPostLimit),
			forbid:     []string{"同期の回数上限は無し", "サーバーの運用設定によっては"},
		},
		{
			name:       "public mode negative limit shows unlimited",
			publicMode: true,
			dailyLimit: -1,
			want:       fmt.Sprintf("同期の回数上限は無し、解禁された一般ユーザーの書き込みは 1 日 %d 件までやで。", wantPostLimit),
			forbid:     []string{"-1 回まで", "サーバーの運用設定によっては"},
		},
		{
			name:       "normal mode shows general wording",
			publicMode: false,
			dailyLimit: 42,
			want:       "サーバーの運用設定によっては、同期や書き込み解除に 1 日の回数上限が付くことがあるで。",
			forbid:     []string{"同期は 1 日 42 回まで", "解禁された一般ユーザーの書き込み"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := New(config.Config{
				User:       "user",
				Password:   "pass",
				DailyLimit: tc.dailyLimit,
				PublicMode: tc.publicMode,
			}, st)
			req := httptest.NewRequest(http.MethodGet, "http://example.local/help", nil)
			attachDefaultSession(t, srv, req)
			rec := httptest.NewRecorder()
			srv.handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /help: status = %d, want 200", rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(body, tc.want) {
				t.Errorf("missing %q", tc.want)
			}
			for _, f := range tc.forbid {
				if strings.Contains(body, f) {
					t.Errorf("must not contain %q", f)
				}
			}
		})
	}
}

func TestHelpAndAboutNavigationLinks(t *testing.T) {
	// 1. 共通ヘッダのヘルプリンクと狭幅ルール。
	hdr := string(appHeaderHTML("alice", "tok"))
	if !strings.Contains(hdr, `<a class="app-header-help" href="/help">ヘルプやで</a>`) {
		t.Errorf("appHeaderHTML missing help link: %s", hdr)
	}
	if !strings.Contains(appHeaderCSS, `@media (max-width: 480px) { header.app-header .app-header-user { display: none; } }`) {
		t.Errorf("appHeaderCSS missing narrow-screen user hiding rule")
	}

	// 2. 設定ページは管理者・一般ユーザー双方にヘルプリンクを出す。
	srv := multiUserServer(t)
	h := srv.handler()

	adminReq := usersAuthedRequest(t, srv, http.MethodGet, "/settings", "bob", "bob-pass", nil)
	adminRec := httptest.NewRecorder()
	h.ServeHTTP(adminRec, adminReq)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("admin GET /settings = %d, want 200", adminRec.Code)
	}
	if !strings.Contains(adminRec.Body.String(), `<nav class="links"><a href="/settings/users">ユーザー管理やで（管理者だけや） →</a><a href="/help">ヘルプやで →</a></nav>`) {
		t.Errorf("admin settings page missing users+help nav links")
	}

	aliceReq := usersAuthedRequest(t, srv, http.MethodGet, "/settings", "alice", "alice-pass", nil)
	aliceRec := httptest.NewRecorder()
	h.ServeHTTP(aliceRec, aliceReq)
	if aliceRec.Code != http.StatusOK {
		t.Fatalf("alice GET /settings = %d, want 200", aliceRec.Code)
	}
	if !strings.Contains(aliceRec.Body.String(), `<nav class="links"><a href="/help">ヘルプやで →</a></nav>`) {
		t.Errorf("non-admin settings page missing help nav link")
	}

	// 3. ログイン画面は SMTP 無効でも About リンクを常時表示する。
	loginNoMail := httptest.NewRequest(http.MethodGet, "http://example.local/login", nil)
	loginNoMailRec := httptest.NewRecorder()
	h.ServeHTTP(loginNoMailRec, loginNoMail)
	if loginNoMailRec.Code != http.StatusOK {
		t.Fatalf("GET /login (no mail) = %d, want 200", loginNoMailRec.Code)
	}
	if !strings.Contains(loginNoMailRec.Body.String(), `<a href="/about">このサイトについてやで</a>`) {
		t.Errorf("GET /login (no mail) missing about link")
	}

	// SMTP 有効時は GET・失敗 POST ともに signup/reset/about がすべて出る。
	mailSrv, _ := newMailEnabledServer(t)
	mh := mailSrv.handler()
	loginMail := httptest.NewRequest(http.MethodGet, "http://example.local/login", nil)
	loginMailRec := httptest.NewRecorder()
	mh.ServeHTTP(loginMailRec, loginMail)
	for _, want := range []string{`<a href="/signup">`, `<a href="/password-reset">`, `<a href="/about">このサイトについてやで</a>`} {
		if !strings.Contains(loginMailRec.Body.String(), want) {
			t.Errorf("GET /login (with mail) missing %q", want)
		}
	}

	failReq := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader("csrf=tok&username=alice&password=wrong&next=%2F"))
	failReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	failReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	failRec := httptest.NewRecorder()
	mh.ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusUnauthorized {
		t.Fatalf("failed POST /login = %d, want 401", failRec.Code)
	}
	for _, want := range []string{`<a href="/signup">`, `<a href="/password-reset">`, `<a href="/about">このサイトについてやで</a>`} {
		if !strings.Contains(failRec.Body.String(), want) {
			t.Errorf("failed POST /login (with mail) missing %q", want)
		}
	}

	// 4. フッター帰属は通常・公開の両モードで About リンクを含む。
	for _, mode := range []bool{false, true} {
		credit := string(forkCreditHTMLForMode(mode))
		if !strings.Contains(credit, `· <a href="/about" style="color: var(--accent-strong); font-weight: 700;">このサイトについてやで</a></footer>`) {
			t.Errorf("forkCreditHTMLForMode(%v) missing about link: %s", mode, credit)
		}
	}
}

func TestTrashPurgeRequiresConfirmation(t *testing.T) {
	ctx := context.Background()
	srv := multiUserServer(t)
	h := srv.handler()

	urlA := "https://egg.5ch.io/test/read.cgi/software/1111111111/"
	urlB := "https://egg.5ch.io/test/read.cgi/software/2222222222/"
	for _, item := range []struct {
		url   string
		title string
	}{
		{urlA, "ゴミ箱スレA"},
		{urlB, "ゴミ箱スレB"},
	} {
		if _, err := srv.store.AddThread(ctx, "user", item.url, item.title, "★", 10); err != nil {
			t.Fatalf("AddThread(%s): %v", item.title, err)
		}
		if _, err := srv.store.DeleteThread(ctx, "user", item.url); err != nil {
			t.Fatalf("DeleteThread(%s): %v", item.title, err)
		}
	}

	csrfPost := func(path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		f := url.Values{}
		for k, v := range form {
			f[k] = append([]string(nil), v...)
		}
		f.Set("csrf", "tok")
		req := usersAuthedRequest(t, srv, http.MethodPost, path, "user", "pass", f)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// confirm なし・confirm 異常値（0 / 空 / true）の POST では絶対に削除されず、対象行の確認画面へ 303 する。
	for _, form := range []url.Values{
		{"url": {urlA}},
		{"url": {urlA}, "confirm": {"0"}},
		{"url": {urlA}, "confirm": {""}},
		{"url": {urlA}, "confirm": {"true"}},
	} {
		rec := csrfPost("/threads/purge", form)
		wantLoc := "/trash?confirm_purge=" + url.QueryEscape(urlA)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != wantLoc {
			t.Fatalf("POST /threads/purge (%v) = %d Location=%q, want 303 %q", form, rec.Code, rec.Header().Get("Location"), wantLoc)
		}
		trashed, err := srv.store.ListTrashedThreads(ctx, "user")
		if err != nil {
			t.Fatalf("ListTrashedThreads: %v", err)
		}
		if len(trashed) != 2 {
			t.Fatalf("trashed count after unconfirmed purge = %d, want 2", len(trashed))
		}
	}

	// confirm_purge が空の /trash ではどの行にも確認 UI を出さない。
	emptyConfirmReq := usersAuthedRequest(t, srv, http.MethodGet, "/trash?confirm_purge=", "user", "pass", nil)
	emptyConfirmRec := httptest.NewRecorder()
	h.ServeHTTP(emptyConfirmRec, emptyConfirmReq)
	if emptyConfirmRec.Code != http.StatusOK {
		t.Fatalf("GET /trash?confirm_purge= = %d, want 200", emptyConfirmRec.Code)
	}
	emptyConfirmBody := emptyConfirmRec.Body.String()
	if strings.Contains(emptyConfirmBody, `ほんまに完全削除するで？`) {
		t.Errorf("empty confirm_purge must not render confirmation box")
	}
	// 通常行は JS の 2 段階確認ハンドラを持ち、初期 HTML には confirm=1 を含めない（JS 無効時はサーバー側確認へ落ちる）。
	for _, want := range []string{
		`class="inline purge-form" method="post" action="/threads/purge" onsubmit="return confirmPurge(this)"`,
		`function confirmPurge(form)`,
		`'マジで消すで'`,
		`3000`,
		`is-confirming`,
		`html[data-theme] .delete-button.is-confirming`,
		`background: var(--danger);`,
		`color: var(--on-accent);`,
		`html[data-theme="hai"] .delete-button.is-confirming`,
		`color: var(--danger-bg);`,
	} {
		if !strings.Contains(emptyConfirmBody, want) {
			t.Errorf("GET /trash missing inline confirm element %q", want)
		}
	}
	if strings.Contains(emptyConfirmBody, `<input type="hidden" name="confirm" value="1">`) {
		t.Errorf("regular GET /trash must not embed confirm=1 hidden input")
	}
	// 確認状態の CSS 2 ブロック（共通 + hai）を正確に抽出し、色リテラル直書きが無いことを検証する。
	ruleStart := strings.Index(emptyConfirmBody, `html[data-theme] .delete-button.is-confirming`)
	if ruleStart < 0 {
		t.Fatalf("GET /trash missing confirming CSS rule")
	}
	firstClose := strings.Index(emptyConfirmBody[ruleStart:], "}")
	if firstClose < 0 {
		t.Fatalf("GET /trash confirming CSS first rule unclosed")
	}
	secondStart := ruleStart + firstClose + 1
	secondClose := strings.Index(emptyConfirmBody[secondStart:], "}")
	if secondClose < 0 {
		t.Fatalf("GET /trash confirming CSS second rule unclosed")
	}
	confirmCSS := emptyConfirmBody[ruleStart : secondStart+secondClose+1]
	if !strings.Contains(confirmCSS, `html[data-theme="hai"] .delete-button.is-confirming`) {
		t.Errorf("confirmCSS missing hai override block: %s", confirmCSS)
	}
	for _, literal := range []string{"#", "rgb(", "rgba(", "hsl("} {
		if strings.Contains(confirmCSS, literal) {
			t.Errorf("confirming CSS must use CSS variables only (found %q), got: %s", literal, confirmCSS)
		}
	}

	// 確認状態の /trash は対象行（A）だけに確認 UI を出し、他行（B）は通常ボタンを維持する。
	confirmPath := "/trash?confirm_purge=" + url.QueryEscape(urlA)
	getReq := usersAuthedRequest(t, srv, http.MethodGet, confirmPath, "user", "pass", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", confirmPath, getRec.Code)
	}
	body := getRec.Body.String()
	for _, want := range []string{
		`ほんまに完全削除するで？`,
		`<input type="hidden" name="confirm" value="1">`,
		`<button class="delete-button btn-s" type="submit">完全に消すで</button>`,
		`<a class="btn-link btn-s" href="/trash">やめる</a>`,
	} {
		if got := strings.Count(body, want); got != 1 {
			t.Errorf("confirm page count of %q = %d, want 1", want, got)
		}
	}
	// 行 A に通常ボタンがなく、行 B に通常ボタン（戻すで・完全削除や）が残っていること。
	if got := strings.Count(body, `>完全削除や</button>`); got != 1 {
		t.Errorf("confirm page regular purge button count = %d, want 1 (row B only)", got)
	}
	if got := strings.Count(body, `>戻すで</button>`); got != 1 {
		t.Errorf("confirm page restore button count = %d, want 1 (row B only)", got)
	}

	// confirm=1 付き POST で A だけ完全に削除される。
	purgeRec := csrfPost("/threads/purge", url.Values{
		"url":     {urlA},
		"confirm": {"1"},
	})
	if purgeRec.Code != http.StatusSeeOther || !strings.HasPrefix(purgeRec.Header().Get("Location"), "/trash?message=") {
		t.Fatalf("confirmed purge = %d Location=%q, want 303 /trash?message=...", purgeRec.Code, purgeRec.Header().Get("Location"))
	}
	trashed, err := srv.store.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads after purge: %v", err)
	}
	if len(trashed) != 1 || trashed[0].URL != urlB {
		t.Fatalf("trashed after purging A = %+v, want only B", trashed)
	}

	// 「戻すで」は確認なしでそのまま B を復元する。
	restoreRec := csrfPost("/threads/restore", url.Values{
		"url": {urlB},
	})
	if restoreRec.Code != http.StatusSeeOther || !strings.HasPrefix(restoreRec.Header().Get("Location"), "/trash?message=") {
		t.Fatalf("restore B = %d Location=%q, want 303 /trash?message=...", restoreRec.Code, restoreRec.Header().Get("Location"))
	}
	if _, found, err := srv.store.GetThread(ctx, "user", urlB); err != nil || !found {
		t.Fatalf("thread B should be restored (found=%v err=%v)", found, err)
	}
}

func TestAdminHeroButtonLinksHaveNoArrow(t *testing.T) {
	srv, _, _, _ := newSearchTestServer(t, nil)
	ctx := context.Background()
	h := srv.handler()

	// 未読返信 0 件のホーム画面（検索リンクも表示）でヒーローボタンと埋め込み JS に → が無い。
	homeReq := usersAuthedRequest(t, srv, http.MethodGet, "/", "alice", "pass", nil)
	homeRec := httptest.NewRecorder()
	h.ServeHTTP(homeRec, homeReq)
	if homeRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", homeRec.Code)
	}
	body := homeRec.Body.String()
	for _, want := range []string{
		`<a class="replies-nav-button btn-m" href="/replies">返信あったスレやで</a>`,
		`<a class="replies-nav-button btn-m" href="/search">保存ログ検索やで</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET / missing %q", want)
		}
	}
	for _, forbid := range []string{
		`返信あったスレやで →`,
		`スレ） →`,
		`保存ログ検索やで →`,
	} {
		if strings.Contains(body, forbid) {
			t.Errorf("GET / (HTML + embedded JS) must not contain %q", forbid)
		}
	}

	// 未読返信ありの状態でも → が付かない。
	threadURL := "https://egg.5ch.io/test/read.cgi/software/3333333333/"
	if _, err := srv.store.AddThread(ctx, "alice", threadURL, "返信ありテスト", "★", 5); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	if err := srv.store.SetThreadReplies(ctx, "alice", threadURL, []int{3, 4}); err != nil {
		t.Fatalf("SetThreadReplies: %v", err)
	}
	homeUnreadReq := usersAuthedRequest(t, srv, http.MethodGet, "/", "alice", "pass", nil)
	homeUnreadRec := httptest.NewRecorder()
	h.ServeHTTP(homeUnreadRec, homeUnreadReq)
	if homeUnreadRec.Code != http.StatusOK {
		t.Fatalf("GET / (unread replies) = %d, want 200", homeUnreadRec.Code)
	}
	if !strings.Contains(homeUnreadRec.Body.String(), `<a class="replies-nav-button btn-m" href="/replies">返信あったスレやで（未読 1 スレ）</a>`) {
		t.Errorf("GET / (unread replies) missing arrow-free unread replies button")
	}

	// 他ページのテキストリンクの → は維持されていること。
	settingsReq := usersAuthedRequest(t, srv, http.MethodGet, "/settings", "alice", "pass", nil)
	settingsRec := httptest.NewRecorder()
	h.ServeHTTP(settingsRec, settingsReq)
	if !strings.Contains(settingsRec.Body.String(), `<a href="/help">ヘルプやで →</a>`) {
		t.Errorf("GET /settings should keep forward arrow on help text link")
	}
}

func TestHelpPagePostSectionByAccess(t *testing.T) {
	ctx := context.Background()
	srv := multiUserServer(t)
	h := srv.handler()

	const (
		detailMarker     = "このサーバーから直接書き込めるで。"
		credentialMarker = "UPLIFT や どんぐりの資格情報"
		lockedMsg        = "あんたのアカウントはまだ書き込み解禁されてへんから、このサーバーからは書き込めへんで。書き込みたいときは管理者に言うてや。"
		unavailableMsg   = "このサーバーでは書き込み機能が無効になっとるから、ここからは書き込めへんで。"
	)

	getHelp := func(user, pass string) string {
		t.Helper()
		req := usersAuthedRequest(t, srv, http.MethodGet, "/help", user, pass, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /help as %s = %d, want 200", user, rec.Code)
		}
		return rec.Body.String()
	}

	// 1. 書き込み機能無効（poster.factory == nil）は .env・DB ユーザーともに無効文面。
	for _, tc := range []struct{ user, pass string }{{"user", "pass"}, {"alice", "alice-pass"}} {
		body := getHelp(tc.user, tc.pass)
		if !strings.Contains(body, unavailableMsg) {
			t.Errorf("poster disabled (%s) missing unavailable message", tc.user)
		}
		for _, forbid := range []string{detailMarker, credentialMarker, lockedMsg} {
			if strings.Contains(body, forbid) {
				t.Errorf("poster disabled (%s) must not contain %q", tc.user, forbid)
			}
		}
	}

	// 書き込み機能を有効化。
	srv.poster.factory = func(string) (threadPoster, error) {
		return &stubPoster{}, nil
	}

	// 2. .env アカウントは現在の詳細文面を表示する。
	envBody := getHelp("user", "pass")
	for _, want := range []string{detailMarker, credentialMarker} {
		if !strings.Contains(envBody, want) {
			t.Errorf(".env user help missing %q", want)
		}
	}

	// 3. 未解禁の DB ユーザー（alice）は未解禁メッセージのみで詳細を出さない。
	lockedBody := getHelp("alice", "alice-pass")
	if !strings.Contains(lockedBody, lockedMsg) {
		t.Errorf("locked DB user help missing locked message")
	}
	for _, forbid := range []string{detailMarker, credentialMarker, unavailableMsg} {
		if strings.Contains(lockedBody, forbid) {
			t.Errorf("locked DB user help must not contain %q", forbid)
		}
	}

	// 4. 解禁済みの DB ユーザー（alice）は詳細文面を表示する。
	if err := srv.store.SetUserPostEnabled(ctx, "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled: %v", err)
	}
	unlockedBody := getHelp("alice", "alice-pass")
	for _, want := range []string{detailMarker, credentialMarker} {
		if !strings.Contains(unlockedBody, want) {
			t.Errorf("unlocked DB user help missing %q", want)
		}
	}
	for _, forbid := range []string{lockedMsg, unavailableMsg} {
		if strings.Contains(unlockedBody, forbid) {
			t.Errorf("unlocked DB user help must not contain %q", forbid)
		}
	}

	// 5. 解禁済み DB ユーザーでもサーバー側無効時は無効文面を優先する。
	srv.poster.factory = nil
	unlockedDisBody := getHelp("alice", "alice-pass")
	if !strings.Contains(unlockedDisBody, unavailableMsg) {
		t.Errorf("unlocked DB user with disabled server missing unavailable message")
	}
	if strings.Contains(unlockedDisBody, detailMarker) {
		t.Errorf("unlocked DB user with disabled server must not contain posting detail")
	}
}

func TestHelpPageAccountSectionByMailAndRole(t *testing.T) {
	ctx := context.Background()
	const (
		detailMail   = "メールアドレスの変更は、新しいアドレスに確認コードが届いてから確定する。"
		detailReset  = "パスワードを忘れたら、ログイン画面の「パスワードを忘れた場合」から再設定できる"
		detailDelete = "退会したユーザー名は二度と使われへん"
		fallbackLine = "メールアドレス変更・退会・パスワード再設定は、メール送信の設定があるサーバーで、メールアドレスを登録しとる登録ユーザーだけが使えるで。"
	)

	getHelp := func(srv *Server, user, pass string) string {
		t.Helper()
		req := usersAuthedRequest(t, srv, http.MethodGet, "/help", user, pass, nil)
		rec := httptest.NewRecorder()
		srv.handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /help as %s = %d, want 200", user, rec.Code)
		}
		return rec.Body.String()
	}

	assertFallback := func(label, body string) {
		t.Helper()
		if !strings.Contains(body, fallbackLine) {
			t.Errorf("%s help missing fallback line", label)
		}
		for _, forbid := range []string{detailMail, detailReset, detailDelete} {
			if strings.Contains(body, forbid) {
				t.Errorf("%s help must not contain %q", label, forbid)
			}
		}
	}

	// 1. SMTP 有効 + メール登録済み DB ユーザー（carol）→ 現在の 3 項目を表示。
	mailSrv, _ := newMailEnabledServer(t)
	if err := mailSrv.store.CreateUserWithEmail(ctx, "carol", "CarolPass!1234", "carol@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail(carol): %v", err)
	}
	carolMail := getHelp(mailSrv, "carol", "CarolPass!1234")
	for _, want := range []string{detailMail, detailReset, detailDelete} {
		if !strings.Contains(carolMail, want) {
			t.Errorf("mail+registered DB user help missing %q", want)
		}
	}
	if strings.Contains(carolMail, fallbackLine) {
		t.Errorf("mail+registered DB user help must not contain fallback line")
	}

	// 2. SMTP 有効 + メール未登録 DB ユーザー（alice、管理画面作成相当）→ 置き換え 1 行を表示。
	assertFallback("mail+unregistered DB user", getHelp(mailSrv, "alice", "alice-pass"))

	// 3. SMTP 有効 + .env アカウント（user）→ 置き換え 1 行を表示。
	assertFallback("mail+env user", getHelp(mailSrv, "user", "pass"))

	// 4. SMTP 無効 + メール登録済み DB ユーザー（carol）および未登録 DB ユーザー（alice）→ 置き換え 1 行を表示。
	noMailSrv := multiUserServer(t)
	if err := noMailSrv.store.CreateUserWithEmail(ctx, "carol", "CarolPass!1234", "carol@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail(carol no-mail): %v", err)
	}
	assertFallback("no-mail+registered DB user", getHelp(noMailSrv, "carol", "CarolPass!1234"))
	assertFallback("no-mail+unregistered DB user", getHelp(noMailSrv, "alice", "alice-pass"))

	// 5. SMTP 無効 + .env アカウント（user）→ 置き換え 1 行を表示。
	assertFallback("no-mail+env user", getHelp(noMailSrv, "user", "pass"))
}
