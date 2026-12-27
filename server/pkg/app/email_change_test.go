package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/mailer"
)

func TestEmailChangeVisibilityAndGuards(t *testing.T) {
	ctx := context.Background()

	// 1. SMTP 未設定時はメール登録済みユーザーでも節を出さず、ルートも無効。
	noMailSrv := multiUserServer(t)
	if err := noMailSrv.store.CreateUserWithEmail(ctx, "carol", "carol-pw", "carol@example.com"); err != nil {
		t.Fatal(err)
	}
	noMailH := noMailSrv.handler()
	carolSessNoMail := loginSessionCookie(t, noMailSrv, "carol", "carol-pw")
	req := httptest.NewRequest(http.MethodGet, "http://example.local/settings", nil)
	req.AddCookie(carolSessNoMail)
	rec := httptest.NewRecorder()
	noMailH.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "メールアドレス変更") {
		t.Errorf("settings page showed email change section when SMTP unset")
	}
	for _, p := range []string{"/settings/email", "/settings/email/verify"} {
		preq := httptest.NewRequest(http.MethodPost, "http://example.local"+p, strings.NewReader("csrf=tok"))
		preq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		preq.AddCookie(carolSessNoMail)
		preq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		prec := httptest.NewRecorder()
		noMailH.ServeHTTP(prec, preq)
		if prec.Code != http.StatusServiceUnavailable || !strings.Contains(prec.Body.String(), errMsgFeatureDisabled) {
			t.Errorf("POST %s when SMTP unset = %d, want 503", p, prec.Code)
		}
	}

	// 2. SMTP 有効時でもメール未登録の DB ユーザー (alice) と環境変数アカウント (user, bob) は節を出さず 403。
	srv, _ := newMailEnabledServer(t)
	h := srv.handler()
	for _, acct := range []struct{ u, p string }{
		{"alice", "alice-pass"},
		{"user", "pass"},
		{"bob", "bob-pass"},
	} {
		sess := loginSessionCookie(t, srv, acct.u, acct.p)
		greq := httptest.NewRequest(http.MethodGet, "http://example.local/settings", nil)
		greq.AddCookie(sess)
		grec := httptest.NewRecorder()
		h.ServeHTTP(grec, greq)
		if strings.Contains(grec.Body.String(), "メールアドレス変更") {
			t.Errorf("%s saw email change section despite having no registered email", acct.u)
		}
		for _, p := range []string{"/settings/email", "/settings/email/verify"} {
			preq := httptest.NewRequest(http.MethodPost, "http://example.local"+p, strings.NewReader("csrf=tok"))
			preq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			preq.AddCookie(sess)
			preq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
			prec := httptest.NewRecorder()
			h.ServeHTTP(prec, preq)
			if prec.Code != http.StatusForbidden {
				t.Errorf("%s POST %s = %d, want 403", acct.u, p, prec.Code)
			}
		}
	}
}

func TestEmailChangeFlowKeepsDataAndSessionAndNotifiesOldAddress(t *testing.T) {
	srv, sender := newMailEnabledServer(t)
	h := srv.handler()
	ctx := context.Background()

	if err := srv.store.CreateUserWithEmail(ctx, "carol", "carol-pw", "carol@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.CreateUserWithEmail(ctx, "dave", "dave-pw", "dave@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.AddThread(ctx, "carol", "https://egg.5ch.io/test/read.cgi/software/1740123456/", "carolスレ", "★", 5); err != nil {
		t.Fatal(err)
	}
	sess := loginSessionCookie(t, srv, "carol", "carol-pw")

	// 1. CSRF なしの POST は 403。
	noCSRF := httptest.NewRequest(http.MethodPost, "http://example.local/settings/email", strings.NewReader("new_email=new@example.com&current_password=carol-pw"))
	noCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noCSRF.AddCookie(sess)
	noCSRFRec := httptest.NewRecorder()
	h.ServeHTTP(noCSRFRec, noCSRF)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("POST /settings/email without CSRF = %d, want 403", noCSRFRec.Code)
	}

	// 2. 初期状態では現在のメールアドレスが表示され、コード入力欄はまだ出ない。
	greq := httptest.NewRequest(http.MethodGet, "http://example.local/settings", nil)
	greq.AddCookie(sess)
	grec := httptest.NewRecorder()
	h.ServeHTTP(grec, greq)
	if !strings.Contains(grec.Body.String(), "carol@example.com") || !strings.Contains(grec.Body.String(), "コードを送るで") {
		t.Fatalf("settings page missing email change section")
	}
	if strings.Contains(grec.Body.String(), `action="/settings/email/verify"`) {
		t.Fatalf("verify form should not appear before code is issued")
	}

	postForm := func(path string, form url.Values) *httptest.ResponseRecorder {
		form.Set("csrf", "tok")
		req := httptest.NewRequest(http.MethodPost, "http://example.local"+path, strings.NewReader(form.Encode()))
		req.RemoteAddr = "192.0.2.30:1111"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(sess)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 3. 現在のパスワードが違うとコードは送られない。
	wrongPwRec := postForm("/settings/email", url.Values{
		"new_email":        {"carol-new@example.com"},
		"current_password": {"wrong-pw"},
	})
	if wrongPwRec.Code != http.StatusSeeOther {
		t.Fatalf("wrong password status = %d, want 303", wrongPwRec.Code)
	}
	loc, _ := url.QueryUnescape(wrongPwRec.Header().Get("Location"))
	if !strings.Contains(loc, errMsgCurrentPasswordWrong) {
		t.Errorf("wrong password redirect = %q, want %q", loc, errMsgCurrentPasswordWrong)
	}
	if len(sender.Messages()) != 0 {
		t.Fatalf("mail sent despite wrong password")
	}

	// 4. 既存ユーザー (dave) と重なるメールアドレスは変更不可。
	dupRec := postForm("/settings/email", url.Values{
		"new_email":        {"DAVE@example.com"},
		"current_password": {"carol-pw"},
	})
	loc, _ = url.QueryUnescape(dupRec.Header().Get("Location"))
	if !strings.Contains(loc, errMsgEmailAlreadyUsed) {
		t.Errorf("dup email redirect = %q, want %q", loc, errMsgEmailAlreadyUsed)
	}
	if len(sender.Messages()) != 0 {
		t.Fatalf("mail sent despite duplicate email")
	}

	// 5. 正しいパスワード＋新規メール → 確認コード送信、設定画面の同じ節にコード入力欄が出る。
	okRec := postForm("/settings/email", url.Values{
		"new_email":        {"Carol.New@Example.com"},
		"current_password": {"carol-pw"},
	})
	if okRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/email = %d, want 303", okRec.Code)
	}
	msgs := sender.Messages()
	if len(msgs) != 1 || msgs[0].To != "carol.new@example.com" || msgs[0].Subject != mailer.SubjectVerifyCode {
		t.Fatalf("unexpected verification mail: %+v", msgs)
	}
	code := extractSixDigitCode(t, msgs[0].Body)

	greq2 := httptest.NewRequest(http.MethodGet, "http://example.local/settings", nil)
	greq2.AddCookie(sess)
	grec2 := httptest.NewRecorder()
	h.ServeHTTP(grec2, greq2)
	for _, want := range []string{`action="/settings/email/verify"`, "carol.new@example.com", "変更するで"} {
		if !strings.Contains(grec2.Body.String(), want) {
			t.Errorf("settings page after code issue missing %q", want)
		}
	}

	// 6. 別 IP からでもコード照合・変更完了できる（IP 制限なし）。
	vform := url.Values{"csrf": {"tok"}, "new_email": {"carol.new@example.com"}, "code": {code}}
	vreq := httptest.NewRequest(http.MethodPost, "http://example.local/settings/email/verify", strings.NewReader(vform.Encode()))
	vreq.RemoteAddr = "198.51.100.44:2222"
	vreq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	vreq.AddCookie(sess)
	vreq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	vrec := httptest.NewRecorder()
	h.ServeHTTP(vrec, vreq)
	if vrec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/email/verify = %d, want 303", vrec.Code)
	}

	// 7. 旧メールアドレスへコードなし通知が届き、セッション・利用者データは維持される。
	msgs = sender.Messages()
	if len(msgs) != 2 || msgs[1].To != "carol@example.com" || msgs[1].Subject != mailer.SubjectEmailChangedNotice {
		t.Fatalf("old address notification = %+v", msgs)
	}
	if strings.Contains(msgs[1].Body, code) {
		t.Errorf("old address notification must not contain code")
	}

	// 同じセッションが引き続き有効で、利用者データも残っている。
	checkReq := httptest.NewRequest(http.MethodGet, "http://example.local/settings", nil)
	checkReq.AddCookie(sess)
	checkRec := httptest.NewRecorder()
	h.ServeHTTP(checkRec, checkReq)
	if checkRec.Code != http.StatusOK || !strings.Contains(checkRec.Body.String(), "carol.new@example.com") {
		t.Fatalf("session or updated email check failed: code=%d", checkRec.Code)
	}
	threads, err := srv.store.ListThreads(ctx, "carol")
	if err != nil || len(threads) != 1 {
		t.Fatalf("carol threads after email change = %+v, err=%v", threads, err)
	}

	// 8. パスワード再設定は新アドレス宛てに届き、旧アドレスでは引けないこと。
	for _, target := range []string{"carol@example.com", "carol.new@example.com"} {
		rform := url.Values{"csrf": {"tok"}, "email": {target}}
		rreq := httptest.NewRequest(http.MethodPost, "http://example.local/password-reset", strings.NewReader(rform.Encode()))
		rreq.RemoteAddr = "192.0.2.31:3333"
		rreq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rreq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rrec := httptest.NewRecorder()
		h.ServeHTTP(rrec, rreq)
		if rrec.Code != http.StatusOK {
			t.Fatalf("POST /password-reset(%s) = %d", target, rrec.Code)
		}
	}
	msgs = sender.Messages()
	if len(msgs) != 3 || msgs[2].To != "carol.new@example.com" {
		t.Fatalf("password reset after email change sent to %+v, want only carol.new@example.com", msgs)
	}
}
