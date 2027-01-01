package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/mailer"
	"github.com/romtenma/monasync/pkg/store"
)

var issuedAPITokenHTMLRe = regexp.MustCompile(`<code class="token-value" id="issued-api-token">([a-z2-7]{32})</code>`)

func extractIssuedAPIToken(t *testing.T, body string) string {
	t.Helper()
	m := issuedAPITokenHTMLRe.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("issued API token not found in response body:\n%s", body)
	}
	return m[1]
}

func apiTestCSRFPost(t *testing.T, h http.Handler, sess *http.Cookie, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	const csrfVal = "api-pw-test-csrf"
	f := url.Values{}
	for k, v := range form {
		f[k] = append([]string(nil), v...)
	}
	f.Set("csrf", csrfVal)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrfVal})
	if sess != nil {
		req.AddCookie(sess)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func apiTestGet(h http.Handler, sess *http.Cookie, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if sess != nil {
		req.AddCookie(sess)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func apiTestSync(h http.Handler, path, user, pass, xmlBody string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(xmlBody))
	req.Header.Set("Authorization", basicAuth(user, pass))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func apiTestLoginRaw(h http.Handler, user, pass string) *httptest.ResponseRecorder {
	const csrfVal = "api-pw-login-csrf"
	form := url.Values{
		"csrf":     {csrfVal},
		"username": {user},
		"password": {pass},
	}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrfVal})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type noopMailSender struct {
	last mailer.Message
}

func (m *noopMailSender) Send(_ context.Context, msg mailer.Message) error {
	m.last = msg
	return nil
}

func TestAPIPasswordGoldenXMLByteIdentical(t *testing.T) {
	const minimalSyncXML = `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="0" client_id="424242" sync_rl="post" client_name="2chMate" client_version="0.8.10.252" os="Android 15">
  <entities>
    <th id="1" url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="1" now="2" count="3" rt="1700000000" pt="0"/>
    <th id="2" url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6"/>
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★" id_list="1"/>
    <dir name="★★" id_list="2"/>
  </thread_group>
  <thread_group category="label" struct="default">
    <dir name="ラベル1" id_list="1"/>
  </thread_group>
</sync2ch_request>`

	wantSyncA := goldenExpect{
		step:   "A",
		sha256: "70d958caa8ec5d44f09f0581e59572b93d9542034e12df0a417077e2100588ab",
		body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_response sync_number="1">
  <thread_group category="favorite">
    <dir name="★">
      <thread url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="1" now="2" count="3" s="a" />
    </dir>
    <dir name="★★">
      <thread url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6" s="a" />
    </dir>
  </thread_group>
</sync2ch_response>`,
	}
	wantSync3A := goldenExpect{
		step:   "A",
		sha256: "da970f129ad7df113cbb13384df2ce4011bf5f6eaacc1b929259b43173ab0f62",
		body: `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_response result="ok" client_id="424242" sync_number="1" remain="29">
  <entities>
    <th id="0" url="https://example.com/test/read.cgi/board/100/" title="スレ100" read="1" now="2" count="3" s="a" />
    <th id="1" url="https://example.com/test/read.cgi/board/200/" title="スレ200" read="4" now="5" count="6" s="a" />
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★">
      <th id="0" />
    </dir>
    <dir name="★★">
      <th id="1" />
    </dir>
  </thread_group>
</sync2ch_response>`,
	}

	assertGolden := func(t *testing.T, path string, rec *httptest.ResponseRecorder, exp goldenExpect) {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200; body=%s", path, rec.Code, rec.Body.String())
		}
		got := rec.Body.Bytes()
		sum := sha256.Sum256(got)
		gotSHA := hex.EncodeToString(sum[:])
		if !bytes.Equal(got, []byte(exp.body)) || gotSHA != exp.sha256 {
			t.Fatalf("%s golden XML mismatch\ngot sha=%s want sha=%s\ngot:\n%s\nwant:\n%s",
				path, gotSHA, exp.sha256, string(got), exp.body)
		}
	}

	endpoints := []struct {
		path string
		exp  goldenExpect
	}{
		{"/api/sync", wantSyncA},
		{"/api/sync3", wantSync3A},
	}

	for _, ep := range endpoints {
		t.Run("db_unissued_"+ep.path, func(t *testing.T) {
			st := openAppTestStore(t)
			t.Cleanup(func() { _ = st.Close() })
			if err := st.CreateUser(context.Background(), "alice", "AlicePass!123", false); err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			srv := New(config.Config{User: "admin", Password: "admin-pass", DailyLimit: 30}, st)
			rec := apiTestSync(srv.handler(), ep.path, "alice", "AlicePass!123", minimalSyncXML)
			assertGolden(t, ep.path, rec, ep.exp)
		})

		t.Run("db_issued_"+ep.path, func(t *testing.T) {
			st := openAppTestStore(t)
			t.Cleanup(func() { _ = st.Close() })
			if err := st.CreateUser(context.Background(), "alice", "AlicePass!123", false); err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			tok, _, err := st.IssueUserAPIPassword(context.Background(), "alice")
			if err != nil {
				t.Fatalf("IssueUserAPIPassword: %v", err)
			}
			srv := New(config.Config{User: "admin", Password: "admin-pass", DailyLimit: 30}, st)
			h := srv.handler()
			if bad := apiTestSync(h, ep.path, "alice", "AlicePass!123", minimalSyncXML); bad.Code != http.StatusUnauthorized {
				t.Fatalf("%s login password fallback got %d, want 401", ep.path, bad.Code)
			}
			rec := apiTestSync(h, ep.path, "alice", tok, minimalSyncXML)
			assertGolden(t, ep.path, rec, ep.exp)
		})

		t.Run("env_separated_"+ep.path, func(t *testing.T) {
			st := openAppTestStore(t)
			t.Cleanup(func() { _ = st.Close() })
			srv := New(config.Config{
				User:        "admin",
				Password:    "admin-login",
				APIPassword: "admin-api-secret-value",
				DailyLimit:  30,
			}, st)
			h := srv.handler()
			if bad := apiTestSync(h, ep.path, "admin", "admin-login", minimalSyncXML); bad.Code != http.StatusUnauthorized {
				t.Fatalf("%s env login password fallback got %d, want 401", ep.path, bad.Code)
			}
			rec := apiTestSync(h, ep.path, "admin", "admin-api-secret-value", minimalSyncXML)
			assertGolden(t, ep.path, rec, ep.exp)
		})
	}
}

func TestAPIPasswordAuthMatrixAndUI(t *testing.T) {
	const minimalSyncXML = `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="0" client_id="1" sync_rl="post">
  <entities/>
  <thread_group category="favorite" struct="default"/>
</sync2ch_request>`

	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	const aliceLogin = "AliceStrong!12"
	if err := st.CreateUserWithEmail(ctx, "alice", aliceLogin, "alice@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail: %v", err)
	}

	cfg := config.Config{
		User:       "super",
		Password:   "super-login",
		DailyLimit: 30,
		EnvAccounts: []config.EnvAccount{
			{Username: "super", Password: "super-login", APIPassword: "super-api", IsSuperAdmin: true},
			{Username: "mgr1", Password: "mgr1-login", APIPassword: "", IsSuperAdmin: false},
			{Username: "mgr2", Password: "mgr2-login", APIPassword: "mgr2-api", IsSuperAdmin: false},
		},
	}
	srv := New(cfg, st)
	mailStub := &noopMailSender{}
	srv.SetMailSender(mailStub)
	h := srv.handler()

	// 1. .env アカウントマトリクス（super: 分離済み、mgr1: 未設定、mgr2: 分離済み）。
	if r := apiTestLoginRaw(h, "super", "super-login"); r.Code != http.StatusSeeOther {
		t.Fatalf("super login with Password = %d, want 303", r.Code)
	}
	if r := apiTestLoginRaw(h, "super", "super-api"); r.Code != http.StatusUnauthorized {
		t.Fatalf("super login with APIPassword = %d, want 401", r.Code)
	}
	for _, ep := range []string{"/api/sync", "/api/sync1", "/api/sync3"} {
		if r := apiTestSync(h, ep, "super", "super-api", minimalSyncXML); r.Code != http.StatusOK {
			t.Fatalf("super %s with APIPassword = %d, want 200", ep, r.Code)
		}
		if r := apiTestSync(h, ep, "super", "super-login", minimalSyncXML); r.Code != http.StatusUnauthorized {
			t.Fatalf("super %s with Password = %d, want 401", ep, r.Code)
		}
	}
	// mgr1（未設定）は共用。
	if r := apiTestLoginRaw(h, "mgr1", "mgr1-login"); r.Code != http.StatusSeeOther {
		t.Fatalf("mgr1 login = %d, want 303", r.Code)
	}
	if r := apiTestSync(h, "/api/sync", "mgr1", "mgr1-login", minimalSyncXML); r.Code != http.StatusOK {
		t.Fatalf("mgr1 sync = %d, want 200", r.Code)
	}
	// mgr2（分離済み）。
	if r := apiTestLoginRaw(h, "mgr2", "mgr2-api"); r.Code != http.StatusUnauthorized {
		t.Fatalf("mgr2 login with APIPassword = %d, want 401", r.Code)
	}
	if r := apiTestSync(h, "/api/sync", "mgr2", "mgr2-login", minimalSyncXML); r.Code != http.StatusUnauthorized {
		t.Fatalf("mgr2 sync with Password = %d, want 401", r.Code)
	}
	if r := apiTestSync(h, "/api/sync", "mgr2", "mgr2-api", minimalSyncXML); r.Code != http.StatusOK {
		t.Fatalf("mgr2 sync with APIPassword = %d, want 200", r.Code)
	}

	// .env 管理者は WebUI から POST できない（403）。
	superSess := loginSessionCookie(t, srv, "super", "super-login")
	if r := apiTestCSRFPost(t, h, superSess, "/settings/api-password", url.Values{"action": {"issue"}, "current_password": {"super-login"}}); r.Code != http.StatusForbidden {
		t.Fatalf("env admin POST /settings/api-password = %d, want 403", r.Code)
	}
	if body := apiTestGet(h, superSess, "/settings/api-password").Body.String(); !strings.Contains(body, "環境変数で API 接続用パスワードを分離済みやで") {
		t.Fatalf("env admin separated UI wording missing")
	}

	// 2. DB ユーザー: 未発行状態。
	aliceSess := loginSessionCookie(t, srv, "alice", aliceLogin)
	if body := apiTestGet(h, aliceSess, "/settings").Body.String(); !strings.Contains(body, `href="/settings/api-password">API パスワードを管理するで →</a>`) {
		t.Fatalf("/settings missing link to /settings/api-password")
	}
	if body := apiTestGet(h, aliceSess, "/settings/api-password").Body.String(); !strings.Contains(body, "まだ発行しとらへんで") {
		t.Fatalf("unissued status missing")
	}
	for _, ep := range []string{"/api/sync", "/api/sync1", "/api/sync3"} {
		if r := apiTestSync(h, ep, "alice", aliceLogin, minimalSyncXML); r.Code != http.StatusOK {
			t.Fatalf("alice unissued %s = %d, want 200", ep, r.Code)
		}
	}

	// CSRF 欠落は 403。
	noCSRFReq := httptest.NewRequest(http.MethodPost, "/settings/api-password", strings.NewReader("action=issue&current_password="+url.QueryEscape(aliceLogin)))
	noCSRFReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noCSRFReq.AddCookie(aliceSess)
	noCSRFRec := httptest.NewRecorder()
	h.ServeHTTP(noCSRFRec, noCSRFReq)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF = %d, want 403", noCSRFRec.Code)
	}

	// 3. 発行: 200 + Cache-Control: no-store + 32 文字トークン 1 回表示。
	issueRec := apiTestCSRFPost(t, h, aliceSess, "/settings/api-password", url.Values{
		"action":           {"issue"},
		"current_password": {aliceLogin},
	})
	if issueRec.Code != http.StatusOK {
		t.Fatalf("issue POST = %d, want 200; body=%s", issueRec.Code, issueRec.Body.String())
	}
	if cc := issueRec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("issue Cache-Control = %q, want no-store", cc)
	}
	token1 := extractIssuedAPIToken(t, issueRec.Body.String())
	issueBody := issueRec.Body.String()
	for _, want := range []string{
		`<code class="token-value" id="issued-api-token">`,
		`id="copy-api-token"`,
		`id="copy-api-token-feedback" role="status" aria-live="polite" hidden`,
		`createRange`,
		`execCommand('copy')`,
		`選択したから長押しでコピーしてや`,
	} {
		if !strings.Contains(issueBody, want) {
			t.Errorf("issue response missing copy fallback element %q", want)
		}
	}

	// 再読込・/settings の HTML には平文トークンが含まれない。
	afterGet := apiTestGet(h, aliceSess, "/settings/api-password")
	if afterGet.Code != http.StatusOK {
		t.Fatalf("GET after issue = %d, want 200", afterGet.Code)
	}
	if strings.Contains(afterGet.Body.String(), token1) {
		t.Fatalf("GET /settings/api-password leaked issued token")
	}
	if !strings.Contains(afterGet.Body.String(), "発行済みやで") {
		t.Fatalf("issued status missing after issue")
	}
	if strings.Contains(apiTestGet(h, aliceSess, "/settings").Body.String(), token1) {
		t.Fatalf("GET /settings leaked issued token")
	}

	// 4. 発行済み状態の全経路マトリクス（API パスワードは Web ログイン・本人確認に使えない）。
	if r := apiTestLoginRaw(h, "alice", token1); r.Code != http.StatusUnauthorized {
		t.Fatalf("POST /login with API token = %d, want 401", r.Code)
	}
	if r := apiTestLoginRaw(h, "alice", aliceLogin); r.Code != http.StatusSeeOther {
		t.Fatalf("POST /login with login password = %d, want 303", r.Code)
	}
	for _, ep := range []string{"/api/sync", "/api/sync1", "/api/sync3"} {
		if r := apiTestSync(h, ep, "alice", token1, minimalSyncXML); r.Code != http.StatusOK {
			t.Fatalf("alice issued %s with token1 = %d, want 200", ep, r.Code)
		}
		if r := apiTestSync(h, ep, "alice", aliceLogin, minimalSyncXML); r.Code != http.StatusUnauthorized {
			t.Fatalf("alice issued %s with login password = %d, want 401", ep, r.Code)
		}
	}
	if r := apiTestCSRFPost(t, h, aliceSess, "/settings/email", url.Values{
		"new_email":        {"alice2@example.com"},
		"current_password": {token1},
	}); r.Code != http.StatusSeeOther || !strings.Contains(r.Header().Get("Location"), "email_error=") {
		t.Fatalf("POST /settings/email must reject API token: code=%d loc=%q", r.Code, r.Header().Get("Location"))
	}
	if r := apiTestCSRFPost(t, h, aliceSess, "/settings/withdraw", url.Values{
		"current_password": {token1},
	}); r.Code != http.StatusSeeOther || !strings.Contains(r.Header().Get("Location"), "withdraw_error=") {
		t.Fatalf("POST /settings/withdraw must reject API token: code=%d loc=%q", r.Code, r.Header().Get("Location"))
	}
	if r := apiTestCSRFPost(t, h, aliceSess, "/settings/api-password", url.Values{
		"action":           {"rotate"},
		"confirm":          {"1"},
		"current_password": {token1},
	}); r.Code != http.StatusUnauthorized {
		t.Fatalf("POST /settings/api-password rotate must reject API token as current_password: %d", r.Code)
	}

	// 発行済み状態で action=issue（confirm 無し）を送っても既存トークンを上書きできない（400）。
	if r := apiTestCSRFPost(t, h, aliceSess, "/settings/api-password", url.Values{
		"action":           {"issue"},
		"current_password": {aliceLogin},
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("issue while already issued = %d, want 400", r.Code)
	}
	if r := apiTestSync(h, "/api/sync", "alice", token1, minimalSyncXML); r.Code != http.StatusOK {
		t.Fatalf("token1 must stay valid after rejected duplicate issue = %d, want 200", r.Code)
	}

	// confirm=1 欠落は 400。
	if r := apiTestCSRFPost(t, h, aliceSess, "/settings/api-password", url.Values{
		"action":           {"rotate"},
		"current_password": {aliceLogin},
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("rotate without confirm = %d, want 400", r.Code)
	}
	if r := apiTestCSRFPost(t, h, aliceSess, "/settings/api-password", url.Values{
		"action":           {"revoke"},
		"current_password": {aliceLogin},
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("revoke without confirm = %d, want 400", r.Code)
	}

	// 5. 再発行: 旧トークン即座 401、新トークン 200、セッション維持。
	rotateRec := apiTestCSRFPost(t, h, aliceSess, "/settings/api-password", url.Values{
		"action":           {"rotate"},
		"confirm":          {"1"},
		"current_password": {aliceLogin},
	})
	if rotateRec.Code != http.StatusOK {
		t.Fatalf("rotate POST = %d, want 200", rotateRec.Code)
	}
	if cc := rotateRec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("rotate Cache-Control = %q, want no-store", cc)
	}
	token2 := extractIssuedAPIToken(t, rotateRec.Body.String())
	if token2 == token1 {
		t.Fatalf("rotated token matched previous token")
	}
	if r := apiTestSync(h, "/api/sync", "alice", token1, minimalSyncXML); r.Code != http.StatusUnauthorized {
		t.Fatalf("old token1 after rotate = %d, want 401", r.Code)
	}
	if r := apiTestSync(h, "/api/sync", "alice", token2, minimalSyncXML); r.Code != http.StatusOK {
		t.Fatalf("new token2 after rotate = %d, want 200", r.Code)
	}

	// 6. 管理者によるログイン用パスワード変更後も API パスワードは維持される。
	const aliceAdminChanged = "AliceChanged!34"
	if r := apiTestCSRFPost(t, h, superSess, "/settings/users", url.Values{
		"action":   {"password"},
		"username": {"alice"},
		"password": {aliceAdminChanged},
	}); r.Code != http.StatusSeeOther {
		t.Fatalf("admin password change = %d, want 303", r.Code)
	}
	if r := apiTestLoginRaw(h, "alice", aliceLogin); r.Code != http.StatusUnauthorized {
		t.Fatalf("old login password after admin change = %d, want 401", r.Code)
	}
	if r := apiTestSync(h, "/api/sync", "alice", token2, minimalSyncXML); r.Code != http.StatusOK {
		t.Fatalf("token2 must survive admin password change = %d, want 200", r.Code)
	}

	// 7. メール再設定後も API パスワードは維持される。
	code, err := st.IssueEmailCode(ctx, "alice@example.com", "", store.EmailCodePurposeReset, "198.51.100.1")
	if err != nil {
		t.Fatalf("IssueEmailCode: %v", err)
	}
	const aliceResetPW = "AliceReset!5678"
	if r := apiTestCSRFPost(t, h, nil, "/password-reset/complete", url.Values{
		"email":            {"alice@example.com"},
		"code":             {code},
		"password":         {aliceResetPW},
		"password_confirm": {aliceResetPW},
	}); r.Code != http.StatusOK {
		t.Fatalf("password reset complete = %d, want 200; body=%s", r.Code, r.Body.String())
	}
	if r := apiTestSync(h, "/api/sync", "alice", token2, minimalSyncXML); r.Code != http.StatusOK {
		t.Fatalf("token2 must survive password reset = %d, want 200", r.Code)
	}

	// 8. 無効化: 303 リダイレクト（URL にトークン無し）、ログイン用パスワード共用へ復帰。
	aliceSess2 := loginSessionCookie(t, srv, "alice", aliceResetPW)
	revokeRec := apiTestCSRFPost(t, h, aliceSess2, "/settings/api-password", url.Values{
		"action":           {"revoke"},
		"confirm":          {"1"},
		"current_password": {aliceResetPW},
	})
	if revokeRec.Code != http.StatusSeeOther {
		t.Fatalf("revoke POST = %d, want 303", revokeRec.Code)
	}
	if loc := revokeRec.Header().Get("Location"); strings.Contains(loc, token2) || !strings.Contains(loc, "/settings/api-password?message=") {
		t.Fatalf("unexpected revoke redirect Location: %q", loc)
	}
	if r := apiTestSync(h, "/api/sync", "alice", token2, minimalSyncXML); r.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token2 = %d, want 401", r.Code)
	}
	if r := apiTestSync(h, "/api/sync", "alice", aliceResetPW, minimalSyncXML); r.Code != http.StatusOK {
		t.Fatalf("login password after revoke = %d, want 200", r.Code)
	}
}

func TestAPIPasswordRateLimitAndPublicModeWording(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.CreateUser(ctx, "alice", "AlicePass!1234", false); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, _, err := st.IssueUserAPIPassword(ctx, "alice"); err != nil {
		t.Fatalf("IssueUserAPIPassword: %v", err)
	}

	srv := New(config.Config{User: "super", Password: "super-pass", DailyLimit: 30, PublicMode: true}, st)
	h := srv.handler()

	// 公開モード + .env 管理者（API パスワード未設定）では .env 変数名を出さない。
	superSess := loginSessionCookie(t, srv, "super", "super-pass")
	for _, path := range []string{"/settings", "/settings/api-password"} {
		body := apiTestGet(h, superSess, path).Body.String()
		if !strings.Contains(body, "運用者側で管理しとるで") {
			t.Errorf("%s missing public-mode env admin wording", path)
		}
		if strings.Contains(body, "MONASYNC_API_PASSWORD") {
			t.Errorf("%s leaked env var name in public mode", path)
		}
	}

	// ローカルモードでは .env 変数名を表示する。
	localSrv := New(config.Config{User: "super", Password: "super-pass", DailyLimit: 30, PublicMode: false}, st)
	localSess := loginSessionCookie(t, localSrv, "super", "super-pass")
	for _, path := range []string{"/settings", "/settings/api-password"} {
		if body := apiTestGet(localSrv.handler(), localSess, path).Body.String(); !strings.Contains(body, "MONASYNC_API_PASSWORD") {
			t.Errorf("local %s missing MONASYNC_API_PASSWORD hint", path)
		}
	}

	// 同期 API での失敗（ログイン用パスワード誤送信含む）がレート制限 30 回/分で 429 になる。
	rlSrv := New(config.Config{User: "super", Password: "super-pass", DailyLimit: 30}, st)
	rlH := rlSrv.handler()
	for i := 0; i < authFailMaxPerWindow; i++ {
		rec := apiTestSync(rlH, "/api/sync", "alice", "AlicePass!1234", "<sync2ch_request/>")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: code = %d, want 401", i+1, rec.Code)
		}
	}
	limited := apiTestSync(rlH, "/api/sync", "alice", "AlicePass!1234", "<sync2ch_request/>")
	if limited.Code != http.StatusTooManyRequests || limited.Header().Get("Retry-After") != "60" {
		t.Fatalf("sync rate limit: code=%d retry-after=%q, want 429 / 60", limited.Code, limited.Header().Get("Retry-After"))
	}

	// /settings/api-password の current_password 失敗もレート制限 30 回/分で 429 になる。
	rlSrv2 := New(config.Config{User: "super", Password: "super-pass", DailyLimit: 30}, st)
	rlH2 := rlSrv2.handler()
	aliceSess := loginSessionCookie(t, rlSrv2, "alice", "AlicePass!1234")
	for i := 0; i < authFailMaxPerWindow; i++ {
		rec := apiTestCSRFPost(t, rlH2, aliceSess, "/settings/api-password", url.Values{
			"action":           {"rotate"},
			"confirm":          {"1"},
			"current_password": {"wrong"},
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("api-password attempt %d: code = %d, want 401", i+1, rec.Code)
		}
	}
	postLimited := apiTestCSRFPost(t, rlH2, aliceSess, "/settings/api-password", url.Values{
		"action":           {"rotate"},
		"confirm":          {"1"},
		"current_password": {"wrong"},
	})
	if postLimited.Code != http.StatusTooManyRequests || postLimited.Header().Get("Retry-After") != "60" {
		t.Fatalf("api-password POST rate limit: code=%d retry-after=%q, want 429 / 60", postLimited.Code, postLimited.Header().Get("Retry-After"))
	}
}
