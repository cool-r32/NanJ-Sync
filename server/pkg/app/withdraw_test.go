package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

func extractWithdrawToken(t *testing.T, body string) string {
	t.Helper()
	re := regexp.MustCompile(`/withdraw/confirm\?token=([0-9a-f]{64})`)
	m := re.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("no withdraw token URL found in mail body:\n%s", body)
	}
	return m[1]
}

func TestWithdrawDisabledWhenSMTPUnset(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/settings/withdraw"},
		{http.MethodGet, "/withdraw/confirm?token=abc"},
		{http.MethodPost, "/withdraw/confirm"},
	} {
		body := strings.NewReader("")
		if tc.method == http.MethodPost {
			body = strings.NewReader("csrf=tok")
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

func TestWithdrawVisibilityAndAccessControl(t *testing.T) {
	srv, sender := newMailEnabledServer(t)
	h := srv.handler()

	// .env 管理者（bob）にはセクションを出さず、直接 POST も 403。
	bobSess := loginSessionCookie(t, srv, "bob", "bob-pass")
	bobGet := httptest.NewRequest(http.MethodGet, "http://example.local/settings", nil)
	bobGet.AddCookie(bobSess)
	bobRec := httptest.NewRecorder()
	h.ServeHTTP(bobRec, bobGet)
	if bobRec.Code != http.StatusOK || strings.Contains(bobRec.Body.String(), `id="account-withdraw"`) {
		t.Fatalf(".env admin must not see withdraw section: code=%d", bobRec.Code)
	}
	bobPost := httptest.NewRequest(http.MethodPost, "http://example.local/settings/withdraw", strings.NewReader("csrf=tok&current_password=bob-pass"))
	bobPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	bobPost.AddCookie(bobSess)
	bobPost.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	bobPostRec := httptest.NewRecorder()
	h.ServeHTTP(bobPostRec, bobPost)
	if bobPostRec.Code != http.StatusForbidden {
		t.Fatalf(".env admin POST /settings/withdraw = %d, want 403", bobPostRec.Code)
	}

	// メール未登録 DB ユーザー（alice）には案内文のみ出し、直接 POST は 403。
	aliceSess := loginSessionCookie(t, srv, "alice", "alice-pass")
	aliceGet := httptest.NewRequest(http.MethodGet, "http://example.local/settings", nil)
	aliceGet.AddCookie(aliceSess)
	aliceRec := httptest.NewRecorder()
	h.ServeHTTP(aliceRec, aliceGet)
	if aliceRec.Code != http.StatusOK ||
		!strings.Contains(aliceRec.Body.String(), `id="account-withdraw"`) ||
		!strings.Contains(aliceRec.Body.String(), `メールアドレスが未登録やから`) ||
		strings.Contains(aliceRec.Body.String(), `action="/settings/withdraw"`) {
		t.Fatalf("unregistered-email DB user settings mismatch: code=%d", aliceRec.Code)
	}
	alicePost := httptest.NewRequest(http.MethodPost, "http://example.local/settings/withdraw", strings.NewReader("csrf=tok&current_password=alice-pass"))
	alicePost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	alicePost.AddCookie(aliceSess)
	alicePost.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	alicePostRec := httptest.NewRecorder()
	h.ServeHTTP(alicePostRec, alicePost)
	if alicePostRec.Code != http.StatusForbidden {
		t.Fatalf("unregistered-email POST /settings/withdraw = %d, want 403", alicePostRec.Code)
	}
	if len(sender.Messages()) != 0 {
		t.Fatalf("no mail should be sent, got %d", len(sender.Messages()))
	}
}

func TestWithdrawPasswordRateLimitAndSMTPFailure(t *testing.T) {
	srv, sender := newMailEnabledServer(t)
	h := srv.handler()
	ctx := context.Background()

	const carolPW = "C9#rL2$mP7@v"
	if err := srv.store.CreateUserWithEmail(ctx, "carol-1", carolPW, "carol@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail carol-1: %v", err)
	}
	carolSess := loginSessionCookie(t, srv, "carol-1", carolPW)

	// 1. パスワード誤りはエラーでメール送信なし。
	wrongForm := url.Values{"csrf": {"tok"}, "current_password": {"wrong"}}
	wrongReq := httptest.NewRequest(http.MethodPost, "http://example.local/settings/withdraw", strings.NewReader(wrongForm.Encode()))
	wrongReq.RemoteAddr = "192.0.2.30:1111"
	wrongReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wrongReq.AddCookie(carolSess)
	wrongReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	wrongRec := httptest.NewRecorder()
	h.ServeHTTP(wrongRec, wrongReq)
	if wrongRec.Code != http.StatusSeeOther || !strings.Contains(wrongRec.Header().Get("Location"), "withdraw_error=") {
		t.Fatalf("wrong password withdraw = %d Location=%q", wrongRec.Code, wrongRec.Header().Get("Location"))
	}
	if len(sender.Messages()) != 0 {
		t.Fatalf("wrong password must not send mail")
	}

	// 2. SMTP 送信失敗時はトークンが失効する。
	sender.err = errors.New("smtp down")
	failForm := url.Values{"csrf": {"tok"}, "current_password": {carolPW}}
	failReq := httptest.NewRequest(http.MethodPost, "http://example.local/settings/withdraw", strings.NewReader(failForm.Encode()))
	failReq.RemoteAddr = "192.0.2.31:1111"
	failReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	failReq.AddCookie(carolSess)
	failReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	failRec := httptest.NewRecorder()
	h.ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusSeeOther || !strings.Contains(failRec.Header().Get("Location"), url.QueryEscape(errMsgMailSendFailed)) {
		t.Fatalf("smtp failure withdraw = %d Location=%q", failRec.Code, failRec.Header().Get("Location"))
	}
	sender.err = nil

	// 3. 60 秒以内の再請求はレート制限で弾かれる（失敗時に発行された行の created_at による）。
	rlReq := httptest.NewRequest(http.MethodPost, "http://example.local/settings/withdraw", strings.NewReader(failForm.Encode()))
	rlReq.RemoteAddr = "192.0.2.32:1111"
	rlReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rlReq.AddCookie(carolSess)
	rlReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	rlRec := httptest.NewRecorder()
	h.ServeHTTP(rlRec, rlReq)
	if rlRec.Code != http.StatusSeeOther || !strings.Contains(rlRec.Header().Get("Location"), url.QueryEscape(errMsgCodeRateLimited)) {
		t.Fatalf("rate-limited withdraw = %d Location=%q", rlRec.Code, rlRec.Header().Get("Location"))
	}
}

func TestWithdrawFullConfirmPrefetchCrossUserAndReopen(t *testing.T) {
	srv, sender := newMailEnabledServer(t)
	h := srv.handler()
	ctx := context.Background()

	dir := t.TempDir()
	srv.cfg.PostCookiePath = dir + "/post_cookies.json"
	thumbs := &stubThumbService{}
	srv.thumbs = thumbs

	const carolPW = "C9#rL2$mP7@v"
	if err := srv.store.CreateUserWithEmail(ctx, "carol-1", carolPW, "carol@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail carol-1: %v", err)
	}
	// 満員（10 人）にする: alice (1) + carol-1 (1) + filler (8)。
	for i := 2; i <= 9; i++ {
		name := "filler" + string(rune('0'+i))
		if err := srv.store.CreateUser(ctx, name, "K9#mP2$vL7@q", false); err != nil {
			t.Fatalf("CreateUser(%s): %v", name, err)
		}
	}
	if err := srv.store.RecordRead(ctx, "carol-1", "https://example.invalid/t/1/", "スレ1"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}
	if err := srv.store.RecordPost(ctx, "carol-1", "https://example.invalid/t/1/", "スレ1", "本文"); err != nil {
		t.Fatalf("RecordPost: %v", err)
	}
	jarPath := srv.cfg.PostCookiePathFor("carol-1")
	if err := os.WriteFile(jarPath, []byte(`{"sid":"secret"}`), 0o600); err != nil {
		t.Fatalf("write jar: %v", err)
	}
	posterStub := &stubPoster{}
	srv.poster.byUser = map[string]threadPoster{"carol-1": posterStub}
	srv.updateFreshStatus("carol-1", func(st *freshCheckStatus) {
		st.EverRan = true
		st.WithNew = 3
	})

	carolSess := loginSessionCookie(t, srv, "carol-1", carolPW)
	aliceSess := loginSessionCookie(t, srv, "alice", "alice-pass")

	// 退会申込。
	reqForm := url.Values{"csrf": {"tok"}, "current_password": {carolPW}}
	req := httptest.NewRequest(http.MethodPost, "http://example.local/settings/withdraw", strings.NewReader(reqForm.Encode()))
	req.RemoteAddr = "192.0.2.40:1111"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(carolSess)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), url.QueryEscape(msgWithdrawMailSent)) {
		t.Fatalf("POST /settings/withdraw = %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}
	msgs := sender.Messages()
	if len(msgs) != 1 || msgs[0].To != "carol@example.com" {
		t.Fatalf("unexpected sent mails: %+v", msgs)
	}
	rawTok := extractWithdrawToken(t, msgs[0].Body)

	// メール先読み相当の GET では削除されない。
	getConfirm := httptest.NewRequest(http.MethodGet, "http://example.local/withdraw/confirm?token="+rawTok, nil)
	getConfirmRec := httptest.NewRecorder()
	h.ServeHTTP(getConfirmRec, getConfirm)
	if getConfirmRec.Code != http.StatusOK || !strings.Contains(getConfirmRec.Body.String(), `ほんまに退会するで`) ||
		!strings.Contains(getConfirmRec.Body.String(), `data-theme="light"`) {
		t.Fatalf("GET /withdraw/confirm = %d body=%s", getConfirmRec.Code, getConfirmRec.Body.String())
	}
	if _, found, _ := srv.store.GetUser(ctx, "carol-1"); !found {
		t.Fatalf("GET /withdraw/confirm must not delete user")
	}

	// 別ユーザー（alice）でログイン中の GET・POST は 403。
	crossGet := httptest.NewRequest(http.MethodGet, "http://example.local/withdraw/confirm?token="+rawTok, nil)
	crossGet.AddCookie(aliceSess)
	crossGetRec := httptest.NewRecorder()
	h.ServeHTTP(crossGetRec, crossGet)
	if crossGetRec.Code != http.StatusForbidden {
		t.Fatalf("cross-user GET /withdraw/confirm = %d, want 403", crossGetRec.Code)
	}
	crossPostForm := url.Values{"csrf": {"tok"}, "token": {rawTok}}
	crossPost := httptest.NewRequest(http.MethodPost, "http://example.local/withdraw/confirm", strings.NewReader(crossPostForm.Encode()))
	crossPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	crossPost.AddCookie(aliceSess)
	crossPost.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	crossPostRec := httptest.NewRecorder()
	h.ServeHTTP(crossPostRec, crossPost)
	if crossPostRec.Code != http.StatusForbidden {
		t.Fatalf("cross-user POST /withdraw/confirm = %d, want 403", crossPostRec.Code)
	}

	// 本人による POST 確定。
	okPost := httptest.NewRequest(http.MethodPost, "http://example.local/withdraw/confirm", strings.NewReader(crossPostForm.Encode()))
	okPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	okPost.AddCookie(carolSess)
	okPost.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	okPostRec := httptest.NewRecorder()
	h.ServeHTTP(okPostRec, okPost)
	if okPostRec.Code != http.StatusOK || !strings.Contains(okPostRec.Body.String(), `退会できたで`) {
		t.Fatalf("POST /withdraw/confirm = %d body=%s", okPostRec.Code, okPostRec.Body.String())
	}

	// セッション Cookie が破棄され、旧セッションが無効化される。
	var cleared bool
	for _, c := range okPostRec.Result().Cookies() {
		if c.Name == sessionCookieName && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Errorf("session cookie was not cleared on withdrawal")
	}
	oldSessReq := httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
	oldSessReq.AddCookie(carolSess)
	oldSessRec := httptest.NewRecorder()
	h.ServeHTTP(oldSessRec, oldSessReq)
	if oldSessRec.Code != http.StatusUnauthorized {
		t.Errorf("old session survived withdrawal: %d", oldSessRec.Code)
	}

	// ユーザー DB の行・cookie jar・poster・fresh・thumb キャッシュが掃除される。
	if _, found, _ := srv.store.GetUser(ctx, "carol-1"); found {
		t.Fatalf("carol-1 still in users table after withdrawal")
	}
	if _, err := os.Stat(jarPath); !os.IsNotExist(err) {
		t.Errorf("jar still exists after withdrawal: %v", err)
	}
	if !posterStub.invalidated {
		t.Errorf("poster not invalidated on withdrawal")
	}
	if st := srv.freshStatusSnapshot("carol-1"); st.EverRan {
		t.Errorf("fresh status survived withdrawal: %+v", st)
	}
	if len(thumbs.deleted) != 1 || thumbs.deleted[0] != "carol-1" {
		t.Errorf("thumbs.deleted = %v, want [carol-1]", thumbs.deleted)
	}

	// 日次読み込み・書き込み DB のログは保持される。
	if rc, err := srv.store.CountReadHistory(ctx, "carol-1"); err != nil || rc != 1 {
		t.Errorf("read history count after withdrawal = %d err=%v, want 1", rc, err)
	}
	if pc, err := srv.store.CountPostHistory(ctx, "carol-1"); err != nil || pc != 1 {
		t.Errorf("post history count after withdrawal = %d err=%v, want 1", pc, err)
	}

	// 同じトークンの再利用は無効。
	reusePost := httptest.NewRequest(http.MethodPost, "http://example.local/withdraw/confirm", strings.NewReader(crossPostForm.Encode()))
	reusePost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reusePost.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	reuseRec := httptest.NewRecorder()
	h.ServeHTTP(reuseRec, reusePost)
	if reuseRec.Code != http.StatusBadRequest {
		t.Errorf("reused withdraw token = %d, want 400", reuseRec.Code)
	}

	// 退会済みユーザー名（および衝突名）での再登録は拒否される。
	for _, candidate := range []string{"carol-1", "CAROL_1"} {
		form := url.Values{"csrf": {"tok"}, "agreed_terms": {"1"}, "username": {candidate}, "email": {"again@example.com"}}
		sreq := httptest.NewRequest(http.MethodPost, "http://example.local/signup", strings.NewReader(form.Encode()))
		sreq.RemoteAddr = "192.0.2.41:1111"
		sreq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		sreq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		srec := httptest.NewRecorder()
		h.ServeHTTP(srec, sreq)
		if srec.Code != http.StatusBadRequest || !strings.Contains(srec.Body.String(), errMsgUsernameUnavailable) {
			t.Errorf("withdrawn username re-signup %q = %d body=%s", candidate, srec.Code, srec.Body.String())
		}
	}

	// 空いた 1 枠で新規別ユーザーのサインアップが先着で再開している。
	openReq := httptest.NewRequest(http.MethodGet, "http://example.local/signup", nil)
	openRec := httptest.NewRecorder()
	h.ServeHTTP(openRec, openReq)
	if openRec.Code != http.StatusOK || strings.Contains(openRec.Body.String(), errMsgUserLimitFull) {
		t.Fatalf("signup did not reopen after withdrawal: code=%d", openRec.Code)
	}
}

func TestSanitizeNextRejectsWithdrawConfirm(t *testing.T) {
	if got := sanitizeNext("/withdraw/confirm?token=abc"); got != "/" {
		t.Errorf("sanitizeNext(/withdraw/confirm?token=abc) = %q, want /", got)
	}
}
