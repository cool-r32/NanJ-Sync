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

// uplift_test.go は UPLIFT メンバーシップセッションを、モックのログインエンドポイントとモックの bbs.cgi に対して試すんやで。テストは決して実際の UPLIFT や 5ch には届かへんのや。ログイン URL はモックのやつで、板ホストもモックのやつやで。

const (
	mockUpliftEmail    = "mock-user@example.com"
	mockUpliftPassword = "mock-password-123"
)

// fakeClock はプロバイダのペーシングの継ぎ目向けに手動で進める時計やで（セッション TTL、ログインバックオフや）。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// loginRequest はモックが受け取ったログイン POST 1つやで。
type loginRequest struct {
	form        url.Values
	rawBody     string
	referer     string
	accept      string
	acceptLang  string
	userAgent   string
	contentType string
	cookie      string
}

// mockUpliftLogin は UPLIFT ログインエンドポイントの代わりを務めるんやで。実際のやり取りをモデルにしとるんや。フォームフィールドは usr/pwd や（末尾の空の log フィールドも含むで）。成功は sid cookie をセットするんや（サービスが自身のページ向けにセットする uid cookie と一緒にや）。間違った認証情報はログインフォームをまた返すんや。sid cookie の無い 200 やから、cookie が成功シグナルなんやで。fail は全試行を 403 にするんや。redirectMode は成功を、クライアントが追わなあかんリダイレクトで返すんや。retry405 は最初の試行を 405 にして、リトライが運ばなあかんプローブ cookie をセットするんやで。
type mockUpliftLogin struct {
	mu           sync.Mutex
	attempts     int
	fail         bool
	redirectMode bool
	retry405     bool
	requests     []loginRequest
}

func (m *mockUpliftLogin) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(raw))
	m.mu.Lock()
	m.attempts++
	attempt := m.attempts
	m.requests = append(m.requests, loginRequest{
		form:        form,
		rawBody:     string(raw),
		referer:     r.Header.Get("Referer"),
		accept:      r.Header.Get("Accept"),
		acceptLang:  r.Header.Get("Accept-Language"),
		userAgent:   r.Header.Get("User-Agent"),
		contentType: r.Header.Get("Content-Type"),
		cookie:      r.Header.Get("Cookie"),
	})
	fail, redirectMode, retry405 := m.fail, m.redirectMode, m.retry405
	m.mu.Unlock()

	if fail {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if retry405 && attempt == 1 {
		w.Header().Set("Set-Cookie", "uplift_probe=first; Path=/")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if form.Get("usr") != mockUpliftEmail || form.Get("pwd") != mockUpliftPassword {
		// 実際のサービスはログインフォームをまた返すんやで。
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><form method="POST" action="/log">ログイン</form></body></html>`))
		return
	}
	sid := fmt.Sprintf("mock-sid-%d", attempt)
	w.Header().Add("Set-Cookie", "uid=mock-uid; Path=/")
	w.Header().Add("Set-Cookie", "sid="+sid+"; Path=/")
	if redirectMode {
		w.Header().Set("Location", "/dashboard")
		w.WriteHeader(http.StatusFound)
		return
	}
	_, _ = w.Write([]byte("ok"))
}

// start はモックを、リダイレクトモードが着地するダッシュボードページと一緒に提供するんやで。
func (m *mockUpliftLogin) start(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", m.handler)
	mux.HandleFunc("/dashboard", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("logged in"))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func (m *mockUpliftLogin) attemptCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attempts
}

func (m *mockUpliftLogin) captured() []loginRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]loginRequest{}, m.requests...)
}

// mockUpliftBBS は UPLIFT テスト向けの bbs.cgi モックやで。全リクエストの Cookie ヘッダを記録するんや。メッセージ "need-uplift" には「UPLIFTへのログインが必要です」拒否で答えて、それ以外は全部成功するんやで。
type mockUpliftBBS struct {
	mu       sync.Mutex
	requests []capturedRequest
}

func (m *mockUpliftBBS) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	fields := decodePostedForm(raw)
	m.mu.Lock()
	m.requests = append(m.requests, capturedRequest{fields: fields, cookie: r.Header.Get("Cookie")})
	m.mu.Unlock()

	writeSJIS := func(page string) {
		encoded, err := EncodeSJIS(page)
		if err != nil {
			panic(err)
		}
		w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
		_, _ = w.Write(encoded)
	}
	message, _ := fieldValue(fields, "MESSAGE")
	if message == "need-uplift" {
		writeSJIS(`<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - UPLIFTへのログインが必要です。UPLIFTにログインしてから書き込んでください。</body></html>`)
		return
	}
	writeSJIS(successPage())
}

func (m *mockUpliftBBS) captured() []capturedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]capturedRequest{}, m.requests...)
}

func TestUpliftLoginAttachesSIDAndCaches(t *testing.T) {
	login := &mockUpliftLogin{}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)

	bbs := &mockUpliftBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	clock := &fakeClock{t: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	})
	uplift.now = clock.now
	service.SetUplift(uplift)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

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
		if !strings.Contains(req.cookie, "sid=mock-sid-1") {
			t.Errorf("request %d cookie = %q, want it to carry sid=mock-sid-1", i, req.cookie)
		}
	}
}

func TestUpliftSessionAgingTriggersRelogin(t *testing.T) {
	login := &mockUpliftLogin{}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)

	bbs := &mockUpliftBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	clock := &fakeClock{t: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	})
	uplift.now = clock.now
	service.SetUplift(uplift)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	post := func() {
		t.Helper()
		result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
		if err != nil {
			t.Fatalf("Post: %v", err)
		}
		if result.Kind != KindSuccess {
			t.Fatalf("kind = %v, want success", result.Kind)
		}
	}

	post()
	clock.advance(upliftSessionTTL + time.Hour)
	post()

	if got := login.attemptCount(); got != 2 {
		t.Errorf("login attempts = %d, want 2 after the session aged out", got)
	}
	requests := bbs.captured()
	if len(requests) != 2 {
		t.Fatalf("bbs requests = %d, want 2", len(requests))
	}
	if !strings.Contains(requests[1].cookie, "sid=mock-sid-2") {
		t.Errorf("second request cookie = %q, want the renewed sid=mock-sid-2", requests[1].cookie)
	}
}

func TestUpliftLoginFailureDegradesAndBacksOff(t *testing.T) {
	login := &mockUpliftLogin{fail: true}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)

	bbs := &mockUpliftBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	clock := &fakeClock{t: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	})
	uplift.now = clock.now
	service.SetUplift(uplift)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	//立て続けの2投稿やで。両方ともセッションなしで成功せなあかんのや（失敗が投稿をブロックすることは決してあらへんのや）。失敗したログインは2つ目向けにリトライしたらあかんのやで。
	for i := 0; i < 2; i++ {
		result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
		if err != nil {
			t.Fatalf("Post %d: %v", i, err)
		}
		if result.Kind != KindSuccess {
			t.Fatalf("Post %d kind = %v, want success despite the UPLIFT failure", i, result.Kind)
		}
	}
	if got := login.attemptCount(); got != 1 {
		t.Errorf("login attempts = %d, want 1 (failures back off)", got)
	}
	for i, req := range bbs.captured() {
		if strings.Contains(req.cookie, "sid=") {
			t.Errorf("request %d cookie = %q, want no sid after a failed login", i, req.cookie)
		}
	}

	// バックオフウィンドウの後、後の投稿がまた試すんやで。まだ失敗しとるけど、投稿はまだブロックせんのや。
	clock.advance(upliftLoginBackoff + time.Minute)
	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post after backoff: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}
	if got := login.attemptCount(); got != 2 {
		t.Errorf("login attempts = %d, want 2 after the backoff elapsed", got)
	}
}

func TestUpliftLoginRequiredInvalidatesSID(t *testing.T) {
	login := &mockUpliftLogin{}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)

	bbs := &mockUpliftBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	clock := &fakeClock{t: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	})
	uplift.now = clock.now
	service.SetUplift(uplift)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	// 拒否された投稿やで。そのエラーとして分類されて、まさに1回だけ送られるんや（自動リトライはあらへんのや）。当時現行やった SID を運ぶんやで。
	result, err := service.Post(context.Background(), threadURL, "", "", "need-uplift")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error for the login-required refusal", result.Kind)
	}
	requests := bbs.captured()
	if len(requests) != 1 {
		t.Fatalf("bbs requests = %d, want exactly 1 (no retry of the refused post)", len(requests))
	}
	if !strings.Contains(requests[0].cookie, "sid=mock-sid-1") {
		t.Errorf("refused request cookie = %q, want sid=mock-sid-1 attached", requests[0].cookie)
	}

	// 直後、再ログインはペーシングされるんやで。次の投稿はログインエンドポイントを叩くんやなく、セッションなしで出ていくんや。
	if _, err := service.Post(context.Background(), threadURL, "", "", "テスト"); err != nil {
		t.Fatalf("Post after refusal: %v", err)
	}
	if got := login.attemptCount(); got != 1 {
		t.Errorf("login attempts = %d, want still 1 inside the pacing window", got)
	}

	// ペーシングウィンドウが過ぎたら、次の投稿はまたログインして、新しい SID を運ぶんやで。
	clock.advance(upliftLoginBackoff + time.Minute)
	result, err = service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post after pacing: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}
	if got := login.attemptCount(); got != 2 {
		t.Errorf("login attempts = %d, want 2 after invalidation + pacing", got)
	}
	requests = bbs.captured()
	if last := requests[len(requests)-1]; !strings.Contains(last.cookie, "sid=mock-sid-2") {
		t.Errorf("last request cookie = %q, want the fresh sid=mock-sid-2", last.cookie)
	}
}

func TestUpliftDirectSIDSkipsLogin(t *testing.T) {
	login := &mockUpliftLogin{}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)

	bbs := &mockUpliftBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	uplift := NewUplift(UpliftConfig{SID: "operator-supplied-sid", LoginURL: loginServer.URL})
	service.SetUplift(uplift)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}
	if got := login.attemptCount(); got != 0 {
		t.Errorf("login attempts = %d, want 0 with a directly supplied SID", got)
	}
	requests := bbs.captured()
	if len(requests) != 1 || !strings.Contains(requests[0].cookie, "sid=operator-supplied-sid") {
		t.Errorf("requests = %+v, want one carrying sid=operator-supplied-sid", requests)
	}
}

// ログインの成功はリダイレクトとして届くこともあるんやで。sid cookie はリダイレクトレスポンスにセットされて、チェーンが 200 に落ち着いたらセッションとして数えるんや。
func TestUpliftLoginRedirectYieldsSID(t *testing.T) {
	login := &mockUpliftLogin{redirectMode: true}
	loginServer := login.start(t)

	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	})
	sid, ok := uplift.session(context.Background())
	if !ok || sid != "mock-sid-1" {
		t.Errorf("session = %q, %v; want the SID set on the login redirect", sid, ok)
	}
}

// やり取り自身のワイヤー形状やで。usr/pwd/log フォームが順序どおりや（メールアドレスの "@" はパーセントエンコードや）。ログインページが Referer で、参照クライアントの Accept / Accept-Language やで。
func TestUpliftLoginRequestShape(t *testing.T) {
	login := &mockUpliftLogin{}
	loginServer := login.start(t)

	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	})
	if _, err := uplift.login(context.Background()); err != nil {
		t.Fatalf("login: %v", err)
	}
	requests := login.captured()
	if len(requests) != 1 {
		t.Fatalf("login requests = %d, want 1", len(requests))
	}
	req := requests[0]
	wantBody := "usr=mock-user%40example.com&pwd=mock-password-123&log="
	if req.rawBody != wantBody {
		t.Errorf("login body = %q, want %q", req.rawBody, wantBody)
	}
	if want := loginServer.URL + "/login"; req.referer != want {
		t.Errorf("Referer = %q, want %q", req.referer, want)
	}
	if req.accept != upliftLoginAccept {
		t.Errorf("Accept = %q, want %q", req.accept, upliftLoginAccept)
	}
	if req.acceptLang != "ja" {
		t.Errorf("Accept-Language = %q, want ja", req.acceptLang)
	}
	if req.contentType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q, want application/x-www-form-urlencoded", req.contentType)
	}
	if req.userAgent != DefaultUserAgent {
		t.Errorf("User-Agent = %q, want the posting UA %q", req.userAgent, DefaultUserAgent)
	}
}

// 405 は休止が過ぎたらリトライされるんやで。リトライは失敗した試行がセットした cookie を運ぶんや。
func TestUpliftLoginRetries405(t *testing.T) {
	login := &mockUpliftLogin{retry405: true}
	loginServer := login.start(t)

	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	})
	sid, ok := uplift.session(context.Background())
	if !ok || sid != "mock-sid-2" {
		t.Fatalf("session = %q, %v; want the SID from the retried attempt", sid, ok)
	}
	if got := login.attemptCount(); got != 2 {
		t.Fatalf("login attempts = %d, want 2 (405 then success)", got)
	}
	requests := login.captured()
	if !strings.Contains(requests[1].cookie, "uplift_probe=first") {
		t.Errorf("retry Cookie = %q, want it to carry the failed attempt's uplift_probe cookie", requests[1].cookie)
	}
}

// デフォルトエンドポイントは確認済みの本番フォームエンドポイントやで（uplift.5ch.io/log や。/login ページのフォームのターゲットや）。その Referer はログインページやで。
func TestUpliftDefaultLoginEndpoint(t *testing.T) {
	if DefaultUpliftLoginURL != "https://uplift.5ch.io/log" {
		t.Errorf("DefaultUpliftLoginURL = %q, want https://uplift.5ch.io/log", DefaultUpliftLoginURL)
	}
	uplift := NewUplift(UpliftConfig{Email: mockUpliftEmail, Password: mockUpliftPassword})
	if uplift.loginReferer != "https://uplift.5ch.io/login" {
		t.Errorf("default login Referer = %q, want https://uplift.5ch.io/login", uplift.loginReferer)
	}
}

func TestUpliftLoginErrorsHideCredentials(t *testing.T) {
	// ページにパスワードを映し返すログインエンドポイント（行儀の悪いサーバーや）でも、生むのは静的エラーだけやで。やり取りの部分は表面に出たらあかんのや。
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		fmt.Fprintf(w, "welcome back, your password is %s", r.Form.Get("pwd"))
	}))
	defer echo.Close()

	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: echo.URL,
	})
	_, err := uplift.login(context.Background())
	if err == nil {
		t.Fatal("login against an answer with no session must fail")
	}
	if strings.Contains(err.Error(), mockUpliftPassword) || strings.Contains(err.Error(), mockUpliftEmail) {
		t.Errorf("login error leaks credential material: %q", err.Error())
	}

	// トランスポート失敗（エンドポイントが落ちとるんや）も同じ静的エラーやで。ラップされた url.Error やあらへんのや。
	down := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	downURL := down.URL
	down.Close()
	uplift = NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: downURL,
	})
	_, err = uplift.login(context.Background())
	if err == nil {
		t.Fatal("login against a down endpoint must fail")
	}
	if strings.Contains(err.Error(), mockUpliftPassword) || strings.Contains(err.Error(), downURL) {
		t.Errorf("login error leaks request detail: %q", err.Error())
	}
}

func TestNewUpliftIncompleteConfig(t *testing.T) {
	for name, cfg := range map[string]UpliftConfig{
		"empty":          {},
		"email only":     {Email: mockUpliftEmail},
		"password only":  {Password: mockUpliftPassword},
		"login URL only": {LoginURL: "http://127.0.0.1/login"},
	} {
		if got := NewUplift(cfg); got != nil {
			t.Errorf("%s: NewUplift = %v, want nil (disabled)", name, got)
		}
	}
	if got := NewUplift(UpliftConfig{SID: "x"}); got == nil || !got.Enabled() {
		t.Errorf("SID only: NewUplift = %v, want an enabled provider", got)
	}
	if got := NewUplift(UpliftConfig{Email: mockUpliftEmail, Password: mockUpliftPassword}); got == nil || !got.Enabled() {
		t.Errorf("credentials: NewUplift = %v, want an enabled provider", got)
	}
	var nilUplift *Uplift
	if nilUplift.Enabled() {
		t.Error("nil provider must report disabled")
	}
	if _, ok := nilUplift.session(context.Background()); ok {
		t.Error("nil provider must not yield a session")
	}
}

func TestUpliftNotAppliedToJBBS(t *testing.T) {
	service, mock := newMockJBBSService(t)
	service.SetUplift(NewUplift(UpliftConfig{SID: "operator-supplied-sid"}))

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
	if strings.Contains(requests[0].cookie, "sid=") {
		t.Errorf("write.cgi cookie = %q, want no UPLIFT sid on the したらば path", requests[0].cookie)
	}
}
