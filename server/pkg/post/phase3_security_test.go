package post

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/romtenma/monasync/pkg/safehttp"
)

func init() {
	// 既存の httptest.NewServer ベースの単体テスト向けに 127.0.0.1 接続を許可する。
	// 本番ビルドでは *_test.go は含まれへんから testAllowLoopback は常に false や。
	testAllowLoopback = true
}

func TestPhase3ConfirmationSanitizerBlocksUnmatchedQuoteXSS(t *testing.T) {
	payloads := []string{
		`<img src=x onerror=alert(1) ">`,
		`<script ">alert(2)</script ">`,
		`<svg onload=alert(3) ">`,
		`</div><img src="https://evil.example/track.png" alt="x">`,
		`<a href="javascript:alert(4) ">click</a>`,
		`<body onload=alert(5) ">確認本文</body>`,
	}
	for _, p := range payloads {
		got := confirmationBody(`<html><body>前文` + p + `後文</body></html>`)
		for _, bad := range []string{"onerror", "onload", "alert(", "<script", "<svg", "<img", "javascript:", "evil.example", "</div>"} {
			if strings.Contains(strings.ToLower(got), bad) {
				t.Errorf("XSS/active payload %q survived sanitizer: %q", p, got)
			}
		}
	}
}

func TestPhase3CrossOriginFormActionRejected(t *testing.T) {
	page := `<html><body><form method="POST" action="https://evil.example/test/bbs.cgi"><input type="hidden" name="k" value="1"><input type="submit" value="OK"></form></body></html>`
	if _, ok := extractConfirmation(page, "https://egg.5ch.io/test/bbs.cgi"); ok {
		t.Fatal("cross-origin confirmation action was accepted")
	}
	querySmuggle := `<html><body><form method="POST" action="/api/sync?bbs.cgi"><input type="hidden" name="k" value="1"></form></body></html>`
	if _, ok := extractConfirmation(querySmuggle, "https://egg.5ch.io/test/bbs.cgi"); ok {
		t.Fatal("query-smuggled bbs.cgi action was accepted")
	}
	if _, ok := extractWriteConfirmation(
		`<html><body><form method="POST" action="https://evil.example/bbs/write.cgi/c/1/2/"><input type="hidden" name="k" value="1"></form></body></html>`,
		"https://jbbs.shitaraba.net/bbs/write.cgi/c/1/2/",
	); ok {
		t.Fatal("cross-origin write.cgi action was accepted")
	}
}

func TestPhase3CredentialsOnlySentToOfficial5chHTTPSAndNotPersistedToJar(t *testing.T) {
	s := &Service{strictPublic: true}
	if !s.allows5chCredentials("https://egg.5ch.io/test/bbs.cgi") {
		t.Fatal("https://egg.5ch.io must allow 5ch credentials")
	}
	if !s.allows5chCredentials("https://mercury.bbspink.com/test/bbs.cgi") {
		t.Fatal("https://mercury.bbspink.com must allow 5ch credentials")
	}
	for _, denied := range []string{
		"http://egg.5ch.io/test/bbs.cgi",
		"https://hayabusa.open2ch.net/test/bbs.cgi",
		"https://attacker.example/test/bbs.cgi",
		"http://127.0.0.1:8080/test/bbs.cgi",
	} {
		if s.allows5chCredentials(denied) {
			t.Errorf("allows5chCredentials(%q) = true, want false", denied)
		}
	}

	// 本番相当 (strictPublic=true) ではループバック SSRF が遮断されること
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	strictSvc, err := NewService(filepath.Join(t.TempDir(), "jar.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	strictSvc.strictPublic = true
	if _, err := strictSvc.Post(context.Background(), srv.URL+"/test/read.cgi/b/1234567890/", "", "", "hi"); !errors.Is(err, safehttp.ErrBlocked) {
		t.Fatalf("strictPublic Post to loopback err = %v, want safehttp.ErrBlocked", err)
	}
}

func TestPhase3JarRejectsPublicSuffixAndIPAndMatchesPathBoundary(t *testing.T) {
	jar, err := NewJar("")
	if err != nil {
		t.Fatalf("NewJar: %v", err)
	}
	uEvil, _ := url.Parse("https://evil.io/test/bbs.cgi")
	jar.SetCookies(uEvil, []*http.Cookie{
		{Name: "MonaTicket", Value: "poison", Domain: ".io", Path: "/"},
	})
	u5ch, _ := url.Parse("https://egg.5ch.io/test/bbs.cgi")
	if got := jar.Cookies(u5ch); len(got) != 0 {
		t.Fatalf("public suffix .io cookie leaked to 5ch.io: %+v", got)
	}

	uIP, _ := url.Parse("http://127.0.0.1/test/")
	jar.SetCookies(uIP, []*http.Cookie{
		{Name: "x", Value: "1", Domain: "127.0.0.1", Path: "/"},
	})
	if got := jar.Cookies(uIP); len(got) != 0 {
		t.Fatalf("IP domain cookie should be rejected: %+v", got)
	}

	// Path 境界チェック: /test は /testing にマッチしないこと
	jar.SetCookies(u5ch, []*http.Cookie{{Name: "p", Value: "1", Path: "/test"}})
	uTesting, _ := url.Parse("https://egg.5ch.io/testing/bbs.cgi")
	if got := jar.Cookies(uTesting); len(got) != 0 {
		t.Fatalf("Path=/test matched /testing: %+v", got)
	}

	// 大文字小文字無視の RemoveCookie
	jar.SetCookies(u5ch, []*http.Cookie{{Name: "ban", Value: "BOON", Path: "/"}})
	if !jar.RemoveCookie(u5ch, "BAN") {
		t.Fatal("RemoveCookie should match case-insensitively")
	}
}

func TestPhase3ConfirmEndpointKindSeparationAndShitarabaNewThreadReject(t *testing.T) {
	s, err := NewService("")
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := s.CreateThread(context.Background(), "https://jbbs.shitaraba.net/computer/", "title", "", "", "body", PostOptions{}); err == nil {
		t.Fatal("CreateThread accepted Shitaraba board URL")
	}

	token, err := s.storePending(
		"https://egg.5ch.io/software/",
		&extractedConfirmation{action: "https://egg.5ch.io/test/bbs.cgi"},
		false, false, false,
		&newThreadInfo{boardURL: "https://egg.5ch.io/software/", board: "software", subject: "新スレ"},
	)
	if err != nil {
		t.Fatalf("storePending: %v", err)
	}
	// 新規スレ立てトークンを返信確認 ConfirmPost に渡しても消費・実行されないこと
	res, err := s.ConfirmPost(context.Background(), token)
	if err != nil || res.Kind != KindError {
		t.Fatalf("ConfirmPost accepted new-thread token: res=%+v err=%v", res, err)
	}
	// 消費されていないので takePending(true) でまだ取れること
	wantTrue := true
	if p := s.takePending(token, &wantTrue); p == nil || !p.newThread {
		t.Fatalf("wrong-endpoint ConfirmPost consumed token")
	}
}

func TestPhase3EncodeJISVariantsAndNCR(t *testing.T) {
	// 波ダッシュ・全角マイナス等の正規化と絵文字の数値文字参照
	for _, fn := range []struct {
		name string
		enc  func(string) ([]byte, error)
	}{
		{"SJIS", EncodeSJIS},
		{"EUCJP", EncodeEUCJP},
	} {
		out, err := fn.enc("a〜—−‖😀b")
		if err != nil {
			t.Fatalf("%s err: %v", fn.name, err)
		}
		if strings.Contains(string(out), "?") {
			t.Errorf("%s corrupted characters to '?': %q", fn.name, string(out))
		}
		if !strings.Contains(string(out), "&#128512;") {
			t.Errorf("%s missing NCR for emoji: %q", fn.name, string(out))
		}
	}
}

func TestSelfReviewHTMLFormTokenizerEdgeCases(t *testing.T) {
	// 1) レガシー 2ch/5ch/したらば の <table><form><tr><td><input> 形式
	tableHTML := `<table><form action="/test/bbs.cgi" method="POST"><tr><td><input type="hidden" name="bbs" value="software"><input type="submit" value="書き込む"></td></tr></form></table>`
	forms := extractHTMLForms(tableHTML)
	if len(forms) != 1 || len(forms[0].fields) != 1 || forms[0].fields[0].Name != "bbs" || forms[0].fields[0].Value != "software" {
		t.Fatalf("table-wrapped form lost fields: %+v", forms)
	}

	// 2) コメント内 <!-- <script> --> と後続 </script> に挟まれたフォームが消えないこと
	commentedHTML := `<!-- <script> --><form action="/test/bbs.cgi"><input type="hidden" name="ok" value="1"></form><script>var a = 1;</script>`
	forms2 := extractHTMLForms(commentedHTML)
	if len(forms2) != 1 || len(forms2[0].fields) != 1 || forms2[0].fields[0].Name != "ok" {
		t.Fatalf("form after commented <script> was dropped: %+v", forms2)
	}

	// 3) 未閉じ <script> の後ろに置かれたフォームも救済できること
	orphanHTML := `<script>var broken = 1; <form action="/test/bbs.cgi"><input type="hidden" name="salvaged" value="2"></form>`
	forms3 := extractHTMLForms(orphanHTML)
	if len(forms3) != 1 || len(forms3[0].fields) != 1 || forms3[0].fields[0].Name != "salvaged" {
		t.Fatalf("form after orphan <script> was dropped: %+v", forms3)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSelfReviewCookieInjectSchemeAndAlwaysStripSID(t *testing.T) {
	var seenCookie string
	rt := &cookieInjectTransport{
		base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenCookie = r.Header.Get("Cookie")
			h := make(http.Header)
			h.Add("Set-Cookie", "sid=leaked; Path=/")
			h.Add("Set-Cookie", "yuki=akari; Path=/")
			return &http.Response{StatusCode: http.StatusOK, Header: h, Body: http.NoBody}, nil
		}),
		scheme: "https",
		host:   "egg.5ch.io",
		sid:    "",
		acorn:  "acorn123",
	}

	// スキーム不一致 (http) では注入しないこと
	reqHTTP, _ := http.NewRequest(http.MethodPost, "http://egg.5ch.io/test/bbs.cgi", nil)
	if _, err := rt.RoundTrip(reqHTTP); err != nil {
		t.Fatalf("RoundTrip http: %v", err)
	}
	if seenCookie != "" {
		t.Fatalf("cookie injected on scheme mismatch: %q", seenCookie)
	}

	// スキーム一致 (https) では acorn 注入＋sid の Set-Cookie を常に除去すること
	reqHTTPS, _ := http.NewRequest(http.MethodPost, "https://egg.5ch.io/test/bbs.cgi", nil)
	resp, err := rt.RoundTrip(reqHTTPS)
	if err != nil {
		t.Fatalf("RoundTrip https: %v", err)
	}
	if !strings.Contains(seenCookie, "acorn=acorn123") {
		t.Fatalf("missing acorn cookie: %q", seenCookie)
	}
	for _, sc := range resp.Header.Values("Set-Cookie") {
		if strings.HasPrefix(sc, "sid=") {
			t.Fatalf("Set-Cookie sid was not stripped: %v", resp.Header.Values("Set-Cookie"))
		}
	}
	if len(resp.Header.Values("Set-Cookie")) != 1 {
		t.Fatalf("expected non-sid Set-Cookie preserved: %v", resp.Header.Values("Set-Cookie"))
	}
}

func TestSelfReviewLoginInflightPanicRecovery(t *testing.T) {
	panicClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			panic("simulated transport panic")
		}),
	}
	u := NewUplift(UpliftConfig{Email: "a@b.c", Password: "pw", LoginURL: "https://uplift.example/login"})
	u.client = panicClient
	func() {
		defer func() { _ = recover() }()
		_, _ = u.session(context.Background())
	}()
	u.mu.Lock()
	uStillInflight := u.loginInflight != nil
	u.mu.Unlock()
	if uStillInflight {
		t.Fatal("Uplift loginInflight remained wedged after panic")
	}

	d := NewDonguri(DonguriConfig{Email: "a@b.c", Password: "pw", LoginURL: "https://donguri.example/login"})
	d.client = panicClient
	func() {
		defer func() { _ = recover() }()
		_, _ = d.session(context.Background())
	}()
	d.mu.Lock()
	dStillInflight := d.loginInflight != nil
	d.mu.Unlock()
	if dStillInflight {
		t.Fatal("Donguri loginInflight remained wedged after panic")
	}
}

func TestUpliftLoginBlocksCrossHost307Redirect(t *testing.T) {
	var otherHits atomic.Int32
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer otherSrv.Close()

	loginSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherSrv.URL+"/collect", http.StatusTemporaryRedirect)
	}))
	defer loginSrv.Close()

	u := NewUplift(UpliftConfig{
		Email:    "user@example.com",
		Password: "secret-password",
		LoginURL: loginSrv.URL + "/log",
	})
	if _, err := u.login(context.Background()); err == nil {
		t.Fatal("UPLIFT login succeeded across cross-host 307 redirect")
	}
	if got := otherHits.Load(); got != 0 {
		t.Fatalf("cross-host redirect target received %d requests, want 0", got)
	}
}
