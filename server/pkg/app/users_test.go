package app

// WishList 06: 認証 (DB ユーザー + 環境変数フォールバック)・
// ユーザー管理画面の権限・設定分離・投稿分離・新着チェック
// 分離のテスト。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

// multiUserServer は環境変数のスーパー管理者 user/pass・連番管理者 bob/bob-pass と
// DB の一般ユーザー alice/alice-pass を持つサーバー。
func multiUserServer(t *testing.T) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.CreateUser(ctx, "alice", "alice-pass", false); err != nil {
		t.Fatalf("CreateUser(alice): %v", err)
	}
	return New(config.Config{
		User:       "user",
		Password:   "pass",
		DailyLimit: 99,
		EnvAccounts: []config.EnvAccount{
			{Username: "user", Password: "pass", IsSuperAdmin: true},
			{Username: "bob", Password: "bob-pass", IsSuperAdmin: false},
		},
	}, st)
}

func basicAuthedRequest(method, target, username, password string, form url.Values) *http.Request {
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if username != "" {
		req.Header.Set("Authorization", basicAuth(username, password))
	}
	return req
}

func usersAuthedRequest(t *testing.T, srv *Server, method, target, username, password string, form url.Values) *http.Request {
	t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if username != "" {
		attachSession(t, srv, req, username, password)
	}
	return req
}

func TestAuthenticateDBAndEnvFallback(t *testing.T) {
	srv := multiUserServer(t)
	// DB 側に is_admin=1 が立ったユーザーがいても特権にならないことも検証する。
	if err := srv.store.CreateUser(context.Background(), "dbadmin", "dbadmin-pass", true); err != nil {
		t.Fatalf("CreateUser(dbadmin): %v", err)
	}
	cases := []struct {
		username, password string
		wantOK             bool
		wantAdmin          bool
	}{
		{"user", "pass", true, true},             // 環境変数の主ペア（スーパー管理者）
		{"bob", "bob-pass", true, true},          // 環境変数の連番ペア（管理者）
		{"alice", "alice-pass", true, false},     // DB の一般ユーザー
		{"dbadmin", "dbadmin-pass", true, false}, // DB の is_admin=1 は特権にならない
		{"alice", "pass", false, false},          // 他人のパスワードは不可
		{"alice", "wrong", false, false},
		{"nobody", "alice-pass", false, false},
		{"user", "wrong", false, false},
		{"bob", "wrong", false, false},
	}
	for _, tc := range cases {
		req := basicAuthedRequest(http.MethodGet, "/api/sync", tc.username, tc.password, nil)
		rec := httptest.NewRecorder()
		username, ok := srv.authenticate(rec, req)
		if ok != tc.wantOK {
			t.Errorf("authenticate(%s) ok = %v, want %v", tc.username, ok, tc.wantOK)
			continue
		}
		if !ok {
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("authenticate(%s) status = %d, want 401", tc.username, rec.Code)
			}
			continue
		}
		if username != tc.username {
			t.Errorf("authenticate(%s) username = %q", tc.username, username)
		}
		if got := isAdminFromContext(req.Context()); got != tc.wantAdmin {
			t.Errorf("authenticate(%s) isAdmin = %v, want %v", tc.username, got, tc.wantAdmin)
		}
	}
}

// 環境変数アカウントは DB の状態と独立して動作し、DB に同名残置行があっても
// 環境変数側が優先される。
func TestEnvFallbackSurvivesDBChanges(t *testing.T) {
	srv := multiUserServer(t)
	ctx := context.Background()
	if err := srv.store.CreateUser(ctx, "user", "db-stale-pass", true); err != nil {
		t.Fatalf("CreateUser(user): %v", err)
	}
	req := basicAuthedRequest(http.MethodGet, "/api/sync", "user", "pass", nil)
	if _, ok := srv.authenticate(httptest.NewRecorder(), req); !ok {
		t.Fatalf("authenticate(user, env pass) failed, want ok")
	}
	if !isAdminFromContext(req.Context()) {
		t.Errorf("env super admin is not admin")
	}
	// 同名残置行の古い DB パスワードでは通らない。
	reqStale := basicAuthedRequest(http.MethodGet, "/api/sync", "user", "db-stale-pass", nil)
	if _, ok := srv.authenticate(httptest.NewRecorder(), reqStale); ok {
		t.Errorf("authenticate(user, stale db pass) succeeded, want rejected")
	}
	if err := srv.store.DeleteUser(ctx, "user"); err != nil {
		t.Fatalf("DeleteUser(user): %v", err)
	}
	req2 := basicAuthedRequest(http.MethodGet, "/api/sync", "user", "pass", nil)
	if _, ok := srv.authenticate(httptest.NewRecorder(), req2); !ok {
		t.Errorf("env login after DB delete failed, want ok")
	}
	if !isAdminFromContext(req2.Context()) {
		t.Errorf("env account is not admin, want admin")
	}
}

func TestUsersPageAdminOnly(t *testing.T) {
	srv := multiUserServer(t)

	// 通常ユーザーは 403。
	req := usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "alice", "alice-pass", nil)
	rec := httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("alice GET /settings/users = %d, want 403", rec.Code)
	}
	// 未認証は 401。
	req = usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "", "", nil)
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous GET /settings/users = %d, want 401", rec.Code)
	}
	// 管理者は一覧が見える（環境変数アカウントは一覧に出ない）。
	req = usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "bob", "bob-pass", nil)
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bob GET /settings/users = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"alice", "ユーザー管理やで"} {
		if !strings.Contains(body, want) {
			t.Errorf("users page missing %q", want)
		}
	}
	for _, unwanted := range []string{`name="is_admin"`, `value="promote"`, `value="demote"`, `<td>bob</td>`, `<td>user</td>`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("users page should not contain %q", unwanted)
		}
	}
	// CSRF cookie が発行されている。
	var csrf string
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == csrfCookieName {
			csrf = cookie.Value
		}
	}
	if csrf == "" {
		t.Fatalf("no CSRF cookie issued")
	}

	// CSRF トークン無しの POST は 403。
	const carolPW = "C9#rL2$mP7@v"
	form := url.Values{"action": {"create"}, "username": {"carol"}, "password": {carolPW}}
	req = usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF = %d, want 403", rec.Code)
	}
	if _, found, err := srv.store.GetUser(context.Background(), "carol"); err != nil || found {
		t.Fatalf("carol created without CSRF: found %v, err %v", found, err)
	}

	// トークン付きでも弱い・漏洩パスワードは拒否する。
	weakForm := url.Values{"action": {"create"}, "username": {"carol"}, "password": {"Password123!"}, "csrf": {csrf}}
	weakReq := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", weakForm)
	weakReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
	weakRec := httptest.NewRecorder()
	srv.handleUsers(weakRec, weakReq)
	if _, found, err := srv.store.GetUser(context.Background(), "carol"); err != nil || found {
		t.Fatalf("carol created with weak password: found %v, err %v", found, err)
	}

	// トークン付きなら強いパスワードで作成できる。作成したユーザーはすぐログインできる。
	form.Set("csrf", csrf)
	req = usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST create carol = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	if c := loginSessionCookie(t, srv, "carol", carolPW); c == nil {
		t.Fatalf("carol cannot log in after creation")
	}

	// パスワード変更も弱い・漏洩パスワードは拒否し、強いパスワードなら通る。
	badChg := url.Values{"action": {"password"}, "username": {"carol"}, "password": {"Qwerty123456!"}, "csrf": {csrf}}
	badChgReq := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", badChg)
	badChgReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
	srv.handleUsers(httptest.NewRecorder(), badChgReq)
	if _, ok, _ := srv.store.VerifyUserPassword(context.Background(), "carol", "Qwerty123456!"); ok {
		t.Fatalf("admin password change accepted breached password")
	}

	// 通常ユーザーの POST も 403 (CSRF が一致していても同様)。
	form = url.Values{"action": {"delete"}, "username": {"carol"}, "csrf": {csrf}}
	req = usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "alice", "alice-pass", form)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("alice POST delete carol = %d, want 403", rec.Code)
	}
	if _, found, err := srv.store.GetUser(context.Background(), "carol"); err != nil || !found {
		t.Fatalf("carol deleted by alice: found %v, err %v", found, err)
	}

	// DB 側で is_admin=1 が立っているユーザーでも /settings/users は 403。
	if err := srv.store.CreateUser(context.Background(), "dbadmin", "dbadmin-pass", true); err != nil {
		t.Fatalf("CreateUser(dbadmin): %v", err)
	}
	req = usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "dbadmin", "dbadmin-pass", nil)
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("dbadmin (DB is_admin=1) GET /settings/users = %d, want 403", rec.Code)
	}
}

// 設定画面の保存は自分の設定だけを変える。
func TestSettingsSavedPerUser(t *testing.T) {
	srv := multiUserServer(t)
	ctx := context.Background()

	form := url.Values{
		"deletion_sync_enabled": {"1"},
		"default_view":          {"tree"},
		"font_size":             {"80"},
		"bbsmenu_url_1":         {"https://menu.example/bbsmenu.html"},
		"return":                {"settings"},
	}
	req := usersAuthedRequest(t, srv, http.MethodPost, "/settings", "alice", "alice-pass", form)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("alice POST /settings = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	if enabled, err := srv.store.DeletionSyncEnabled(ctx, "alice"); err != nil || !enabled {
		t.Fatalf("alice deletion sync = %v, %v; want ON", enabled, err)
	}
	if enabled, err := srv.store.DeletionSyncEnabled(ctx, "user"); err != nil || enabled {
		t.Fatalf("user deletion sync = %v, %v; want untouched OFF", enabled, err)
	}
	if tree, err := srv.store.DefaultViewTree(ctx, "alice"); err != nil || !tree {
		t.Fatalf("alice default view tree = %v, %v; want tree ON", tree, err)
	}
	if percent, err := srv.store.FontSizePercent(ctx, "alice"); err != nil || percent != 80 {
		t.Fatalf("alice font = %d, %v; want 80", percent, err)
	}
	if percent, err := srv.store.FontSizePercent(ctx, "user"); err != nil || percent != 100 {
		t.Fatalf("user font = %d, %v; want untouched 100", percent, err)
	}
	if urls, err := srv.store.BBSMenuURLs(ctx, "alice"); err != nil ||
		!strings.Contains(urls, "menu.example") {
		t.Fatalf("alice menu urls = %q, %v; want her setting", urls, err)
	}
	if urls, err := srv.store.BBSMenuURLs(ctx, "bob"); err != nil || urls != "" {
		t.Fatalf("bob menu urls = %q, %v; want empty", urls, err)
	}
}

// メニューブラウザはリクエストユーザーの設定を渡す。
func TestMenuPageUsesRequesterSetting(t *testing.T) {
	srv := multiUserServer(t)
	ctx := context.Background()
	if err := srv.store.SetBBSMenuURLs(ctx, "alice", "https://alice.example/bbsmenu.html"); err != nil {
		t.Fatalf("SetBBSMenuURLs(alice): %v", err)
	}
	stub := &stubMenuFetcher{}
	srv.menu = stub

	req := usersAuthedRequest(t, srv, http.MethodGet, "/boards/menu", "alice", "alice-pass", nil)
	srv.handleMenuPage(httptest.NewRecorder(), req)
	if stub.configured != "https://alice.example/bbsmenu.html" {
		t.Fatalf("menu configured = %q, want alice's setting", stub.configured)
	}
	req = usersAuthedRequest(t, srv, http.MethodGet, "/boards/menu", "bob", "bob-pass", nil)
	srv.handleMenuPage(httptest.NewRecorder(), req)
	if stub.configured != "" {
		t.Fatalf("menu configured for bob = %q, want empty (his own setting)", stub.configured)
	}
}

// 投稿サービスはユーザー別: factory はユーザーごとに呼ばれて
// キャッシュされ、確認トークンは自分のサービスでしか通用しない。
func TestPosterSeparatedPerUser(t *testing.T) {
	srv := multiUserServer(t)
	// 未解禁の一般 DB ユーザーは posterFor が nil を返す。
	if srv.posterFor("alice") != nil {
		t.Fatalf("disabled DB user alice unexpectedly got poster")
	}
	if err := srv.store.SetUserPostEnabled(context.Background(), "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled(alice): %v", err)
	}
	made := map[string]*stubPoster{}
	srv.poster.factory = func(username string) (threadPoster, error) {
		poster := &stubPoster{}
		made[username] = poster
		return poster, nil
	}
	alicePoster := srv.posterFor("alice")
	bobPoster := srv.posterFor("bob")
	if alicePoster == nil || bobPoster == nil || alicePoster == bobPoster {
		t.Fatalf("posters not separated: alice %v, bob %v", alicePoster, bobPoster)
	}
	if srv.posterFor("alice") != alicePoster {
		t.Fatalf("posterFor(alice) not cached")
	}
	if len(made) != 2 {
		t.Fatalf("factory made %d posters, want 2", len(made))
	}

	// factory が失敗した場合はそのユーザーの書き込みだけ無効。
	srv2 := multiUserServer(t)
	if err := srv2.store.SetUserPostEnabled(context.Background(), "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled(alice): %v", err)
	}
	srv2.poster.factory = func(username string) (threadPoster, error) {
		if username == "alice" {
			return nil, errors.New("jar unwritable")
		}
		return &stubPoster{}, nil
	}
	if srv2.posterFor("alice") != nil {
		t.Fatalf("posterFor(alice) with failing factory != nil")
	}
	if srv2.posterFor("bob") == nil {
		t.Fatalf("posterFor(bob) = nil, want working despite alice failure")
	}
	// factory 無しは全体無効。
	srv3 := multiUserServer(t)
	if srv3.posterFor("alice") != nil {
		t.Fatalf("posterFor without factory != nil")
	}
}

// 新着チェックのステータスは自分の分だけ見える。
func TestFreshStatusIsolatedPerUser(t *testing.T) {
	srv := multiUserServer(t)
	srv.updateFreshStatus("alice", func(st *freshCheckStatus) {
		st.EverRan = true
		st.Checked = 7
	})
	if got := srv.freshStatusSnapshot("alice"); !got.EverRan || got.Checked != 7 {
		t.Fatalf("alice fresh status = %+v, want her own", got)
	}
	if got := srv.freshStatusSnapshot("bob"); got.EverRan || got.Checked != 0 {
		t.Fatalf("bob fresh status = %+v, want empty (alice's must not leak)", got)
	}
	req := usersAuthedRequest(t, srv, http.MethodGet, "/api/fresh-check/status", "bob", "bob-pass", nil)
	rec := httptest.NewRecorder()
	srv.handleFreshCheckStatus(rec, req)
	if strings.Contains(rec.Body.String(), `"checked":7`) {
		t.Fatalf("bob status response leaks alice's status: %s", rec.Body.String())
	}
}

// 環境変数アカウント（スーパー管理者 user・管理者 bob）は、本人から見ても
// ユーザー管理画面の一覧に出ず、削除・パスワード変更・昇格/降格の対象にもならない。
func TestEnvAccountsExcludedFromUsersManagement(t *testing.T) {
	srv := multiUserServer(t)
	ctx := context.Background()
	// 旧移行の残置行が DB にあっても一覧へ出さず操作させない。
	if err := srv.store.CreateUser(ctx, "user", "legacy-pw", true); err != nil {
		t.Fatalf("seed leftover user: %v", err)
	}

	for _, actor := range []struct{ u, p string }{{"user", "pass"}, {"bob", "bob-pass"}} {
		req := usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", actor.u, actor.p, nil)
		rec := httptest.NewRecorder()
		srv.handleUsers(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s GET /settings/users = %d, want 200", actor.u, rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, "<td>user") || strings.Contains(body, "<td>bob") ||
			strings.Contains(body, "スーパー管理者") {
			t.Errorf("%s saw env account row in users list", actor.u)
		}
	}

	// 環境変数アカウントへの削除・パスワード変更は弾かれる。
	for _, action := range []string{"delete", "password"} {
		form := url.Values{"action": {action}, "username": {"user"}, "password": {"hacked"}, "csrf": {"tok"}}
		req := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "user", "pass", form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		srv.handleUsers(rec, req)
		if _, found, _ := srv.store.GetUser(ctx, "user"); !found {
			t.Fatalf("env account leftover row deleted via users management")
		}
		if _, ok, _ := srv.store.VerifyUserPassword(ctx, "user", "hacked"); ok {
			t.Fatalf("env account password changed via users management")
		}
	}

	// promote / demote アクションは廃止済み（400）。
	for _, action := range []string{"promote", "demote"} {
		form := url.Values{"action": {action}, "username": {"alice"}, "csrf": {"tok"}}
		req := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "user", "pass", form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		srv.handleUsers(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("POST action=%s = %d, want 400", action, rec.Code)
		}
	}
}

// ユーザー名利用可否チェック：環境変数アカウント（主ペア＋連番ペア）・既存 DB ユーザー・
// 組み込み予約語・MONASYNC_RESERVED_USERNAMES のいずれも正規化後の一致で弾かれる。
func TestCreateUserCollidingWithEnvUserAndReservedRejected(t *testing.T) {
	srv := multiUserServer(t)
	srv.cfg.ReservedUsernames = []string{"custom-reserved"}
	for _, name := range []string{
		"User", "USER", "Bob", "BOB", "Alice",
		"admin", "ADMIN", "Root", "nanjsync", "NanjSync",
		"custom-reserved", "CUSTOM_RESERVED",
	} {
		form := url.Values{"action": {"create"}, "username": {name}, "password": {"x"}, "csrf": {"tok"}}
		req := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		srv.handleUsers(rec, req)
		if _, found, _ := srv.store.GetUser(context.Background(), name); found {
			t.Errorf("user %q should have been rejected", name)
		}
	}
}

// 起動時警告：連番ペアと DB ユーザーの重なりは警告され、主ペアの残置行は警告対象外。
func TestStartupWarningsEnvAndDBOverlap(t *testing.T) {
	srv := multiUserServer(t)
	ctx := context.Background()
	// 主ペア (user) の残置行は警告しない。
	if err := srv.store.CreateUser(ctx, "user", "old-pw", true); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if warnings := srv.CollectStartupWarnings(ctx); len(warnings) != 0 {
		t.Fatalf("primary env user leftover should not warn, got: %v", warnings)
	}
	// 連番ペア (bob) と正規化後に重なる DB ユーザーは警告する。
	if err := srv.store.CreateUser(ctx, "Bob", "bob-db-pw", false); err != nil {
		t.Fatalf("seed Bob: %v", err)
	}
	warnings := srv.CollectStartupWarnings(ctx)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "bob") {
		t.Fatalf("CollectStartupWarnings = %v, want 1 warning mentioning bob", warnings)
	}
}

// 指摘3: ユーザー削除で cookie jar ファイルと新着チェック状態も
// 消える。同名再作成で前任者の投稿アイデンティティや
// 新着結果を引き継いではならない。
func TestDeleteUserRemovesJarAndFreshState(t *testing.T) {
	srv := multiUserServer(t)
	dir := t.TempDir()
	srv.cfg.PostCookiePath = dir + "/post_cookies.json"
	jarPath := srv.cfg.PostCookiePathFor("alice")
	if err := os.WriteFile(jarPath, []byte(`{"uplift_sid":"secret"}`), 0o600); err != nil {
		t.Fatalf("write jar: %v", err)
	}
	srv.updateFreshStatus("alice", func(st *freshCheckStatus) {
		st.EverRan = true
		st.WithNew = 7
	})

	form := url.Values{"action": {"delete"}, "username": {"alice"}, "csrf": {"tok"}}
	req := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	rec := httptest.NewRecorder()
	srv.handleUsers(rec, req)

	if _, err := os.Stat(jarPath); !os.IsNotExist(err) {
		t.Errorf("jar file still exists after delete (err=%v)", err)
	}
	if st := srv.freshStatusSnapshot("alice"); st.EverRan || st.WithNew != 0 {
		t.Errorf("fresh state survived delete: %+v", st)
	}
	// 削除前に始まったジョブの書き戻し (古い世代) も復活しない。
	srv.updateFreshStatusEpoch("alice", 0, func(st *freshCheckStatus) {
		st.EverRan = true
		st.WithNew = 7
	})
	if st := srv.freshStatusSnapshot("alice"); st.EverRan {
		t.Errorf("stale fresh job resurrected state after delete: %+v", st)
	}

	// 同名再作成しても jar は無いまま (前任者の sid は消えた)。
	if err := srv.store.CreateUser(context.Background(), "alice", "new-pass", false); err != nil {
		t.Fatalf("recreate alice: %v", err)
	}
	if _, err := os.Stat(jarPath); !os.IsNotExist(err) {
		t.Errorf("jar file reappeared for recreated user (err=%v)", err)
	}
	if st := srv.freshStatusSnapshot("alice"); st.EverRan {
		t.Errorf("recreated user inherited fresh state: %+v", st)
	}
}

// 指摘1: 削除時に jar が消せなかった場合、同名再作成はブロック
// される。前任者の投稿アイデンティティを継承させないため。
// 手動で消せば作成できるようになる。残存 jar が通常のファイルであれば
// 掃除して作成を通す。
func TestCreateUserBlockedByLeftoverJar(t *testing.T) {
	srv := multiUserServer(t)
	dir := t.TempDir()
	srv.cfg.PostCookiePath = dir + "/post_cookies.json"

	create := func(name string) {
		t.Helper()
		form := url.Values{"action": {"create"}, "username": {name}, "password": {"K9#mP2$vL7@q"}, "csrf": {"tok"}}
		req := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		srv.handleUsers(httptest.NewRecorder(), req)
	}

	// 消せない残存 jar (中身のあるディレクトリで再現)。
	jarPath := srv.cfg.PostCookiePathFor("carol")
	if err := os.MkdirAll(jarPath, 0o755); err != nil {
		t.Fatalf("mkdir jar dir: %v", err)
	}
	if err := os.WriteFile(jarPath+"/inner", []byte("secret"), 0o600); err != nil {
		t.Fatalf("write inner: %v", err)
	}
	create("carol")
	if _, found, _ := srv.store.GetUser(context.Background(), "carol"); found {
		t.Fatalf("carol created despite undeletable leftover jar")
	}

	// 手動で消せば作成できるようになる。
	if err := os.RemoveAll(jarPath); err != nil {
		t.Fatalf("remove jar dir: %v", err)
	}
	create("carol")
	if _, found, _ := srv.store.GetUser(context.Background(), "carol"); !found {
		t.Fatalf("carol not created after leftover jar removed")
	}

	// 通常の残存ファイルであれば掃除して通す (継承はしない)。
	daveJar := srv.cfg.PostCookiePathFor("dave")
	if err := os.WriteFile(daveJar, []byte(`{"cookies":[{"name":"sid","value":"secret"}]}`), 0o600); err != nil {
		t.Fatalf("write dave jar: %v", err)
	}
	create("dave")
	if _, found, _ := srv.store.GetUser(context.Background(), "dave"); !found {
		t.Fatalf("dave not created with removable leftover jar")
	}
	if _, err := os.Stat(daveJar); !os.IsNotExist(err) {
		t.Errorf("leftover jar survived dave creation (err=%v)", err)
	}
}

// 指摘2: ユーザー削除でキャッシュ済み poster は無効化される。
// 削除後に posterFor が呼ばれても、消えたユーザーのサービスは
// 作られない (残存 jar を読み込んで同名再作成に渡さないため)。
func TestDeleteUserInvalidatesPoster(t *testing.T) {
	srv := multiUserServer(t)
	if err := srv.store.SetUserPostEnabled(context.Background(), "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled(alice): %v", err)
	}
	dir := t.TempDir()
	srv.cfg.PostCookiePath = dir + "/post_cookies.json"
	stub := &stubPoster{}
	srv.poster.byUser = map[string]threadPoster{"alice": stub}
	srv.poster.factory = func(username string) (threadPoster, error) {
		return &stubPoster{}, nil
	}

	form := url.Values{"action": {"delete"}, "username": {"alice"}, "csrf": {"tok"}}
	req := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	srv.handleUsers(httptest.NewRecorder(), req)

	if !stub.invalidated {
		t.Errorf("cached poster not invalidated on user delete")
	}
	if got := srv.posterFor("alice"); got != nil {
		t.Errorf("posterFor(deleted alice) = %v, want nil", got)
	}
	// 有効なユーザーは従来通り作成できる。
	if got := srv.posterFor("bob"); got == nil {
		t.Errorf("posterFor(bob) = nil, want poster")
	}
}

func TestUsersPageEnvHintsByPublicMode(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	const adminHint = "管理者の追加・変更は .env の書き換えと再起動で行うで"
	const upliftHint = "UPLIFT_EMAIL_"

	for _, tc := range []struct {
		name           string
		publicMode     bool
		wantUpliftHint bool
	}{
		{"normal mode shows both", false, true},
		{"public mode hides uplift hint and keeps admin hint", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := New(config.Config{
				User:       "user",
				Password:   "pass",
				DailyLimit: 99,
				PublicMode: tc.publicMode,
				EnvAccounts: []config.EnvAccount{
					{Username: "user", Password: "pass", IsSuperAdmin: true},
				},
			}, st)
			req := usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "user", "pass", nil)
			rec := httptest.NewRecorder()
			srv.handleUsers(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(body, adminHint) {
				t.Errorf("admin hint should stay visible in both modes")
			}
			if got := strings.Contains(body, upliftHint); got != tc.wantUpliftHint {
				t.Errorf("uplift hint present = %v, want %v", got, tc.wantUpliftHint)
			}
		})
	}
}
