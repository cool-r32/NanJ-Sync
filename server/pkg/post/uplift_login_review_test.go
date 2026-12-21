package post

// UPLIFT ログインフォーム修正と MonaTicket/BAN フェイルセーフ向けの2回目レビューのプローブやで。各 TestProbe* は、レビューがワイヤーか jar レベルで測定した挙動を1つ固定するんや。実際のログインやり取りが頼る cookie の形、スクラブの正確な範囲、独立した2つのトリガーシグナル、ログインの試行規律、確認の再送信へのスクラブの到達やで。

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Probe A やで。実際のサービスが使う cookie の形に対する sidFromJar や。uplift.5ch.io からセットされた sid で、Domain=5ch.io、Path=/ のやつは、ログイン URL で問い合わせたら見つからなあかんのやで。uid だけの jar はセッションと間違えたらあかんのや。別のパスにスコープされた sid は見つかったらあかんのやで（フェイルセーフ方向や）。
func TestProbeASIDFromJarRealShapes(t *testing.T) {
	loginURL, _ := url.Parse("https://uplift.5ch.io/log")

	jar, _ := cookiejar.New(nil)
	jar.SetCookies(loginURL, []*http.Cookie{
		{Name: "uid", Value: "u123", Domain: "5ch.io", Path: "/"},
		{Name: "sid", Value: "real-sid", Domain: "5ch.io", Path: "/"},
	})
	if got := sidFromJar(jar, loginURL); got != "real-sid" {
		t.Errorf("domain-cookie sid: got %q, want real-sid", got)
	}

	jar2, _ := cookiejar.New(nil)
	jar2.SetCookies(loginURL, []*http.Cookie{
		{Name: "uid", Value: "u123", Domain: "5ch.io", Path: "/"},
	})
	if got := sidFromJar(jar2, loginURL); got != "" {
		t.Errorf("uid-only jar: got %q, want empty", got)
	}

	jar3, _ := cookiejar.New(nil)
	jar3.SetCookies(loginURL, []*http.Cookie{
		{Name: "sid", Value: "host-sid", Path: "/"},
	})
	if got := sidFromJar(jar3, loginURL); got != "host-sid" {
		t.Errorf("host-only sid: got %q, want host-sid", got)
	}

	jar4, _ := cookiejar.New(nil)
	jar4.SetCookies(loginURL, []*http.Cookie{
		{Name: "sid", Value: "scoped-sid", Path: "/other/"},
	})
	if got := sidFromJar(jar4, loginURL); got != "" {
		t.Errorf("path-scoped sid: got %q, want empty (outside the login URL's path)", got)
	}
}

// scrubBBS はフェイルセーフの範囲プローブ向けに設定可能な bbs.cgi モックやで。
type scrubBBS struct {
	mu       sync.Mutex
	requests []capturedRequest
	header   http.Header
	page     string
}

func (m *scrubBBS) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.requests = append(m.requests, capturedRequest{fields: decodePostedForm(raw), cookie: r.Header.Get("Cookie")})
	header, page := m.header, m.page
	m.mu.Unlock()
	for key, values := range header {
		for _, v := range values {
			w.Header().Add(key, v)
		}
	}
	encoded, err := EncodeSJIS(page)
	if err != nil {
		panic(err)
	}
	w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
	_, _ = w.Write(encoded)
}

func (m *scrubBBS) captured() []capturedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]capturedRequest{}, m.requests...)
}

func jarCookieNames(jar *Jar, rawURL string) map[string]string {
	u, _ := url.Parse(rawURL)
	out := map[string]string{}
	for _, c := range jar.Cookies(u) {
		out[c.Name] = c.Value
	}
	return out
}

func newScrubService(t *testing.T) *Service {
	t.Helper()
	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return service
}

// Probe B やで。フェイルセーフはまさに MonaTicket と BAN を捨てるんや。UPLIFT sid（静的 SID から prepareUplift が仕込んだやつや）、acorn cookie、無関係な cookie は生き残らなあかんのやで。
func TestProbeBScrubScopeLimited(t *testing.T) {
	bbs := &scrubBBS{
		header: http.Header{
			"X-Chx-Error": {"E4000 Reject your post"},
			"Set-Cookie":  {"BAN=BOONBOONBOON; Path=/"},
		},
		page: `<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - ただ今あなたの投稿を拒否しております。</body></html>`,
	}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newScrubService(t)
	service.SetUplift(NewUplift(UpliftConfig{SID: "probe-static-sid"}))
	bbsURL := bbsServer.URL + "/test/bbs.cgi"
	u, _ := url.Parse(bbsURL)
	service.Jar.SetCookies(u, []*http.Cookie{
		{Name: "MonaTicket", Value: "old-ticket", Path: "/"},
		{Name: "acorn", Value: "acorn-value", Path: "/"},
		{Name: "other", Value: "keep-me", Path: "/"},
	})
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error", result.Kind)
	}
	if !strings.Contains(result.Message, "MonaTicket") {
		t.Errorf("message = %q, want the stale-session explanation", result.Message)
	}
	cookies := jarCookieNames(service.Jar, bbsURL)
	if _, ok := cookies["MonaTicket"]; ok {
		t.Error("MonaTicket survived the scrub")
	}
	if _, ok := cookies["BAN"]; ok {
		t.Error("BAN survived the scrub")
	}
	if _, ok := cookies["sid"]; ok {
		t.Errorf("sid = %q, want sid kept out of persistent jar", cookies["sid"])
	}
	if sid, ok := service.uplift.session(context.Background()); !ok || sid != "probe-static-sid" {
		t.Errorf("uplift session after scrub = (%q, %v), want probe-static-sid", sid, ok)
	}
	if cookies["acorn"] != "acorn-value" {
		t.Errorf("acorn = %q, want it untouched by the scrub", cookies["acorn"])
	}
	if cookies["other"] != "keep-me" {
		t.Errorf("unrelated cookie = %q, want it untouched", cookies["other"])
	}
}

// Probe C やで。誤発はあらへんのや。新しい MonaTicket を発行する通常の成功した答え（E4000 も BAN もあらへんのや）は、チケットを jar に保持せなあかんのやで。
func TestProbeCScrubDoesNotFireOnSuccess(t *testing.T) {
	bbs := &scrubBBS{
		header: http.Header{"Set-Cookie": {"MonaTicket=fresh-ticket; Path=/"}},
		page:   successPage(),
	}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newScrubService(t)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}
	cookies := jarCookieNames(service.Jar, bbsServer.URL+"/test/bbs.cgi")
	if cookies["MonaTicket"] != "fresh-ticket" {
		t.Errorf("MonaTicket = %q, want the freshly issued ticket retained", cookies["MonaTicket"])
	}
}

// Probe D やで。BAN cookie シグナルだけ（X-Chx-Error ヘッダはあらへんのや）でスクラブが発動するんやで。
func TestProbeDScrubOnBANOnly(t *testing.T) {
	bbs := &scrubBBS{
		header: http.Header{"Set-Cookie": {"BAN=BOONBOONBOON; Path=/"}},
		page:   `<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - 当分お断りしています [BANBANBAN]</body></html>`,
	}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newScrubService(t)
	bbsURL := bbsServer.URL + "/test/bbs.cgi"
	u, _ := url.Parse(bbsURL)
	service.Jar.SetCookies(u, []*http.Cookie{{Name: "MonaTicket", Value: "old-ticket", Path: "/"}})
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want error", result.Kind)
	}
	cookies := jarCookieNames(service.Jar, bbsURL)
	if _, ok := cookies["MonaTicket"]; ok {
		t.Error("MonaTicket survived a BAN-only rejection")
	}
	if _, ok := cookies["BAN"]; ok {
		t.Error("BAN survived its own scrub")
	}
}

// Probe E やで。E4000 シグナルだけ（BAN cookie はあらへんのや）でチケットを捨てるんやで。
func TestProbeEScrubOnE4000Only(t *testing.T) {
	bbs := &scrubBBS{
		header: http.Header{"X-Chx-Error": {"E4000 Reject your post"}},
		page:   `<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - ただ今あなたの投稿を拒否しております。</body></html>`,
	}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newScrubService(t)
	bbsURL := bbsServer.URL + "/test/bbs.cgi"
	u, _ := url.Parse(bbsURL)
	service.Jar.SetCookies(u, []*http.Cookie{{Name: "MonaTicket", Value: "old-ticket", Path: "/"}})
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	if _, err := service.Post(context.Background(), threadURL, "", "", "テスト"); err != nil {
		t.Fatalf("Post: %v", err)
	}
	cookies := jarCookieNames(service.Jar, bbsURL)
	if _, ok := cookies["MonaTicket"]; ok {
		t.Error("MonaTicket survived an E4000-only rejection")
	}
}

// Probe F やで。そうでなければ成功した答えに対する空の値の BAN cookie（「cookie をクリアする」形や）や。スクラブは発動して有効なチケットを捨ててまうんか？
func TestProbeFEmptyBANCookie(t *testing.T) {
	bbs := &scrubBBS{
		header: http.Header{"Set-Cookie": {"BAN=; Path=/; Max-Age=0", "MonaTicket=fresh-ticket; Path=/"}},
		page:   successPage(),
	}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service := newScrubService(t)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"
	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}
	cookies := jarCookieNames(service.Jar, bbsServer.URL+"/test/bbs.cgi")
	if cookies["MonaTicket"] != "fresh-ticket" {
		t.Errorf("MonaTicket = %q: an empty BAN-clearing cookie cost the fresh ticket", cookies["MonaTicket"])
	}
}

// Probe G やで。ログイン試行の規律や。持続する 405 は試行上限で止まるんや。500 はリトライせんのやで。sid なしの 200 が続く 405 は、それ以上の試行なしで失敗するんや。404 で終わるリダイレクトチェーンは1回の試行で失敗するんやで。
func TestProbeGLoginAttemptDiscipline(t *testing.T) {
	counting := func(statuses ...int) (*httptest.Server, *int) {
		var mu sync.Mutex
		count := new(int)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			mu.Lock()
			*count++
			n := *count
			mu.Unlock()
			status := statuses[len(statuses)-1]
			if n <= len(statuses) {
				status = statuses[n-1]
			}
			w.WriteHeader(status)
		}))
		t.Cleanup(server.Close)
		return server, count
	}
	newProvider := func(loginURL string) *Uplift {
		return NewUplift(UpliftConfig{Email: mockUpliftEmail, Password: mockUpliftPassword, LoginURL: loginURL})
	}

	server, count := counting(http.StatusMethodNotAllowed)
	start := time.Now()
	if _, err := newProvider(server.URL).login(context.Background()); err == nil {
		t.Error("persistent 405: login must fail")
	}
	if *count != upliftLoginAttempts {
		t.Errorf("persistent 405: attempts = %d, want %d", *count, upliftLoginAttempts)
	}
	if elapsed := time.Since(start); elapsed < 2*upliftLoginRetryWait {
		t.Errorf("persistent 405: elapsed = %v, want the two retry pauses", elapsed)
	}

	server, count = counting(http.StatusInternalServerError)
	if _, err := newProvider(server.URL).login(context.Background()); err == nil {
		t.Error("500: login must fail")
	}
	if *count != 1 {
		t.Errorf("500: attempts = %d, want 1 (no retry)", *count)
	}

	server, count = counting(http.StatusMethodNotAllowed, http.StatusOK)
	if _, err := newProvider(server.URL).login(context.Background()); err == nil {
		t.Error("405 then 200-without-sid: login must fail")
	}
	if *count != 2 {
		t.Errorf("405 then 200-without-sid: attempts = %d, want 2", *count)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/log", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Location", "/nowhere")
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/nowhere", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	redirectServer := httptest.NewServer(mux)
	t.Cleanup(redirectServer.Close)
	if _, err := newProvider(redirectServer.URL + "/log").login(context.Background()); err == nil {
		t.Error("redirect to 404: login must fail")
	}
}

// Probe H やで。スクラブは確認の再送信も守るんや（共有 submit 経路や）。Confirm 時に拒否されたチケットは捨てられて、メッセージがそれを説明するんやで。
func TestProbeHScrubOnConfirmPath(t *testing.T) {
	var mu sync.Mutex
	step := 0
	bbsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		fields := decodePostedForm(raw)
		mu.Lock()
		step++
		n := step
		mu.Unlock()
		writeSJIS := func(page string) {
			encoded, err := EncodeSJIS(page)
			if err != nil {
				panic(err)
			}
			w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
			_, _ = w.Write(encoded)
		}
		if n == 1 {
			writeSJIS(confirmationPage(fields))
			return
		}
		w.Header().Set("X-Chx-Error", "E4000 Reject your post")
		w.Header().Set("Set-Cookie", "BAN=BOONBOONBOON; Path=/")
		writeSJIS(`<html><head><title>ＥＲＲＯＲ</title></head><body>ＥＲＲＯＲ - ただ今あなたの投稿を拒否しております。</body></html>`)
	}))
	t.Cleanup(bbsServer.Close)

	service := newScrubService(t)
	bbsURL := bbsServer.URL + "/test/bbs.cgi"
	u, _ := url.Parse(bbsURL)
	service.Jar.SetCookies(u, []*http.Cookie{{Name: "MonaTicket", Value: "old-ticket", Path: "/"}})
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
	if result.Kind != KindError {
		t.Fatalf("confirm kind = %v, want error", result.Kind)
	}
	if !strings.Contains(result.Message, "MonaTicket") {
		t.Errorf("confirm message = %q, want the stale-session explanation", result.Message)
	}
	cookies := jarCookieNames(service.Jar, bbsURL)
	if _, ok := cookies["MonaTicket"]; ok {
		t.Error("MonaTicket survived a rejection on the confirm path")
	}
	if _, ok := cookies["BAN"]; ok {
		t.Error("BAN survived a rejection on the confirm path")
	}
}
