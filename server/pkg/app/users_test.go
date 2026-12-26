package app

// WishList 06: 認証 (DB ユーザー + 環境変数フォールバック)・
// ユーザー管理画面の権限・設定分離・投稿分離・新着チェック
// 分離のテストや。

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

// multiUserServer は環境変数ユーザー user/pass (管理者) に加えて
// DB ユーザー alice (通常) と bob (管理者) を持つサーバーや。
func multiUserServer(t *testing.T) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.BootstrapLegacyAdmin(ctx, "user", "pass"); err != nil {
		t.Fatalf("BootstrapLegacyAdmin: %v", err)
	}
	if err := st.CreateUser(ctx, "alice", "alice-pass", false); err != nil {
		t.Fatalf("CreateUser(alice): %v", err)
	}
	if err := st.CreateUser(ctx, "bob", "bob-pass", true); err != nil {
		t.Fatalf("CreateUser(bob): %v", err)
	}
	return New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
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
	cases := []struct {
		username, password string
		wantOK             bool
		wantAdmin          bool
	}{
		{"user", "pass", true, true},         // 環境変数の組 (フォールバック兼・現在のユーザー)
		{"alice", "alice-pass", true, false}, // DB の通常ユーザー
		{"bob", "bob-pass", true, true},      // DB の管理者
		{"alice", "pass", false, false},      // 他人のパスワードはあかん
		{"alice", "wrong", false, false},
		{"nobody", "alice-pass", false, false},
		{"user", "wrong", false, false},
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

// DB 側でパスワードを変えても環境変数の組はフォールバックとして
// 生きとるんや (復旧手段や)。DB から消しても同じや。
func TestEnvFallbackSurvivesDBChanges(t *testing.T) {
	srv := multiUserServer(t)
	ctx := context.Background()
	if err := srv.store.SetUserPassword(ctx, "user", "new-pass"); err != nil {
		t.Fatalf("SetUserPassword(user): %v", err)
	}
	for _, password := range []string{"pass", "new-pass"} {
		req := basicAuthedRequest(http.MethodGet, "/api/sync", "user", password, nil)
		if _, ok := srv.authenticate(httptest.NewRecorder(), req); !ok {
			t.Errorf("authenticate(user, %q) failed, want ok", password)
		}
	}
	// bob が管理者として残っとるから user は消せるんや。
	if err := srv.store.DeleteUser(ctx, "user"); err != nil {
		t.Fatalf("DeleteUser(user): %v", err)
	}
	req := basicAuthedRequest(http.MethodGet, "/api/sync", "user", "pass", nil)
	if _, ok := srv.authenticate(httptest.NewRecorder(), req); !ok {
		t.Errorf("env fallback login after DB delete failed, want ok (recovery)")
	}
	if !isAdminFromContext(req.Context()) {
		t.Errorf("env fallback is not admin, want admin")
	}
}

func TestUsersPageAdminOnly(t *testing.T) {
	srv := multiUserServer(t)

	// 通常ユーザーは 403 や。
	req := usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "alice", "alice-pass", nil)
	rec := httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("alice GET /settings/users = %d, want 403", rec.Code)
	}
	// 未認証は 401 や。
	req = usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "", "", nil)
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous GET /settings/users = %d, want 401", rec.Code)
	}
	// 管理者は一覧が見えるんや。
	req = usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "bob", "bob-pass", nil)
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bob GET /settings/users = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"alice", "bob", "ユーザー管理やで"} {
		if !strings.Contains(body, want) {
			t.Errorf("users page missing %q", want)
		}
	}
	// CSRF cookie が発行されとるはずや。
	var csrf string
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == csrfCookieName {
			csrf = cookie.Value
		}
	}
	if csrf == "" {
		t.Fatalf("no CSRF cookie issued")
	}

	// CSRF トークン無しの POST は 403 や。
	form := url.Values{"action": {"create"}, "username": {"carol"}, "password": {"carol-pass"}}
	req = usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF = %d, want 403", rec.Code)
	}
	if _, found, err := srv.store.GetUser(context.Background(), "carol"); err != nil || found {
		t.Fatalf("carol created without CSRF: found %v, err %v", found, err)
	}

	// トークン付きなら作れるんや。作ったユーザーはすぐログインできるで。
	form.Set("csrf", csrf)
	req = usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST create carol = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	if c := loginSessionCookie(t, srv, "carol", "carol-pass"); c == nil {
		t.Fatalf("carol cannot log in after creation")
	}

	// 通常ユーザーの POST も 403 や (CSRF が合っとってもや)。
	form = url.Values{"action": {"delete"}, "username": {"bob"}, "csrf": {csrf}}
	req = usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "alice", "alice-pass", form)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("alice POST delete bob = %d, want 403", rec.Code)
	}
	if _, found, err := srv.store.GetUser(context.Background(), "bob"); err != nil || !found {
		t.Fatalf("bob deleted by alice: found %v, err %v", found, err)
	}
}

// 設定画面の保存は自分の設定だけを変えるんや。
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

// メニューブラウザはリクエストユーザーの設定を渡すんや。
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

// 投稿サービスはユーザー別や: factory はユーザーごとに呼ばれて
// キャッシュされ、確認トークンは自分のサービスでしか通用せえへん。
func TestPosterSeparatedPerUser(t *testing.T) {
	srv := multiUserServer(t)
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

	// factory が失敗したらそのユーザーの書き込みだけ無効や。
	srv2 := multiUserServer(t)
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
	// factory 無しは全体無効や。
	srv3 := multiUserServer(t)
	if srv3.posterFor("alice") != nil {
		t.Fatalf("posterFor without factory != nil")
	}
}

// 新着チェックのステータスは自分のもんだけ見えるんや。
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

// 決定事項16改訂版: スーパー管理者 (環境変数ユーザー user) は
// 管理者ユーザー bob からは見えへんし、操作もできへんのや。
// 本人からだけ明示して見えるで。
func TestSuperAdminInvisibleFromBelow(t *testing.T) {
	srv := multiUserServer(t)

	// bob の一覧に user の行はあらへん。
	req := usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "bob", "bob-pass", nil)
	rec := httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bob GET = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<td>user") ||
		strings.Contains(rec.Body.String(), "スーパー管理者") {
		t.Errorf("bob can see the super admin row")
	}
	// 本人 (環境変数の組) からは明示して見えるんや。
	req = usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "user", "pass", nil)
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if !strings.Contains(rec.Body.String(), "スーパー管理者やで（環境変数）") {
		t.Errorf("super admin does not see own marked row")
	}

	// bob が URL 直打ち POST で user を操作しても弾かれるんや。
	for _, action := range []string{"delete", "demote", "promote", "password"} {
		form := url.Values{
			"action": {"delete"}, "username": {"user"},
			"password": {"hacked"}, "csrf": {"tok"},
		}
		form.Set("action", action)
		req = usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec = httptest.NewRecorder()
		srv.handleUsers(rec, req)
		user, found, err := srv.store.GetUser(context.Background(), "user")
		if err != nil || !found || !user.IsAdmin {
			t.Fatalf("after bob %s super: user=%+v found=%v err=%v, want admin intact", action, user, found, err)
		}
		if _, ok, _ := srv.store.VerifyUserPassword(context.Background(), "user", "hacked"); ok {
			t.Fatalf("bob %s changed the super admin password", action)
		}
	}
	// 本人でも削除・降格はできへん (環境変数側の管理や)。
	for _, action := range []string{"delete", "demote"} {
		form := url.Values{"action": {action}, "username": {"user"}, "csrf": {"tok"}}
		req = usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "user", "pass", form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec = httptest.NewRecorder()
		srv.handleUsers(rec, req)
		user, found, err := srv.store.GetUser(context.Background(), "user")
		if err != nil || !found || !user.IsAdmin {
			t.Fatalf("after super self-%s: user=%+v found=%v err=%v, want admin intact", action, user, found, err)
		}
	}
	// 本人のパスワード変更は通るんや。
	form := url.Values{"action": {"password"}, "username": {"user"}, "password": {"new-pass"}, "csrf": {"tok"}}
	req = usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "user", "pass", form)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	rec = httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if _, ok, _ := srv.store.VerifyUserPassword(context.Background(), "user", "new-pass"); !ok {
		t.Errorf("super admin own password change did not apply")
	}
}

// 指摘2: 環境変数ユーザーと正規化後にぶつかる名前は作れへん。
func TestCreateUserCollidingWithEnvUserRejected(t *testing.T) {
	srv := multiUserServer(t) // 環境変数ユーザーは user や
	for _, name := range []string{"User", "USER"} {
		form := url.Values{"action": {"create"}, "username": {name}, "password": {"x"}, "csrf": {"tok"}}
		req := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		srv.handleUsers(rec, req)
		if _, found, _ := srv.store.GetUser(context.Background(), name); found {
			t.Errorf("user %q colliding with env user was created", name)
		}
	}
	// DB ユーザー同士の衝突も画面経由で弾かれるんや。
	form := url.Values{"action": {"create"}, "username": {"Alice"}, "password": {"x"}, "csrf": {"tok"}}
	req := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	rec := httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if _, found, _ := srv.store.GetUser(context.Background(), "Alice"); found {
		t.Errorf("user Alice colliding with alice was created")
	}
}

// 指摘3: ユーザー削除で cookie jar ファイルと新着チェック状態も
// 消えるんや。同名再作成で前任者の投稿アイデンティティや
// 新着結果を引き継いだらあかんのやで。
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
	// 削除前に始まったジョブの書き戻し (古い世代) も復活せえへん。
	srv.updateFreshStatusEpoch("alice", 0, func(st *freshCheckStatus) {
		st.EverRan = true
		st.WithNew = 7
	})
	if st := srv.freshStatusSnapshot("alice"); st.EverRan {
		t.Errorf("stale fresh job resurrected state after delete: %+v", st)
	}

	// 同名再作成しても jar は無いままや (前任者の sid は消えた)。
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

// 指摘1: 削除時に jar が消せんかったら、同名再作成はブロック
// されるんや。前任者の投稿アイデンティティを継承させへんためや。
// 手で消せば作れるようになるで。残存 jar がただのファイルやったら
// 掃除して作成を通すんや。
func TestCreateUserBlockedByLeftoverJar(t *testing.T) {
	srv := multiUserServer(t)
	dir := t.TempDir()
	srv.cfg.PostCookiePath = dir + "/post_cookies.json"

	create := func(name string) {
		t.Helper()
		form := url.Values{"action": {"create"}, "username": {name}, "password": {"x"}, "csrf": {"tok"}}
		req := usersAuthedRequest(t, srv, http.MethodPost, "/settings/users", "bob", "bob-pass", form)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		srv.handleUsers(httptest.NewRecorder(), req)
	}

	// 消せへん残存 jar (中身のあるディレクトリで再現や)。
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

	// 手で消せば作れるようになるんや。
	if err := os.RemoveAll(jarPath); err != nil {
		t.Fatalf("remove jar dir: %v", err)
	}
	create("carol")
	if _, found, _ := srv.store.GetUser(context.Background(), "carol"); !found {
		t.Fatalf("carol not created after leftover jar removed")
	}

	// ただの残存ファイルやったら掃除して通すんや (継承はせえへん)。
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

// 指摘2: ユーザー削除でキャッシュ済み poster は無効化されるんや。
// 削除後に posterFor が呼ばれても、消えたユーザーのサービスは
// 作られへん (残存 jar を読み込んで同名再作成に渡さんためや)。
func TestDeleteUserInvalidatesPoster(t *testing.T) {
	srv := multiUserServer(t)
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
	// 生きとるユーザーは従来通り作れるんや。
	if got := srv.posterFor("bob"); got == nil {
		t.Errorf("posterFor(bob) = nil, want poster")
	}
}
