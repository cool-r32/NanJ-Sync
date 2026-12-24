package post

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// donguri_test.go はどんぐり警備員●セッションを、モックのログイン
// エンドポイントとモックの bbs.cgi に対して試すんやで（WishList 12）。
// テストは決して実際のどんぐりや 5ch には届かへんのや。ログイン URL は
// モックのやつで、板ホストもモックのやつやで。

const (
	mockDonguriEmail    = "mock-guard@example.com"
	mockDonguriPassword = "mock-donguri-password"
)

// mockDonguriLogin はどんぐりログインエンドポイントの代わりを
// 務めるんやで。JDim ソースで確認したやり取りをモデルにしとるんや。
// フォームフィールドは email/pass の2つだけや。成功は HTTP 302 ＋
// Set-Cookie の acorn や。間違った認証情報は 302 以外（200 で
// フォーム再表示を想定）や。fail は全試行を 403 にするんや。
// noAcorn は 302 やのに acorn が無い答えにするんやで。
type mockDonguriLogin struct {
	mu       sync.Mutex
	attempts int
	fail     bool
	noAcorn  bool
	requests []loginRequest
	origins  []string
}

func (m *mockDonguriLogin) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(raw))
	m.mu.Lock()
	m.attempts++
	attempt := m.attempts
	m.requests = append(m.requests, loginRequest{
		form:        form,
		rawBody:     string(raw),
		referer:     r.Header.Get("Referer"),
		userAgent:   r.Header.Get("User-Agent"),
		contentType: r.Header.Get("Content-Type"),
		cookie:      r.Header.Get("Cookie"),
	})
	m.origins = append(m.origins, r.Header.Get("Origin"))
	fail, noAcorn := m.fail, m.noAcorn
	m.mu.Unlock()

	if fail {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if form.Get("email") != mockDonguriEmail || form.Get("pass") != mockDonguriPassword {
		// 実際の失敗レスポンス形式は未確認や。302 以外であること
		// だけが判定材料やから、200 でフォームを返す形にするで。
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><form method="POST" action="/login">ログイン</form></body></html>`))
		return
	}
	if !noAcorn {
		w.Header().Add("Set-Cookie", fmt.Sprintf("acorn=mock-acorn-%d; Path=/", attempt))
	}
	w.Header().Set("Location", "/")
	w.WriteHeader(http.StatusFound)
}

func (m *mockDonguriLogin) attemptCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attempts
}

func (m *mockDonguriLogin) captured() []loginRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]loginRequest{}, m.requests...)
}

// mockDonguriBBS はどんぐりテスト向けの bbs.cgi モックやで。
// 全リクエストの Cookie ヘッダを記録するんや。メッセージ "broken"
// には [broken_acorn] 拒否で答えて、"confirm-donguri" には確認
// ページで答えて、それ以外は全部成功するんやで。確認の再送信
// （ticket フィールド付き）は成功するんや。
type mockDonguriBBS struct {
	mu       sync.Mutex
	requests []capturedRequest
	// respondAcorn が空やなかったら、全応答に Set-Cookie: acorn=…
	// を付けるんやで。●提示への応答で acorn が返ってきても jar の
	// 警備員○が上書きされへんことの確認用や。
	respondAcorn string
}

func (m *mockDonguriBBS) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	fields := decodePostedForm(raw)
	m.mu.Lock()
	m.requests = append(m.requests, capturedRequest{fields: fields, cookie: r.Header.Get("Cookie")})
	respondAcorn := m.respondAcorn
	m.mu.Unlock()
	if respondAcorn != "" {
		w.Header().Add("Set-Cookie", "acorn="+respondAcorn+"; Path=/")
	}

	writeSJIS := func(page string) {
		encoded, err := EncodeSJIS(page)
		if err != nil {
			panic(err)
		}
		w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
		_, _ = w.Write(encoded)
	}
	message, _ := fieldValue(fields, "MESSAGE")
	_, isConfirm := fieldValue(fields, "ticket")
	switch {
	case isConfirm:
		writeSJIS(successPage())
	case message == "broken":
		writeSJIS(`<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - どんぐりが枯れてしまいました。[broken_acorn]</body></html>`)
	case message == "confirm-donguri":
		writeSJIS(confirmationPage(fields))
	default:
		writeSJIS(successPage())
	}
}

func (m *mockDonguriBBS) captured() []capturedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]capturedRequest{}, m.requests...)
}

func newDonguriService(t *testing.T, login *mockDonguriLogin, bbs *mockDonguriBBS) (*Service, *Donguri, string) {
	t.Helper()
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	donguri := NewDonguri(DonguriConfig{
		Email:    mockDonguriEmail,
		Password: mockDonguriPassword,
		LoginURL: loginServer.URL,
	})
	service.SetDonguri(donguri)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	return service, donguri, threadURL
}

func TestDonguriLoginAttachesAcornAndCaches(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	service, _, threadURL := newDonguriService(t, login, bbs)

	for i := 0; i < 2; i++ {
		result, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです")
		if err != nil {
			t.Fatalf("Post %d: %v", i, err)
		}
		if result.Kind != KindSuccess {
			t.Fatalf("Post %d kind = %v, want success (%q)", i, result.Kind, result.Message)
		}
	}
	if got := login.attemptCount(); got != 1 {
		t.Errorf("login attempts = %d, want 1 (the session is cached)", got)
	}
	requests := bbs.captured()
	if len(requests) != 2 {
		t.Fatalf("bbs requests = %d, want 2", len(requests))
	}
	for i, req := range requests {
		if !strings.Contains(req.cookie, "acorn=mock-acorn-1") {
			t.Errorf("request %d cookie = %q, want it to carry acorn=mock-acorn-1", i, req.cookie)
		}
	}
}

func TestDonguriSessionAgingTriggersRelogin(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	service, donguri, threadURL := newDonguriService(t, login, bbs)
	clock := &fakeClock{t: time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)}
	donguri.now = clock.now

	post := func() {
		t.Helper()
		result, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです")
		if err != nil {
			t.Fatalf("Post: %v", err)
		}
		if result.Kind != KindSuccess {
			t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
		}
	}
	post()
	// TTL（6時間）内はキャッシュが効くんやで。
	clock.advance(donguriSessionTTL - time.Minute)
	post()
	if got := login.attemptCount(); got != 1 {
		t.Fatalf("login attempts = %d, want 1 within the TTL", got)
	}
	// TTL を過ぎたらログインし直すんやで（約24時間の期限を
	// 踏む前や）。
	clock.advance(2 * time.Minute)
	post()
	if got := login.attemptCount(); got != 2 {
		t.Errorf("login attempts = %d, want 2 after the TTL", got)
	}
	requests := bbs.captured()
	if last := requests[len(requests)-1]; !strings.Contains(last.cookie, "acorn=mock-acorn-2") {
		t.Errorf("last cookie = %q, want the fresh acorn=mock-acorn-2", last.cookie)
	}
}

func TestDonguriLoginFailureDegradesAndBacksOff(t *testing.T) {
	login := &mockDonguriLogin{fail: true}
	bbs := &mockDonguriBBS{}
	service, donguri, threadURL := newDonguriService(t, login, bbs)
	clock := &fakeClock{t: time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)}
	donguri.now = clock.now

	for i := 0; i < 2; i++ {
		result, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです")
		if err != nil {
			t.Fatalf("Post %d: %v", i, err)
		}
		if result.Kind != KindSuccess {
			t.Fatalf("Post %d kind = %v, want success without donguri (%q)", i, result.Kind, result.Message)
		}
	}
	if got := login.attemptCount(); got != 1 {
		t.Errorf("login attempts = %d, want 1 (failure backs off)", got)
	}
	for i, req := range bbs.captured() {
		if strings.Contains(req.cookie, "acorn=") {
			t.Errorf("request %d cookie = %q, want no acorn after a failed login", i, req.cookie)
		}
	}
	// バックオフを過ぎたら再試行するんやで。
	clock.advance(donguriLoginBackoff + time.Minute)
	if _, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです"); err != nil {
		t.Fatalf("Post after backoff: %v", err)
	}
	if got := login.attemptCount(); got != 2 {
		t.Errorf("login attempts = %d, want 2 after the backoff", got)
	}
}

func TestDonguriWrongCredentialsAndNoAcornDegrade(t *testing.T) {
	for name, mutate := range map[string]func(*mockDonguriLogin, *DonguriConfig){
		"wrong password": func(_ *mockDonguriLogin, cfg *DonguriConfig) { cfg.Password = "wrong" },
		"302 without acorn": func(login *mockDonguriLogin, _ *DonguriConfig) {
			login.noAcorn = true
		},
	} {
		t.Run(name, func(t *testing.T) {
			login := &mockDonguriLogin{}
			bbs := &mockDonguriBBS{}
			loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
			t.Cleanup(loginServer.Close)
			bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
			t.Cleanup(bbsServer.Close)
			service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			cfg := DonguriConfig{Email: mockDonguriEmail, Password: mockDonguriPassword, LoginURL: loginServer.URL}
			mutate(login, &cfg)
			service.SetDonguri(NewDonguri(cfg))
			threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

			result, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです")
			if err != nil {
				t.Fatalf("Post: %v", err)
			}
			if result.Kind != KindSuccess {
				t.Fatalf("kind = %v, want success without donguri (%q)", result.Kind, result.Message)
			}
			if req := bbs.captured()[0]; strings.Contains(req.cookie, "acorn=") {
				t.Errorf("cookie = %q, want no acorn", req.cookie)
			}
		})
	}
}

func TestDonguriStaticAcornSkipsLogin(t *testing.T) {
	bbs := &mockDonguriBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	// 手動ログインや: acorn 値だけ渡して、ログインは試行せんのやで。
	service.SetDonguri(NewDonguri(DonguriConfig{Acorn: "manual-acorn-value"}))
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	result, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
	}
	if req := bbs.captured()[0]; !strings.Contains(req.cookie, "acorn=manual-acorn-value") {
		t.Errorf("cookie = %q, want the manual acorn", req.cookie)
	}
}

func TestDonguriBrokenAcornInvalidatesAndRelogins(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	service, donguri, threadURL := newDonguriService(t, login, bbs)
	clock := &fakeClock{t: time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)}
	donguri.now = clock.now

	// 枯れた acorn で拒否されるんやで。
	result, err := service.Post(context.Background(), threadURL, "", "sage", "broken")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error for the broken acorn", result.Kind)
	}
	if !strings.Contains(result.Message, "枯れ") {
		t.Errorf("message = %q, want the broken-acorn wording", result.Message)
	}
	// 発行されたばっかりの acorn が枯れた場合は、再ログインが
	// バックオフでペーシングされるんやで。
	clock.advance(donguriLoginBackoff + time.Minute)
	result, err = service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです")
	if err != nil {
		t.Fatalf("Post after broken: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
	}
	if got := login.attemptCount(); got != 2 {
		t.Errorf("login attempts = %d, want 2 (relogin after broken)", got)
	}
	requests := bbs.captured()
	if last := requests[len(requests)-1]; !strings.Contains(last.cookie, "acorn=mock-acorn-2") {
		t.Errorf("last cookie = %q, want the fresh acorn=mock-acorn-2", last.cookie)
	}
}

func TestDonguriBrokenStaticAcornStopsPresenting(t *testing.T) {
	bbs := &mockDonguriBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	service.SetDonguri(NewDonguri(DonguriConfig{Acorn: "manual-acorn-value"}))
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	result, err := service.Post(context.Background(), threadURL, "", "sage", "broken")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error for the broken acorn", result.Kind)
	}
	// 手動 acorn は再ログインできへんから、提示を止めて警備員○で
	// 書けるようにするんやで。枯れた cookie を送り続けたら
	// エラーが続くからな。
	result, err = service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです")
	if err != nil {
		t.Fatalf("Post after broken: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
	}
	requests := bbs.captured()
	if last := requests[len(requests)-1]; strings.Contains(last.cookie, "acorn=") {
		t.Errorf("last cookie = %q, want no acorn after the manual one broke", last.cookie)
	}
}

func TestPostWithOptionsNoDonguriSkipsSessionAndKeepsCache(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	service, _, threadURL := newDonguriService(t, login, bbs)

	post := func(opts PostOptions) {
		t.Helper()
		result, err := service.PostWithOptions(context.Background(), threadURL, "", "sage", "テスト書き込みです", opts)
		if err != nil {
			t.Fatalf("PostWithOptions: %v", err)
		}
		if result.Kind != KindSuccess {
			t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
		}
	}
	post(PostOptions{})
	post(PostOptions{NoDonguri: true})
	post(PostOptions{})

	if got := login.attemptCount(); got != 1 {
		t.Errorf("login attempts = %d, want 1 (opt-out keeps the cache)", got)
	}
	requests := bbs.captured()
	if len(requests) != 3 {
		t.Fatalf("bbs requests = %d, want 3", len(requests))
	}
	if !strings.Contains(requests[0].cookie, "acorn=mock-acorn-1") {
		t.Errorf("request 0 cookie = %q, want acorn", requests[0].cookie)
	}
	if strings.Contains(requests[1].cookie, "acorn=") {
		t.Errorf("request 1 cookie = %q, want no acorn on the opt-out post", requests[1].cookie)
	}
	if !strings.Contains(requests[2].cookie, "acorn=mock-acorn-1") {
		t.Errorf("request 2 cookie = %q, want the cached acorn again", requests[2].cookie)
	}
}

func TestDonguriConfirmationCarriesChoice(t *testing.T) {
	for name, opts := range map[string]PostOptions{
		"opt-in":  {},
		"opt-out": {NoDonguri: true},
	} {
		t.Run(name, func(t *testing.T) {
			login := &mockDonguriLogin{}
			bbs := &mockDonguriBBS{}
			service, _, threadURL := newDonguriService(t, login, bbs)

			result, err := service.PostWithOptions(context.Background(), threadURL, "", "sage", "confirm-donguri", opts)
			if err != nil {
				t.Fatalf("PostWithOptions: %v", err)
			}
			if result.Kind != KindConfirmation || result.Confirmation == nil {
				t.Fatalf("kind = %v, want confirmation (%q)", result.Kind, result.Message)
			}
			result, err = service.Confirm(context.Background(), result.Confirmation.Token)
			if err != nil {
				t.Fatalf("Confirm: %v", err)
			}
			if result.Kind != KindSuccess {
				t.Fatalf("confirm kind = %v, want success (%q)", result.Kind, result.Message)
			}
			requests := bbs.captured()
			if len(requests) != 2 {
				t.Fatalf("bbs requests = %d, want 2", len(requests))
			}
			for i, req := range requests {
				hasAcorn := strings.Contains(req.cookie, "acorn=mock-acorn-1")
				if opts.NoDonguri && hasAcorn {
					t.Errorf("request %d cookie = %q, want no acorn (opt-out carries through confirmation)", i, req.cookie)
				}
				if !opts.NoDonguri && !hasAcorn {
					t.Errorf("request %d cookie = %q, want acorn on both sends", i, req.cookie)
				}
			}
		})
	}
}

func TestDonguriLoginRequestShape(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	service, _, threadURL := newDonguriService(t, login, bbs)

	if _, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです"); err != nil {
		t.Fatalf("Post: %v", err)
	}
	requests := login.captured()
	if len(requests) != 1 {
		t.Fatalf("login requests = %d, want 1", len(requests))
	}
	req := requests[0]
	if req.form.Get("email") != mockDonguriEmail || req.form.Get("pass") != mockDonguriPassword {
		t.Errorf("form = %v, want email/pass only", req.form)
	}
	if len(req.form) != 2 {
		t.Errorf("form fields = %d, want exactly email and pass: %v", len(req.form), req.form)
	}
	if req.contentType != "application/x-www-form-urlencoded" {
		t.Errorf("content type = %q", req.contentType)
	}
	if req.referer != "https://donguri.5ch.io/" {
		t.Errorf("referer = %q, want https://donguri.5ch.io/", req.referer)
	}
	if len(login.origins) != 1 || login.origins[0] != "https://donguri.5ch.io" {
		t.Errorf("origin = %v, want https://donguri.5ch.io", login.origins)
	}
	if req.userAgent != DefaultUserAgent {
		t.Errorf("user agent = %q, want %q (same as posting)", req.userAgent, DefaultUserAgent)
	}
	if req.cookie != "" {
		t.Errorf("login cookie = %q, want none (no jar on the login exchange)", req.cookie)
	}
}

func TestDonguriLoginErrorsHideCredentials(t *testing.T) {
	// 平文の非ループバック宛先へは認証情報を送らへんのやで
	// (DONGURI_LOGIN_URL のタイプミス対策や)。
	donguri := NewDonguri(DonguriConfig{
		Email:    mockDonguriEmail,
		Password: mockDonguriPassword,
		LoginURL: "http://donguri.example.com/login",
	})
	if _, ok := donguri.session(context.Background()); ok {
		t.Error("session over plain http to a non-loopback host must not be attempted")
	}
	if _, err := donguri.login(context.Background()); err != errDonguriLogin {
		t.Errorf("login error = %v, want the static errDonguriLogin", err)
	}
	if strings.Contains(errDonguriLogin.Error(), mockDonguriPassword) ||
		strings.Contains(errDonguriLogin.Error(), mockDonguriEmail) {
		t.Error("the static login error must not carry credentials")
	}
}

func TestNewDonguriIncompleteConfig(t *testing.T) {
	for name, cfg := range map[string]DonguriConfig{
		"empty":          {},
		"email only":     {Email: mockDonguriEmail},
		"password only":  {Password: mockDonguriPassword},
		"login URL only": {LoginURL: "http://127.0.0.1/login"},
	} {
		if got := NewDonguri(cfg); got != nil {
			t.Errorf("%s: NewDonguri = %v, want nil (disabled)", name, got)
		}
	}
	if got := NewDonguri(DonguriConfig{Acorn: "x"}); got == nil || !got.Enabled() {
		t.Errorf("acorn only: NewDonguri = %v, want an enabled provider", got)
	}
	if got := NewDonguri(DonguriConfig{Email: mockDonguriEmail, Password: mockDonguriPassword}); got == nil || !got.Enabled() {
		t.Errorf("credentials: NewDonguri = %v, want an enabled provider", got)
	}
	var nilDonguri *Donguri
	if nilDonguri.Enabled() {
		t.Error("nil provider must report disabled")
	}
	if _, ok := nilDonguri.session(context.Background()); ok {
		t.Error("nil provider must not yield a session")
	}
	nilDonguri.invalidate("") // panic したらあかんで
}

func TestDonguriNotAppliedToJBBS(t *testing.T) {
	service, mock := newMockJBBSService(t)
	service.SetDonguri(NewDonguri(DonguriConfig{Acorn: "manual-acorn-value"}))

	result, err := service.Post(context.Background(), jbbsThreadURL, "名無し", "", "テスト書き込みです")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
	}
	requests := mock.captured()
	if len(requests) != 1 {
		t.Fatalf("write.cgi requests = %d, want 1", len(requests))
	}
	if strings.Contains(requests[0].cookie, "acorn=") {
		t.Errorf("write.cgi cookie = %q, want no acorn on the したらば path", requests[0].cookie)
	}
}

// プロバイダ未設定のときは、jar の acorn（サーバー自身の警備員○の
// 識別や）を触らへんのやで。取り下げたらレベルがリセットされて
// まうからな。
func TestDonguriUnconfiguredKeepsGuardCookie(t *testing.T) {
	bbs := &mockDonguriBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	bbsURL, _ := url.Parse(bbsServer.URL)
	service.Jar.SetCookies(bbsURL, []*http.Cookie{{Name: "acorn", Value: "guard-zero-acorn", Path: "/"}})

	result, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
	}
	if req := bbs.captured()[0]; !strings.Contains(req.cookie, "acorn=guard-zero-acorn") {
		t.Errorf("cookie = %q, want the guard cookie untouched", req.cookie)
	}
}

// プロバイダ設定済みでも、ログインが失敗しとる間は jar の警備員○
// acorn を取り下げたらあかんのやで。毎回新しい警備員○になって、
// レベルが育たへんようになってまうからな。オプトアウト投稿でも
// 同じや（仕込んだ警備員● acorn だけが取り下げ対象や）。
func TestDonguriLoginFailureKeepsGuardCookie(t *testing.T) {
	login := &mockDonguriLogin{fail: true}
	bbs := &mockDonguriBBS{}
	service, _, threadURL := newDonguriService(t, login, bbs)
	bbsURL, _ := url.Parse(threadURL)
	service.Jar.SetCookies(bbsURL, []*http.Cookie{{Name: "acorn", Value: "guard-zero-acorn", Path: "/"}})

	for name, opts := range map[string]PostOptions{
		"opt-in with failing login": {},
		"opt-out":                   {NoDonguri: true},
	} {
		result, err := service.PostWithOptions(context.Background(), threadURL, "", "sage", "テスト書き込みです", opts)
		if err != nil {
			t.Fatalf("%s: PostWithOptions: %v", name, err)
		}
		if result.Kind != KindSuccess {
			t.Fatalf("%s: kind = %v, want success (%q)", name, result.Kind, result.Message)
		}
	}
	for i, req := range bbs.captured() {
		if !strings.Contains(req.cookie, "acorn=guard-zero-acorn") {
			t.Errorf("request %d cookie = %q, want the guard cookie kept", i, req.cookie)
		}
	}
}

// --- acorn 注入方式の回帰テストやで（WishList 12 二周目レビュー） ---
//
// 旧方式は警備員●の acorn を jar へ仕込んどったから、再起動後の
// オプトアウト投稿でも●が送られ、オプトイン1回で jar の警備員○の
// 識別が消えとったんや。今はリクエストごとに Cookie ヘッダへ注入
// するだけやから、jar の○は無傷で、オプトアウトは○のままやで。

func seedGuardAcorn(t *testing.T, service *Service, threadURL string) {
	t.Helper()
	bbsURL, err := url.Parse(threadURL)
	if err != nil {
		t.Fatalf("parse thread URL: %v", err)
	}
	service.Jar.SetCookies(bbsURL, []*http.Cookie{{Name: "acorn", Value: "guard-zero-acorn", Path: "/"}})
}

func jarAcorn(t *testing.T, service *Service, threadURL string) string {
	t.Helper()
	bbsURL, err := url.Parse(threadURL)
	if err != nil {
		t.Fatalf("parse thread URL: %v", err)
	}
	for _, cookie := range service.Jar.Cookies(bbsURL) {
		if cookie.Name == "acorn" {
			return cookie.Value
		}
	}
	return ""
}

func assertSingleAcorn(t *testing.T, cookie, want string) {
	t.Helper()
	if got := strings.Count(cookie, "acorn="); got != 1 {
		t.Errorf("cookie = %q, want exactly one acorn (no double-send)", cookie)
	}
	if !strings.Contains(cookie, "acorn="+want) {
		t.Errorf("cookie = %q, want acorn=%s", cookie, want)
	}
}

// オプトイン投稿でも jar の警備員○ acorn は消えへんし、
// オプトアウトはその○のままで出ていくんやで。二重送信もあらへん。
func TestDonguriOptInPreservesGuardAcornInJar(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	service, _, threadURL := newDonguriService(t, login, bbs)
	seedGuardAcorn(t, service, threadURL)

	post := func(opts PostOptions) {
		t.Helper()
		result, err := service.PostWithOptions(context.Background(), threadURL, "", "sage", "テスト書き込みです", opts)
		if err != nil {
			t.Fatalf("PostWithOptions: %v", err)
		}
		if result.Kind != KindSuccess {
			t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
		}
	}
	post(PostOptions{})
	if got := jarAcorn(t, service, threadURL); got != "guard-zero-acorn" {
		t.Errorf("jar acorn after opt-in = %q, want guard-zero-acorn preserved", got)
	}
	post(PostOptions{NoDonguri: true})
	post(PostOptions{})

	requests := bbs.captured()
	if len(requests) != 3 {
		t.Fatalf("bbs requests = %d, want 3", len(requests))
	}
	assertSingleAcorn(t, requests[0].cookie, "mock-acorn-1")
	assertSingleAcorn(t, requests[1].cookie, "guard-zero-acorn")
	assertSingleAcorn(t, requests[2].cookie, "mock-acorn-1")
	if got := jarAcorn(t, service, threadURL); got != "guard-zero-acorn" {
		t.Errorf("jar acorn at end = %q, want guard-zero-acorn preserved", got)
	}
}

// 再起動相当や: 同じ jar ファイルでサービスを作り直しても、
// オプトアウト投稿で警備員●は送られへんのやで。●は jar に
// 入っとらんからな。
func TestDonguriOptOutAfterRestartSendsGuardAcorn(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)
	jarPath := filepath.Join(t.TempDir(), "cookies.json")
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	newService := func() *Service {
		t.Helper()
		service, err := NewService(jarPath)
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		service.SetDonguri(NewDonguri(DonguriConfig{
			Email:    mockDonguriEmail,
			Password: mockDonguriPassword,
			LoginURL: loginServer.URL,
		}))
		return service
	}

	first := newService()
	seedGuardAcorn(t, first, threadURL)
	if _, err := first.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです"); err != nil {
		t.Fatalf("Post before restart: %v", err)
	}

	// 再起動や: jar ファイルはそのままで、プロバイダのキャッシュは空や。
	second := newService()
	result, err := second.PostWithOptions(context.Background(), threadURL, "", "sage", "テスト書き込みです", PostOptions{NoDonguri: true})
	if err != nil {
		t.Fatalf("PostWithOptions after restart: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
	}
	requests := bbs.captured()
	if len(requests) != 2 {
		t.Fatalf("bbs requests = %d, want 2", len(requests))
	}
	assertSingleAcorn(t, requests[0].cookie, "mock-acorn-1")
	assertSingleAcorn(t, requests[1].cookie, "guard-zero-acorn")
}

// ログイン失敗時は古い●を送り続けず、jar の警備員○へ
// フォールバックするんやで。
func TestDonguriLoginFailureFallsBackToGuardAcorn(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	service, donguri, threadURL := newDonguriService(t, login, bbs)
	clock := &fakeClock{t: time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)}
	donguri.now = clock.now
	seedGuardAcorn(t, service, threadURL)

	if _, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです"); err != nil {
		t.Fatalf("Post: %v", err)
	}
	// セッションが古くなって、再ログインも失敗する状況やで。
	login.mu.Lock()
	login.fail = true
	login.mu.Unlock()
	clock.advance(donguriSessionTTL + time.Minute)
	result, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです")
	if err != nil {
		t.Fatalf("Post with failing login: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success as guard-zero (%q)", result.Kind, result.Message)
	}
	requests := bbs.captured()
	assertSingleAcorn(t, requests[0].cookie, "mock-acorn-1")
	assertSingleAcorn(t, requests[1].cookie, "guard-zero-acorn")
}

// ●提示への応答で Set-Cookie: acorn が返ってきても、jar の
// 警備員○は上書きされへんのやで。次のオプトアウトが●に
// 化けたらあかんからな。
func TestDonguriResponseAcornDoesNotOverwriteGuardJar(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{respondAcorn: "response-acorn"}
	service, _, threadURL := newDonguriService(t, login, bbs)
	seedGuardAcorn(t, service, threadURL)

	if _, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです"); err != nil {
		t.Fatalf("Post: %v", err)
	}
	if got := jarAcorn(t, service, threadURL); got != "guard-zero-acorn" {
		t.Errorf("jar acorn = %q, want guard-zero-acorn (response acorn must not be stored)", got)
	}
	if _, err := service.PostWithOptions(context.Background(), threadURL, "", "sage", "テスト書き込みです", PostOptions{NoDonguri: true}); err != nil {
		t.Fatalf("PostWithOptions: %v", err)
	}
	requests := bbs.captured()
	assertSingleAcorn(t, requests[1].cookie, "guard-zero-acorn")
}

// 警備員●が枯れても jar の警備員○は無傷やで。無効化されるのは
// プロバイダ側だけや。
func TestDonguriBrokenOptInKeepsGuardJar(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	service, _, threadURL := newDonguriService(t, login, bbs)
	seedGuardAcorn(t, service, threadURL)

	result, err := service.Post(context.Background(), threadURL, "", "sage", "broken")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error for the broken acorn", result.Kind)
	}
	if got := jarAcorn(t, service, threadURL); got != "guard-zero-acorn" {
		t.Errorf("jar acorn = %q, want guard-zero-acorn untouched", got)
	}
	// オプトアウトはそのまま○で書けるんやで。
	result, err = service.PostWithOptions(context.Background(), threadURL, "", "sage", "テスト書き込みです", PostOptions{NoDonguri: true})
	if err != nil {
		t.Fatalf("PostWithOptions: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
	}
	assertSingleAcorn(t, bbs.captured()[1].cookie, "guard-zero-acorn")
}

// 警備員○が枯れたら jar から取り下げるんやで。プロバイダの
// キャッシュは失われへんから、次のオプトインは再ログインなしで
// ●を注入するんや。
func TestDonguriBrokenOptOutScrubsGuardJarOnly(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	service, _, threadURL := newDonguriService(t, login, bbs)
	seedGuardAcorn(t, service, threadURL)

	if _, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです"); err != nil {
		t.Fatalf("Post: %v", err)
	}
	result, err := service.PostWithOptions(context.Background(), threadURL, "", "sage", "broken", PostOptions{NoDonguri: true})
	if err != nil {
		t.Fatalf("PostWithOptions: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error for the broken guard acorn", result.Kind)
	}
	if got := jarAcorn(t, service, threadURL); got != "" {
		t.Errorf("jar acorn = %q, want scrubbed after the guard acorn broke", got)
	}
	if _, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです"); err != nil {
		t.Fatalf("Post after broken guard: %v", err)
	}
	if got := login.attemptCount(); got != 1 {
		t.Errorf("login attempts = %d, want 1 (provider cache survives a guard break)", got)
	}
	assertSingleAcorn(t, bbs.captured()[2].cookie, "mock-acorn-1")
}

// 旧方式の時代に jar へ仕込まれた● acorn は、今分かっとる●の値と
// 一致したら掃除されるんやで。手動ログインやったら再起動直後の
// オプトアウトでも●は送られへんのや。
func TestDonguriLegacyPlantedAcornScrubbedOnOptOut(t *testing.T) {
	bbs := &mockDonguriBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	service.SetDonguri(NewDonguri(DonguriConfig{Acorn: "manual-acorn-value"}))
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	// 旧方式が jar へ仕込んだ● acorn が残っとる状況やで。
	bbsURL, _ := url.Parse(threadURL)
	service.Jar.SetCookies(bbsURL, []*http.Cookie{{Name: "acorn", Value: "manual-acorn-value", Path: "/"}})

	result, err := service.PostWithOptions(context.Background(), threadURL, "", "sage", "テスト書き込みです", PostOptions{NoDonguri: true})
	if err != nil {
		t.Fatalf("PostWithOptions: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
	}
	if req := bbs.captured()[0]; strings.Contains(req.cookie, "acorn=") {
		t.Errorf("cookie = %q, want no acorn (legacy planted one scrubbed)", req.cookie)
	}
	if got := jarAcorn(t, service, threadURL); got != "" {
		t.Errorf("jar acorn = %q, want scrubbed", got)
	}
}

// 手動＋自動を両方設定したら手動が優先で、手動が枯れたら
// 自動ログインへ落ちるんやで。
func TestDonguriManualDeadFallsBackToAutoLogin(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	service.SetDonguri(NewDonguri(DonguriConfig{
		Email:    mockDonguriEmail,
		Password: mockDonguriPassword,
		Acorn:    "manual-acorn-value",
		LoginURL: loginServer.URL,
	}))
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	seedGuardAcorn(t, service, threadURL)

	// 1回目は手動 acorn が優先されて、枯れたと返ってくるんやで。
	result, err := service.Post(context.Background(), threadURL, "", "sage", "broken")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error for the broken manual acorn", result.Kind)
	}
	if got := login.attemptCount(); got != 0 {
		t.Errorf("login attempts = %d, want 0 while the manual acorn lives", got)
	}
	// 次は自動ログインへ落ちるんやで。
	result, err = service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです")
	if err != nil {
		t.Fatalf("Post after manual broke: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (%q)", result.Kind, result.Message)
	}
	if got := login.attemptCount(); got != 1 {
		t.Errorf("login attempts = %d, want 1 (auto login after the manual one died)", got)
	}
	requests := bbs.captured()
	assertSingleAcorn(t, requests[0].cookie, "manual-acorn-value")
	assertSingleAcorn(t, requests[1].cookie, "mock-acorn-1")
	if got := jarAcorn(t, service, threadURL); got != "guard-zero-acorn" {
		t.Errorf("jar acorn = %q, want guard-zero-acorn preserved", got)
	}
}

// 確認画面経由でも注入は同じやで。初回も再送信も●が1つだけ
// 付いて、jar の警備員○は無傷や。
func TestDonguriConfirmationInjectionPreservesGuardJar(t *testing.T) {
	login := &mockDonguriLogin{}
	bbs := &mockDonguriBBS{}
	service, _, threadURL := newDonguriService(t, login, bbs)
	seedGuardAcorn(t, service, threadURL)

	result, err := service.Post(context.Background(), threadURL, "", "sage", "confirm-donguri")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindConfirmation || result.Confirmation == nil {
		t.Fatalf("kind = %v, want confirmation (%q)", result.Kind, result.Message)
	}
	result, err = service.Confirm(context.Background(), result.Confirmation.Token)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("confirm kind = %v, want success (%q)", result.Kind, result.Message)
	}
	requests := bbs.captured()
	if len(requests) != 2 {
		t.Fatalf("bbs requests = %d, want 2", len(requests))
	}
	for _, req := range requests {
		assertSingleAcorn(t, req.cookie, "mock-acorn-1")
	}
	if got := jarAcorn(t, service, threadURL); got != "guard-zero-acorn" {
		t.Errorf("jar acorn = %q, want guard-zero-acorn preserved", got)
	}
}

// 注入は acorn だけ差し替えるんやで。UPLIFT の sid や MonaTicket
// みたいな他の cookie はそのまま運ばれるんや（UPLIFT 併用や）。
func TestDonguriInjectionPreservesOtherCookies(t *testing.T) {
	donguriLogin := &mockDonguriLogin{}
	upliftLogin := &mockUpliftLogin{}
	bbs := &mockDonguriBBS{}
	donguriLoginServer := httptest.NewServer(http.HandlerFunc(donguriLogin.handler))
	t.Cleanup(donguriLoginServer.Close)
	upliftLoginServer := upliftLogin.start(t)
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	service.SetDonguri(NewDonguri(DonguriConfig{
		Email:    mockDonguriEmail,
		Password: mockDonguriPassword,
		LoginURL: donguriLoginServer.URL,
	}))
	service.SetUplift(NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: upliftLoginServer.URL,
	}))
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	seedGuardAcorn(t, service, threadURL)
	bbsURL, _ := url.Parse(threadURL)
	service.Jar.SetCookies(bbsURL, []*http.Cookie{
		{Name: "MonaTicket", Value: "mona-ticket-value", Path: "/"},
	})

	if _, err := service.Post(context.Background(), threadURL, "", "sage", "テスト書き込みです"); err != nil {
		t.Fatalf("Post: %v", err)
	}
	cookie := bbs.captured()[0].cookie
	assertSingleAcorn(t, cookie, "mock-acorn-1")
	if !strings.Contains(cookie, "sid=mock-sid-1") {
		t.Errorf("cookie = %q, want the UPLIFT sid preserved", cookie)
	}
	if !strings.Contains(cookie, "MonaTicket=mona-ticket-value") {
		t.Errorf("cookie = %q, want the MonaTicket preserved", cookie)
	}
}

func TestDonguriDefaultSessionTTL(t *testing.T) {
	d := NewDonguri(DonguriConfig{
		Email:    mockDonguriEmail,
		Password: mockDonguriPassword,
	})
	if d == nil {
		t.Fatal("NewDonguri returned nil")
	}
	if d.sessionTTL != 6*time.Hour {
		t.Fatalf("donguri default sessionTTL = %v, want 6h", d.sessionTTL)
	}
}
