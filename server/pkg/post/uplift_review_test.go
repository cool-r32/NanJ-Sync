package post

// UPLIFT 統合向けの 2 回目レビューのテストである。これらは
// 実装テストが表明しなかったワイヤーレベルの挙動を検証する（劣化状態で実際にサーバーを出ていく Cookie ヘッダが何か、遅いログインが投稿タイムアウトとどう相互作用するか、認証情報が決して送られない場所はどこか）。
// TestProbe* という名前は、それらを生んだレビューから保持している。各自がそのレビューが見つけて修正した欠陥を固定する
// （合格しているものについては、レビューが検証した不変条件である）。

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

// delayingUpliftLogin は固定の遅延の後に SID を発行し、試行回数を数える。
type delayingUpliftLogin struct {
	mu       sync.Mutex
	attempts int
	delay    time.Duration
}

func (m *delayingUpliftLogin) handler(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	m.mu.Lock()
	m.attempts++
	n := m.attempts
	m.mu.Unlock()
	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	w.Header().Set("Set-Cookie", fmt.Sprintf("sid=delayed-sid-%d; Path=/", n))
	_, _ = w.Write([]byte("ok"))
}

func (m *delayingUpliftLogin) attemptCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attempts
}

// delayingBBS は固定の遅延の後に成功し、cookie を記録する。
type delayingBBS struct {
	mu       sync.Mutex
	requests []capturedRequest
	delay    time.Duration
}

func (m *delayingBBS) handler(w http.ResponseWriter, r *http.Request) {
	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	m.mu.Lock()
	m.requests = append(m.requests, capturedRequest{cookie: r.Header.Get("Cookie")})
	m.mu.Unlock()
	encoded, err := EncodeSJIS(successPage())
	if err != nil {
		panic(err)
	}
	w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
	_, _ = w.Write(encoded)
}

func (m *delayingBBS) captured() []capturedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]capturedRequest{}, m.requests...)
}

func newProbeService(t *testing.T) *Service {
	t.Helper()
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return service
}

// Probe 1: bbs.cgi が投稿を「ログインが必要」で拒否し、プロバイダがその SID を無効化した後、ペーシングウィンドウ内の次の投稿は sid が全くない状態で送信されることが期待される。設計では、保証されたセッションがない投稿はまさに従来の未登録投稿と同じであると定めている。jar がまだ拒否された SID を提示していたら、不変条件はワイヤーレベルで壊れている。
func TestProbeStaleSIDAfterRefusal(t *testing.T) {
	login := &mockUpliftLogin{}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)
	bbs := &mockUpliftBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newProbeService(t)
	clock := &fakeClock{t: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	})
	uplift.now = clock.now
	service.SetUplift(uplift)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	if _, err := service.Post(context.Background(), threadURL, "", "", "need-uplift"); err != nil {
		t.Fatalf("Post refused: %v", err)
	}
	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post after refusal: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}
	requests := bbs.captured()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	if strings.Contains(requests[1].cookie, "sid=") {
		t.Errorf("post after refusal cookie = %q, want NO sid (the refused SID must not be presented again)", requests[1].cookie)
	}
}

// Probe 2: 以前の UPLIFT 有効な実行から永続 jar に残っている sid は、運営者が認証情報を削除した場合（プロバイダが取り付けられていない場合）に提示してはいけない。オプトインはオプトインである。
func TestProbePlantedSIDWithoutProvider(t *testing.T) {
	bbs := &mockUpliftBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newProbeService(t)
	// prepareUplift が仕込むのとまさに同じ方法で jar を事前に仕込む。
	target, _ := url.Parse(bbsServer.URL + "/test/bbs.cgi")
	service.Jar.SetCookies(target, []*http.Cookie{{Name: "sid", Value: "leftover-sid", Path: "/"}})

	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}
	requests := bbs.captured()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	if strings.Contains(requests[0].cookie, "sid=") {
		t.Errorf("cookie = %q, want NO sid when UPLIFT is not configured", requests[0].cookie)
	}
}

// Probe 3: 遅いログインが、自身の先行する投稿を飢餓状態にしてはいけない。投稿タイムアウトが 2s で、1.2s のログインの後に 1.0s の bbs.cgi 往復が続くと収まらない。投稿は期限切れで死ぬのではなく、未登録へ劣化して成功する必要がある。
func TestProbeSlowLoginStarvesPost(t *testing.T) {
	login := &delayingUpliftLogin{delay: 1200 * time.Millisecond}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)
	bbs := &delayingBBS{delay: 1000 * time.Millisecond}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newProbeService(t)
	service.Timeout = 2 * time.Second
	service.SetUplift(NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	}))
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post errored (login starved the post): %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success (degraded to unregistered)", result.Kind)
	}
}

// Probe 4: 健全な遅いケースである。10s の投稿タイムアウト内での 4s ログインは完了し、投稿は SID を運ぶ。
func TestProbeSlowLoginWithinBudget(t *testing.T) {
	login := &delayingUpliftLogin{delay: 4 * time.Second}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)
	bbs := &delayingBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newProbeService(t)
	service.Timeout = 10 * time.Second
	service.SetUplift(NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	}))
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}
	requests := bbs.captured()
	if len(requests) != 1 || !strings.Contains(requests[0].cookie, "sid=delayed-sid-1") {
		t.Errorf("requests = %+v, want one carrying sid=delayed-sid-1", requests)
	}
}

// Probe 5: 並行投稿はログインを 1 つ共有する（ログインの嵐は起きない）。
func TestProbeConcurrentPostsSingleLogin(t *testing.T) {
	login := &delayingUpliftLogin{delay: 300 * time.Millisecond}
	loginServer := httptest.NewServer(http.HandlerFunc(login.handler))
	t.Cleanup(loginServer.Close)
	bbs := &mockUpliftBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newProbeService(t)
	service.SetUplift(NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	}))
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
			if err == nil && result.Kind != KindSuccess {
				err = fmt.Errorf("kind = %v", result.Kind)
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent Post %d: %v", i, err)
		}
	}
	if got := login.attemptCount(); got != 1 {
		t.Errorf("login attempts = %d, want 1 for 5 concurrent posts", got)
	}
}

// recordingTransport はネットワークなしで応答し、呼ばれたかどうかを記録する。
type recordingTransport struct {
	called bool
}

func (rt *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.called = true
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Set-Cookie": {"sid=transport-sid; Path=/"}},
		Body:       io.NopCloser(strings.NewReader("ok")),
		Request:    req,
	}, nil
}

// Probe 7: 認証情報はリモートホストへ平文で決して POST してはいけない。http:// の UPLIFT_LOGIN_URL（ありうる運営者のタイプミス）は、何も送られる前にやり取りを止める必要がある。同じ種類のホストへの https はそのまま進む。
func TestProbeLoginRefusesPlaintextRemote(t *testing.T) {
	rt := &recordingTransport{}
	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: "http://203.0.113.10/login",
	})
	uplift.client = &http.Client{Transport: rt}
	if _, err := uplift.login(context.Background()); err == nil {
		t.Fatal("login over plaintext http to a remote host must fail")
	}
	if rt.called {
		t.Error("the credential exchange was sent over plaintext http")
	}

	rt2 := &recordingTransport{}
	uplift = NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: "https://uplift.example/login",
	})
	uplift.client = &http.Client{Transport: rt2}
	sid, err := uplift.login(context.Background())
	if err != nil || sid != "transport-sid" {
		t.Errorf("https login = %q, %v; want the transported SID", sid, err)
	}
	if !rt2.called {
		t.Error("https login never reached the transport")
	}
}

// Probe 6: 確認の再送信も SID を運ぶ（同じ submit 経路と同じ jar を通るため）。
func TestProbeConfirmCarriesSID(t *testing.T) {
	bbs := &mockBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newProbeService(t)
	service.SetUplift(NewUplift(UpliftConfig{SID: "operator-supplied-sid"}))
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	result, err := service.Post(context.Background(), threadURL, "", "", "confirm-me please")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindConfirmation || result.Confirmation == nil {
		t.Fatalf("kind = %v, want a relayed confirmation", result.Kind)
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
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	for i, req := range requests {
		if !strings.Contains(req.cookie, "sid=operator-supplied-sid") {
			t.Errorf("request %d cookie = %q, want the UPLIFT sid attached", i, req.cookie)
		}
	}
}
