package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/mailer"
)

type recordingMailSender struct {
	mu       sync.Mutex
	messages []mailer.Message
	err      error
}

func (r *recordingMailSender) Send(_ context.Context, msg mailer.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.messages = append(r.messages, msg)
	return nil
}

func (r *recordingMailSender) Messages() []mailer.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]mailer.Message, len(r.messages))
	copy(out, r.messages)
	return out
}

func extractSixDigitCode(t *testing.T, body string) string {
	t.Helper()
	re := regexp.MustCompile(`\b(\d{6})\b`)
	m := re.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("no 6-digit code found in mail body:\n%s", body)
	}
	return m[1]
}

func newMailEnabledServer(t *testing.T) (*Server, *recordingMailSender) {
	t.Helper()
	srv := multiUserServer(t)
	srv.cfg.ReservedUsernames = []string{"custom-reserved"}
	sender := &recordingMailSender{}
	srv.SetMailSender(sender)
	return srv, sender
}

func TestSignupDisabledWhenSMTPUnset(t *testing.T) {
	srv := multiUserServer(t) // mail sender 未設定
	h := srv.handler()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/signup"},
		{http.MethodPost, "/signup"},
		{http.MethodGet, "/signup/verify"},
		{http.MethodPost, "/signup/verify"},
		{http.MethodPost, "/signup/password"},
	} {
		var body *strings.Reader
		if tc.method == http.MethodPost {
			body = strings.NewReader("csrf=tok")
		} else {
			body = strings.NewReader("")
		}
		req := httptest.NewRequest(tc.method, "http://example.local"+tc.path, body)
		if tc.method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s = %d, want 503", tc.method, tc.path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), errMsgFeatureDisabled) {
			t.Errorf("%s %s body missing %q", tc.method, tc.path, errMsgFeatureDisabled)
		}
	}
}

func TestSignupEndToEndIPRestrictionAndAuth(t *testing.T) {
	srv, sender := newMailEnabledServer(t)
	h := srv.handler()

	// 1. GET /signup（未同意）は重要事項全文と同意ボタンのみを出し、入力欄は出さない。
	getReq := httptest.NewRequest(http.MethodGet, "http://example.local/signup", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /signup = %d, want 200", getRec.Code)
	}
	getBody := getRec.Body.String()
	for _, want := range []string{
		`data-theme="light"`,
		`【重要事項（登録前に必ず読んでや）】`,
		`重要事項に同意して進むで`,
		`/signup?agreed=1`,
	} {
		if !strings.Contains(getBody, want) {
			t.Errorf("GET /signup missing %q", want)
		}
	}
	if strings.Contains(getBody, `name="username"`) || strings.Contains(getBody, `name="email"`) {
		t.Errorf("GET /signup before agreement must not render input fields")
	}
	if strings.Contains(getBody, `class="tabbar"`) || strings.Contains(getBody, `class="app-header"`) {
		t.Errorf("GET /signup must not render tabbar or app-header")
	}

	// 1b. GET /signup?agreed=1 で案内文・使用可能文字・IP 記録明示と入力フォームが表示される。
	agreedReq := httptest.NewRequest(http.MethodGet, "http://example.local/signup?agreed=1", nil)
	agreedRec := httptest.NewRecorder()
	h.ServeHTTP(agreedRec, agreedReq)
	if agreedRec.Code != http.StatusOK {
		t.Fatalf("GET /signup?agreed=1 = %d, want 200", agreedRec.Code)
	}
	agreedBody := agreedRec.Body.String()
	for _, want := range []string{
		`ユーザー名とメールアドレスは別物やで`,
		`メールアドレスではログインできへんで`,
		`ユーザー名に使える文字:`,
		`パスワードに使える文字:`,
		`name="agreed_terms" value="1"`,
		`招待コードの発行にあたり、IP アドレスを記録しとるで`,
		`コードを送るで`,
		`重要事項をもう一度見るで`,
	} {
		if !strings.Contains(agreedBody, want) {
			t.Errorf("GET /signup?agreed=1 missing %q", want)
		}
	}

	// 1c. 未同意の直接 POST /signup は 400 で拒否し、重要事項画面へ戻す。
	unagreedForm := url.Values{
		"csrf":     {"tok"},
		"username": {"newuser"},
		"email":    {"NewUser@Example.COM"},
	}
	unagreedReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup", strings.NewReader(unagreedForm.Encode()))
	unagreedReq.RemoteAddr = "192.0.2.50:43210"
	unagreedReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	unagreedReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	unagreedRec := httptest.NewRecorder()
	h.ServeHTTP(unagreedRec, unagreedReq)
	if unagreedRec.Code != http.StatusBadRequest || !strings.Contains(unagreedRec.Body.String(), errMsgTermsRequired) {
		t.Fatalf("unagreed POST /signup = %d body missing %q", unagreedRec.Code, errMsgTermsRequired)
	}
	if len(sender.Messages()) != 0 {
		t.Fatalf("unagreed POST /signup must not send mail")
	}

	// 2. POST /signup（agreed_terms=1）成功 → クエリなしの /signup/verify へ 303 リダイレクト、メール送信。
	const reqIP = "192.0.2.50:43210"
	postForm := url.Values{
		"csrf":         {"tok"},
		"agreed_terms": {"1"},
		"username":     {"newuser"},
		"email":        {"NewUser@Example.COM"},
	}
	postReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup", strings.NewReader(postForm.Encode()))
	postReq.RemoteAddr = reqIP
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusSeeOther || postRec.Header().Get("Location") != "/signup/verify" {
		t.Fatalf("POST /signup = %d Location=%q, want 303 /signup/verify", postRec.Code, postRec.Header().Get("Location"))
	}
	msgs := sender.Messages()
	if len(msgs) != 1 {
		t.Fatalf("sent mails = %d, want 1", len(msgs))
	}
	if msgs[0].To != "newuser@example.com" || msgs[0].Subject != mailer.SubjectSignupCode {
		t.Fatalf("unexpected mail: %+v", msgs[0])
	}
	if !strings.Contains(msgs[0].Body, "http://example.local/signup/verify") {
		t.Errorf("mail body missing verify URL: %s", msgs[0].Body)
	}
	code := extractSixDigitCode(t, msgs[0].Body)

	// 3. 異なる IP から GET /signup/verify → 入力欄を出さずエラー文言のみ。
	otherGet := httptest.NewRequest(http.MethodGet, "http://example.local/signup/verify", nil)
	otherGet.RemoteAddr = "198.51.100.77:55555"
	otherRec := httptest.NewRecorder()
	h.ServeHTTP(otherRec, otherGet)
	if otherRec.Code != http.StatusOK {
		t.Fatalf("other IP GET /signup/verify = %d, want 200", otherRec.Code)
	}
	if !strings.Contains(otherRec.Body.String(), errMsgIPMismatch) {
		t.Errorf("other IP GET /signup/verify missing %q", errMsgIPMismatch)
	}
	if strings.Contains(otherRec.Body.String(), `name="code"`) {
		t.Errorf("other IP GET /signup/verify must not render code input")
	}

	// 4. 同一 IP から GET /signup/verify → 対象ユーザー名・メールアドレスと入力欄が出る。
	sameGet := httptest.NewRequest(http.MethodGet, "http://example.local/signup/verify", nil)
	sameGet.RemoteAddr = "192.0.2.50:55555"
	sameRec := httptest.NewRecorder()
	h.ServeHTTP(sameRec, sameGet)
	if sameRec.Code != http.StatusOK {
		t.Fatalf("same IP GET /signup/verify = %d, want 200", sameRec.Code)
	}
	for _, want := range []string{"newuser", "newuser@example.com", `name="code"`, `確認するで`} {
		if !strings.Contains(sameRec.Body.String(), want) {
			t.Errorf("same IP GET /signup/verify missing %q", want)
		}
	}

	// 5. 誤コードはエラー、正コードでパスワード作成画面へ進む。
	wrongCode := "000000"
	if code == wrongCode {
		wrongCode = "999999"
	}
	badVerifyForm := url.Values{"csrf": {"tok"}, "username": {"newuser"}, "email": {"newuser@example.com"}, "code": {wrongCode}}
	badVerifyReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup/verify", strings.NewReader(badVerifyForm.Encode()))
	badVerifyReq.RemoteAddr = reqIP
	badVerifyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badVerifyReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	badVerifyRec := httptest.NewRecorder()
	h.ServeHTTP(badVerifyRec, badVerifyReq)
	if badVerifyRec.Code != http.StatusBadRequest || !strings.Contains(badVerifyRec.Body.String(), errMsgCodeInvalid) {
		t.Fatalf("wrong code verify = %d body=%s", badVerifyRec.Code, badVerifyRec.Body.String())
	}

	okVerifyForm := url.Values{"csrf": {"tok"}, "username": {"newuser"}, "email": {"newuser@example.com"}, "code": {code}}
	okVerifyReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup/verify", strings.NewReader(okVerifyForm.Encode()))
	okVerifyReq.RemoteAddr = reqIP
	okVerifyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	okVerifyReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	okVerifyRec := httptest.NewRecorder()
	h.ServeHTTP(okVerifyRec, okVerifyReq)
	if okVerifyRec.Code != http.StatusOK || !strings.Contains(okVerifyRec.Body.String(), `パスワードを作るで`) ||
		!strings.Contains(okVerifyRec.Body.String(), `data-pw-meter`) {
		t.Fatalf("valid code verify = %d body=%s", okVerifyRec.Code, okVerifyRec.Body.String())
	}

	// 6. パスワード不一致・弱いパスワード・漏洩パスワードはエラー、異なる IP からの POST /signup/password は /signup/verify へ戻される。
	const strongPW = "K9#mP2$vL7@q"
	otherPwForm := url.Values{"csrf": {"tok"}, "username": {"newuser"}, "email": {"newuser@example.com"}, "password": {strongPW}, "password_confirm": {strongPW}}
	otherPwReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup/password", strings.NewReader(otherPwForm.Encode()))
	otherPwReq.RemoteAddr = "198.51.100.88:12345"
	otherPwReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	otherPwReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	otherPwRec := httptest.NewRecorder()
	h.ServeHTTP(otherPwRec, otherPwReq)
	if otherPwRec.Code != http.StatusSeeOther || otherPwRec.Header().Get("Location") != "/signup/verify" {
		t.Fatalf("other IP POST /signup/password = %d Location=%q, want 303 /signup/verify", otherPwRec.Code, otherPwRec.Header().Get("Location"))
	}

	mismatchForm := url.Values{"csrf": {"tok"}, "username": {"newuser"}, "email": {"newuser@example.com"}, "password": {strongPW}, "password_confirm": {"other-pw"}}
	mismatchReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup/password", strings.NewReader(mismatchForm.Encode()))
	mismatchReq.RemoteAddr = reqIP
	mismatchReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mismatchReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	mismatchRec := httptest.NewRecorder()
	h.ServeHTTP(mismatchRec, mismatchReq)
	if mismatchRec.Code != http.StatusBadRequest || !strings.Contains(mismatchRec.Body.String(), errMsgPasswordMismatch) {
		t.Fatalf("mismatch password = %d body=%s", mismatchRec.Code, mismatchRec.Body.String())
	}

	for _, badPW := range []string{"secret-pw", "Password123!", "Qwerty123456!", "KmPvLqXr2948", "K9#mP2$ vL7@q"} {
		badForm := url.Values{"csrf": {"tok"}, "username": {"newuser"}, "email": {"newuser@example.com"}, "password": {badPW}, "password_confirm": {badPW}}
		badReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup/password", strings.NewReader(badForm.Encode()))
		badReq.RemoteAddr = reqIP
		badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		badReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Errorf("weak/breached signup password %q = %d, want 400", badPW, badRec.Code)
		}
	}

	// 7. 正常完了：ユーザー作成・自動ログインなし・フォームログインと同期 API の両方が通る・メールではログイン不可。
	okPwForm := url.Values{"csrf": {"tok"}, "username": {"newuser"}, "email": {"newuser@example.com"}, "password": {strongPW}, "password_confirm": {strongPW}}
	okPwReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup/password", strings.NewReader(okPwForm.Encode()))
	okPwReq.RemoteAddr = reqIP
	okPwReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	okPwReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	okPwRec := httptest.NewRecorder()
	h.ServeHTTP(okPwRec, okPwReq)
	if okPwRec.Code != http.StatusOK || !strings.Contains(okPwRec.Body.String(), `/login`) {
		t.Fatalf("POST /signup/password = %d body=%s", okPwRec.Code, okPwRec.Body.String())
	}
	for _, c := range okPwRec.Result().Cookies() {
		if c.Name == sessionCookieName {
			t.Fatalf("POST /signup/password must not auto-login")
		}
	}

	// 使用済みコードでの再完了は /signup/verify へ戻される。
	reuseReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup/password", strings.NewReader(okPwForm.Encode()))
	reuseReq.RemoteAddr = reqIP
	reuseReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reuseReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	reuseRec := httptest.NewRecorder()
	h.ServeHTTP(reuseRec, reuseReq)
	if reuseRec.Code != http.StatusSeeOther || reuseRec.Header().Get("Location") != "/signup/verify" {
		t.Fatalf("reuse POST /signup/password = %d Location=%q, want 303 /signup/verify", reuseRec.Code, reuseRec.Header().Get("Location"))
	}

	// フォームログイン成功（一般ユーザー扱い）。
	sess := loginSessionCookie(t, srv, "newuser", strongPW)
	if sess == nil {
		t.Fatal("newuser form login failed")
	}
	// メールアドレスではログイン不可。
	mailLoginForm := url.Values{"username": {"newuser@example.com"}, "password": {strongPW}, "csrf": {"tok"}, "next": {"/"}}
	mailLoginReq := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(mailLoginForm.Encode()))
	mailLoginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mailLoginReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	mailLoginRec := httptest.NewRecorder()
	h.ServeHTTP(mailLoginRec, mailLoginReq)
	if mailLoginRec.Code != http.StatusUnauthorized {
		t.Fatalf("login with email = %d, want 401", mailLoginRec.Code)
	}
	// 同期 API Basic 認証成功。
	syncReq := basicAuthedRequest(http.MethodPost, "/api/sync", "newuser", strongPW, nil)
	syncRec := httptest.NewRecorder()
	if u, ok := srv.authenticate(syncRec, syncReq); !ok || u != "newuser" {
		t.Fatalf("Basic auth for newuser = (%q, %v), want (newuser, true)", u, ok)
	}
}

func TestSignupValidationRateLimitAndLoggedInRedirect(t *testing.T) {
	srv, sender := newMailEnabledServer(t)
	h := srv.handler()

	// ログイン済みで GET /signup すると / へ 303。
	sess := loginSessionCookie(t, srv, "alice", "alice-pass")
	loggedReq := httptest.NewRequest(http.MethodGet, "http://example.local/signup", nil)
	loggedReq.AddCookie(sess)
	loggedRec := httptest.NewRecorder()
	h.ServeHTTP(loggedRec, loggedReq)
	if loggedRec.Code != http.StatusSeeOther || loggedRec.Header().Get("Location") != "/" {
		t.Fatalf("logged-in GET /signup = %d Location=%q, want 303 /", loggedRec.Code, loggedRec.Header().Get("Location"))
	}

	// 予約語・既存 DB ユーザー・環境変数アカウントと重なる名前はコード送信せず弾く。
	for _, badUser := range []string{"admin", "Admin", "CUSTOM_RESERVED", "Alice", "Bob", "User", "日本語"} {
		form := url.Values{"csrf": {"tok"}, "agreed_terms": {"1"}, "username": {badUser}, "email": {"ok@example.com"}}
		req := httptest.NewRequest(http.MethodPost, "http://example.local/signup", strings.NewReader(form.Encode()))
		req.RemoteAddr = "192.0.2.10:1111"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), errMsgUsernameUnavailable) {
			t.Errorf("bad username %q: status=%d body missing %q", badUser, rec.Code, errMsgUsernameUnavailable)
		}
	}
	if len(sender.Messages()) != 0 {
		t.Fatalf("no mail should be sent on rejected usernames, got %d", len(sender.Messages()))
	}

	// 既存メールアドレスは弾かれること。
	if err := srv.store.CreateUserWithEmail(context.Background(), "dave", "dave-pw", "dave@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail: %v", err)
	}
	dupEmailForm := url.Values{"csrf": {"tok"}, "agreed_terms": {"1"}, "username": {"erin"}, "email": {"DAVE@example.com"}}
	dupReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup", strings.NewReader(dupEmailForm.Encode()))
	dupReq.RemoteAddr = "192.0.2.11:1111"
	dupReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	dupReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	dupRec := httptest.NewRecorder()
	h.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusBadRequest || !strings.Contains(dupRec.Body.String(), errMsgEmailAlreadyUsed) {
		t.Fatalf("dup email = %d body=%s", dupRec.Code, dupRec.Body.String())
	}

	// 発行 POST は成功・失敗問わず IP レート制限にカウントされ、上限超過で 429 になること。
	rateSrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, srv.store)
	rateSrv.SetMailSender(&recordingMailSender{})
	rh := rateSrv.handler()
	for i := 0; i < authFailMaxPerWindow; i++ {
		form := url.Values{"csrf": {"tok"}, "agreed_terms": {"1"}, "username": {"bad name"}, "email": {"x@example.com"}}
		req := httptest.NewRequest(http.MethodPost, "http://example.local/signup", strings.NewReader(form.Encode()))
		req.RemoteAddr = "[2001:db8:aaaa:bbbb::1]:1234"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		rh.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d = %d, want 400", i+1, rec.Code)
		}
	}
	form := url.Values{"csrf": {"tok"}, "agreed_terms": {"1"}, "username": {"validnew"}, "email": {"validnew@example.com"}}
	req := httptest.NewRequest(http.MethodPost, "http://example.local/signup", strings.NewReader(form.Encode()))
	req.RemoteAddr = "[2001:db8:aaaa:bbbb::99]:5678"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	rec := httptest.NewRecorder()
	rh.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over-limit POST /signup = %d, want 429", rec.Code)
	}
}

func TestSignupCapacityLimitAndReopen(t *testing.T) {
	srv, sender := newMailEnabledServer(t)
	h := srv.handler()
	ctx := context.Background()

	// multiUserServer には DB ユーザー alice (1人) と .env 管理者 user/bob (除外対象) がいる。
	// あと 8 人足して計 9 人にする。
	for i := 2; i <= 9; i++ {
		name := "filler" + string(rune('0'+i))
		if err := srv.store.CreateUser(ctx, name, "K9#mP2$vL7@q", false); err != nil {
			t.Fatalf("CreateUser(%s): %v", name, err)
		}
	}

	// 9 人時点ではサインアップ受付中。
	get9 := httptest.NewRequest(http.MethodGet, "http://example.local/signup", nil)
	rec9 := httptest.NewRecorder()
	h.ServeHTTP(rec9, get9)
	if rec9.Code != http.StatusOK || strings.Contains(rec9.Body.String(), errMsgUserLimitFull) {
		t.Fatalf("9 users GET /signup = %d body=%s", rec9.Code, rec9.Body.String())
	}

	// 10 人目の確認コードを発行・検証しておく（同時完了レーステスト用にも使う）。
	code10, err := srv.store.IssueEmailCode(ctx, "ten@example.com", "user10", "signup", "192.0.2.100")
	if err != nil {
		t.Fatalf("IssueEmailCode 10: %v", err)
	}
	if _, err := srv.store.VerifyEmailCode(ctx, "ten@example.com", "signup", code10); err != nil {
		t.Fatalf("VerifyEmailCode 10: %v", err)
	}

	// 10 人目を追加して満員にする。
	if err := srv.store.CreateUser(ctx, "tenth", "K9#mP2$vL7@q", false); err != nil {
		t.Fatalf("CreateUser(tenth): %v", err)
	}

	// 満員時は GET /signup（?agreed=1 有無問わず）が「満員やで。」のみ表示する。
	for _, target := range []string{"/signup", "/signup?agreed=1"} {
		req := httptest.NewRequest(http.MethodGet, "http://example.local"+target, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), errMsgUserLimitFull) {
			t.Errorf("full GET %s = %d body missing %q", target, rec.Code, errMsgUserLimitFull)
		}
		if strings.Contains(rec.Body.String(), `name="username"`) || strings.Contains(rec.Body.String(), `重要事項`) {
			t.Errorf("full GET %s must hide terms and form", target)
		}
	}

	// 満員時の POST /signup は 409 でメール送信なし。
	fullForm := url.Values{"csrf": {"tok"}, "agreed_terms": {"1"}, "username": {"eleventh"}, "email": {"eleven@example.com"}}
	fullReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup", strings.NewReader(fullForm.Encode()))
	fullReq.RemoteAddr = "192.0.2.101:1234"
	fullReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	fullReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	fullRec := httptest.NewRecorder()
	h.ServeHTTP(fullRec, fullReq)
	if fullRec.Code != http.StatusConflict || !strings.Contains(fullRec.Body.String(), errMsgUserLimitFull) {
		t.Fatalf("full POST /signup = %d body=%s", fullRec.Code, fullRec.Body.String())
	}
	if len(sender.Messages()) != 0 {
		t.Fatalf("full POST /signup must not send mail")
	}

	// 満員時に検証済みコードで POST /signup/password しても 409 で弾かれる。
	pwForm := url.Values{"csrf": {"tok"}, "username": {"user10"}, "email": {"ten@example.com"}, "password": {"K9#mP2$vL7@q"}, "password_confirm": {"K9#mP2$vL7@q"}}
	pwReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup/password", strings.NewReader(pwForm.Encode()))
	pwReq.RemoteAddr = "192.0.2.100:1234"
	pwReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pwReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	pwRec := httptest.NewRecorder()
	h.ServeHTTP(pwRec, pwReq)
	if pwRec.Code != http.StatusConflict || !strings.Contains(pwRec.Body.String(), errMsgUserLimitFull) {
		t.Fatalf("full POST /signup/password = %d body=%s", pwRec.Code, pwRec.Body.String())
	}

	// 管理画面からの手動追加も 10 人上限で弾かれる。
	adminForm := url.Values{"action": {"create"}, "username": {"manual11"}, "password": {"K9#mP2$vL7@q"}, "csrf": {"tok"}}
	adminReq := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", adminForm)
	adminReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	adminRec := httptest.NewRecorder()
	srv.handleUsers(adminRec, adminReq)
	if _, found, _ := srv.store.GetUser(ctx, "manual11"); found {
		t.Fatalf("admin manual create bypassed 10-user cap")
	}
	if !strings.Contains(adminRec.Header().Get("Location"), url.QueryEscape(errMsgUserLimitAdmin)) {
		t.Fatalf("admin cap redirect = %q, want containing %q", adminRec.Header().Get("Location"), errMsgUserLimitAdmin)
	}

	// 1 人減ると先着で再開する。
	if err := srv.store.DeleteUser(ctx, "tenth"); err != nil {
		t.Fatalf("DeleteUser(tenth): %v", err)
	}
	reopenReq := httptest.NewRequest(http.MethodGet, "http://example.local/signup", nil)
	reopenRec := httptest.NewRecorder()
	h.ServeHTTP(reopenRec, reopenReq)
	if reopenRec.Code != http.StatusOK || strings.Contains(reopenRec.Body.String(), errMsgUserLimitFull) {
		t.Fatalf("reopened GET /signup = %d body=%s", reopenRec.Code, reopenRec.Body.String())
	}
}
