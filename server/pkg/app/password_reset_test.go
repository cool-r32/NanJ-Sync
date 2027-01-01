package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/mailer"
)

func TestPasswordResetDisabledWhenSMTPUnset(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/password-reset"},
		{http.MethodPost, "/password-reset"},
		{http.MethodPost, "/password-reset/complete"},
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
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), errMsgFeatureDisabled) {
			t.Errorf("%s %s = %d, want 503 with %q", tc.method, tc.path, rec.Code, errMsgFeatureDisabled)
		}
	}
}

func TestPasswordResetFlowNonEnumerationAndSessionRevocation(t *testing.T) {
	srv, sender := newMailEnabledServer(t)
	h := srv.handler()
	ctx := context.Background()

	if err := srv.store.CreateUserWithEmail(ctx, "carol", "old-pw", "carol@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail: %v", err)
	}
	// 既存セッションを作っておく（再設定後に死ぬことを確認する）。
	oldSess := loginSessionCookie(t, srv, "carol", "old-pw")

	// GET /password-reset には「すでにコードを持っている場合」の入口があること。
	getReq := httptest.NewRequest(http.MethodGet, "http://example.local/password-reset", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /password-reset = %d, want 200", getRec.Code)
	}
	for _, want := range []string{`data-theme="light"`, `コードを送るで`, `/password-reset?step=complete`} {
		if !strings.Contains(getRec.Body.String(), want) {
			t.Errorf("GET /password-reset missing %q", want)
		}
	}

	// GET /password-reset?step=complete で直接完了フォームが開けること。
	stepReq := httptest.NewRequest(http.MethodGet, "http://example.local/password-reset?step=complete", nil)
	stepRec := httptest.NewRecorder()
	h.ServeHTTP(stepRec, stepReq)
	if stepRec.Code != http.StatusOK || !strings.Contains(stepRec.Body.String(), `再設定するで`) {
		t.Fatalf("GET /password-reset?step=complete = %d", stepRec.Code)
	}

	// 存在するメールと存在しないメールで応答文面が同一であること。
	postReset := func(email string) *httptest.ResponseRecorder {
		form := url.Values{"csrf": {"tok"}, "email": {email}}
		req := httptest.NewRequest(http.MethodPost, "http://example.local/password-reset", strings.NewReader(form.Encode()))
		req.RemoteAddr = "192.0.2.20:1111"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	recKnown := postReset("carol@example.com")
	recUnknown := postReset("nobody@example.com")
	if recKnown.Code != http.StatusOK || recUnknown.Code != http.StatusOK {
		t.Fatalf("status known=%d unknown=%d, want 200", recKnown.Code, recUnknown.Code)
	}
	if !strings.Contains(recKnown.Body.String(), msgPasswordResetRequested) ||
		!strings.Contains(recUnknown.Body.String(), msgPasswordResetRequested) {
		t.Fatalf("responses missing %q", msgPasswordResetRequested)
	}
	// 入力メール値以外の HTML 構造が同一であること。
	normKnown := strings.ReplaceAll(recKnown.Body.String(), "carol@example.com", "EMAIL")
	normUnknown := strings.ReplaceAll(recUnknown.Body.String(), "nobody@example.com", "EMAIL")
	if normKnown != normUnknown {
		t.Fatalf("known vs unknown response differs")
	}

	// 送信されたメールは carol の 1 通だけ。
	msgs := sender.Messages()
	if len(msgs) != 1 || msgs[0].To != "carol@example.com" || msgs[0].Subject != mailer.SubjectVerifyCode {
		t.Fatalf("sent mails = %+v, want 1 mail to carol", msgs)
	}
	code := extractSixDigitCode(t, msgs[0].Body)

	// 60 秒以内の再請求でも文面は変わらず、メールは増えないこと。
	recResend := postReset("carol@example.com")
	if recResend.Code != http.StatusOK || !strings.Contains(recResend.Body.String(), msgPasswordResetRequested) {
		t.Fatalf("60s resend response changed: %d", recResend.Code)
	}
	if len(sender.Messages()) != 1 {
		t.Fatalf("60s resend sent another mail: count=%d", len(sender.Messages()))
	}

	// 送信失敗時も文面は変わらないこと。
	sender.err = errors.New("smtp down")
	recFail := postReset("nobody2@example.com")
	if recFail.Code != http.StatusOK || !strings.Contains(recFail.Body.String(), msgPasswordResetRequested) {
		t.Fatalf("mail failure changed response: %d", recFail.Code)
	}
	sender.err = nil

	// 弱いパスワード・漏洩パスワードは確認コード消費前に 400 で弾く。
	for _, badPW := range []string{"new-carol-pw", "Password123!", "Qwerty123456!"} {
		weakForm := url.Values{
			"csrf":             {"tok"},
			"email":            {"carol@example.com"},
			"code":             {code},
			"password":         {badPW},
			"password_confirm": {badPW},
		}
		weakReq := httptest.NewRequest(http.MethodPost, "http://example.local/password-reset/complete", strings.NewReader(weakForm.Encode()))
		weakReq.RemoteAddr = "198.51.100.200:2222"
		weakReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		weakReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		weakRec := httptest.NewRecorder()
		h.ServeHTTP(weakRec, weakReq)
		if weakRec.Code != http.StatusBadRequest {
			t.Errorf("weak/breached reset password %q = %d, want 400", badPW, weakRec.Code)
		}
	}

	// 別 IP からでも再設定を完了できること（IP 制限なし）。
	const newStrongPW = "C9#rL2$mP7@v"
	completeForm := url.Values{
		"csrf":             {"tok"},
		"email":            {"carol@example.com"},
		"code":             {code},
		"password":         {newStrongPW},
		"password_confirm": {newStrongPW},
	}
	compReq := httptest.NewRequest(http.MethodPost, "http://example.local/password-reset/complete", strings.NewReader(completeForm.Encode()))
	compReq.RemoteAddr = "198.51.100.200:2222"
	compReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	compReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	compRec := httptest.NewRecorder()
	h.ServeHTTP(compRec, compReq)
	if compRec.Code != http.StatusOK || !strings.Contains(compRec.Body.String(), `/login`) {
		t.Fatalf("POST /password-reset/complete = %d body=%s", compRec.Code, compRec.Body.String())
	}

	// 旧セッションが無効化され、新パスワードでログインできること。
	checkOld := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	checkOld.AddCookie(oldSess)
	checkOldRec := httptest.NewRecorder()
	h.ServeHTTP(checkOldRec, checkOld)
	if checkOldRec.Code != http.StatusUnauthorized {
		t.Fatalf("old session survived password reset: code=%d", checkOldRec.Code)
	}
	if loginSessionCookie(t, srv, "carol", newStrongPW) == nil {
		t.Fatal("new password login failed")
	}
	// 使用済みコードは再利用不可。
	reuseReq := httptest.NewRequest(http.MethodPost, "http://example.local/password-reset/complete", strings.NewReader(completeForm.Encode()))
	reuseReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reuseReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	reuseRec := httptest.NewRecorder()
	h.ServeHTTP(reuseRec, reuseReq)
	if reuseRec.Code != http.StatusBadRequest || !strings.Contains(reuseRec.Body.String(), errMsgCodeExpired) {
		t.Fatalf("reused reset code = %d body=%s", reuseRec.Code, reuseRec.Body.String())
	}
}
