package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/dbopen"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
)

func readPostHistoryIPs(t *testing.T, dbPath, username string) []string {
	t.Helper()
	day := time.Now().In(time.Local).Format(time.DateOnly)
	p := filepath.Join(store.PostDBDir(dbPath), day+".db")
	db, err := dbopen.Open(p, dbopen.Options{DisableWAL: true})
	if err != nil {
		t.Fatalf("open post db %s: %v", p, err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT ip FROM post_history WHERE username = ? ORDER BY id ASC`, username)
	if err != nil {
		t.Fatalf("query post_history.ip: %v", err)
	}
	defer rows.Close()
	var ips []string
	for rows.Next() {
		var ip string
		if err := rows.Scan(&ip); err != nil {
			t.Fatalf("scan ip: %v", err)
		}
		ips = append(ips, ip)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate ip: %v", err)
	}
	return ips
}

func TestDBUserPostingGateLinksAndAdminToggle(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()
	ctx := context.Background()

	// .env サフィックスが仮に設定されていても未解禁 DB ユーザーは一切書き込めない。
	t.Setenv("UPLIFT_SID_ALICE", "ENV_SECRET_SID")
	t.Setenv("DONGURI_ACORN_ALICE", "ENV_SECRET_ACORN")

	const threadURL = "https://egg.5ch.io/test/read.cgi/software/1740123456/"
	const boardURL = "https://egg.5ch.io/software/"
	if _, err := srv.store.AddThread(ctx, "alice", threadURL, "テストスレ", "★", 10); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	srv.dat = stubDatFetcher{result: treeDatResult()}
	srv.subject = stubSubjectFetcher{threads: []dat.SubjectThread{{Key: "1740123456", Title: "テストスレ"}}}

	stub := &stubPoster{
		postResult:    &post.Result{Kind: post.KindSuccess, ThreadURL: threadURL, PostedBody: "ok"},
		confirmResult: &post.Result{Kind: post.KindSuccess, ThreadURL: threadURL, PostedBody: "ok"},
		createResult:  &post.Result{Kind: post.KindSuccess, ThreadURL: threadURL, Subject: "新スレ", PostedBody: "ok"},
	}
	srv.setPosterForTest(stub)

	aliceSess := loginSessionCookie(t, srv, "alice", "alice-pass")
	bobSess := loginSessionCookie(t, srv, "bob", "bob-pass")

	// 1. 未解禁 DB ユーザー: viewer / board の導線が非表示。
	vReq := httptest.NewRequest(http.MethodGet, "http://example.local/thread?url="+url.QueryEscape(threadURL), nil)
	vReq.AddCookie(aliceSess)
	vRec := httptest.NewRecorder()
	h.ServeHTTP(vRec, vReq)
	if vRec.Code != http.StatusOK {
		t.Fatalf("GET /thread = %d, want 200", vRec.Code)
	}
	if strings.Contains(vRec.Body.String(), `/threads/post?url=`) || strings.Contains(vRec.Body.String(), `/threads/new?board=`) {
		t.Errorf("un-unlocked DB user must not see post/newthread links in viewer")
	}

	bReq := httptest.NewRequest(http.MethodGet, "http://example.local/board?boardurl="+url.QueryEscape(boardURL), nil)
	bReq.AddCookie(aliceSess)
	bRec := httptest.NewRecorder()
	h.ServeHTTP(bRec, bReq)
	if bRec.Code != http.StatusOK {
		t.Fatalf("GET /board = %d, want 200", bRec.Code)
	}
	if strings.Contains(bRec.Body.String(), `/threads/new?board=`) {
		t.Errorf("un-unlocked DB user must not see newthread link on board")
	}

	// 2. 全 6 経路の直接アクセスが 403 拒否され、no-store が付く。
	for _, tc := range []struct {
		method string
		target string
		form   url.Values
	}{
		{http.MethodGet, "/threads/post?url=" + url.QueryEscape(threadURL), nil},
		{http.MethodPost, "/threads/post", url.Values{"csrf": {"tok"}, "url": {threadURL}, "message": {"hi"}}},
		{http.MethodPost, "/threads/post/confirm", url.Values{"csrf": {"tok"}, "token": {"abc"}}},
		{http.MethodGet, "/threads/new?board=" + url.QueryEscape(boardURL), nil},
		{http.MethodPost, "/threads/new", url.Values{"csrf": {"tok"}, "board": {boardURL}, "subject": {"s"}, "message": {"hi"}}},
		{http.MethodPost, "/threads/new/confirm", url.Values{"csrf": {"tok"}, "token": {"abc"}}},
	} {
		var body *strings.Reader
		if tc.form != nil {
			body = strings.NewReader(tc.form.Encode())
		} else {
			body = strings.NewReader("")
		}
		req := httptest.NewRequest(tc.method, "http://example.local"+tc.target, body)
		if tc.form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		}
		req.AddCookie(aliceSess)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s = %d, want 403", tc.method, tc.target, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s %s Cache-Control = %q, want no-store", tc.method, tc.target, got)
		}
	}

	// 3. 管理者がユーザー管理画面で解禁すると導線表示＋フォーム表示（既定 OFF・残件数・no-store）。
	enableForm := url.Values{"csrf": {"tok"}, "action": {"post_enable"}, "username": {"alice"}}
	enReq := httptest.NewRequest(http.MethodPost, "http://example.local/settings/users", strings.NewReader(enableForm.Encode()))
	enReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	enReq.AddCookie(bobSess)
	enReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	enRec := httptest.NewRecorder()
	h.ServeHTTP(enRec, enReq)
	if enRec.Code != http.StatusSeeOther {
		t.Fatalf("post_enable = %d, want 303", enRec.Code)
	}

	uGet := httptest.NewRequest(http.MethodGet, "http://example.local/settings/users", nil)
	uGet.AddCookie(bobSess)
	uRec := httptest.NewRecorder()
	h.ServeHTTP(uRec, uGet)
	if !strings.Contains(uRec.Body.String(), "許可中") || !strings.Contains(uRec.Body.String(), "書き込み停止や") {
		t.Errorf("users page missing enabled status/stop button")
	}

	pfReq := httptest.NewRequest(http.MethodGet, "http://example.local/threads/post?url="+url.QueryEscape(threadURL), nil)
	pfReq.AddCookie(aliceSess)
	pfRec := httptest.NewRecorder()
	h.ServeHTTP(pfRec, pfReq)
	if pfRec.Code != http.StatusOK {
		t.Fatalf("unlocked GET /threads/post = %d, want 200", pfRec.Code)
	}
	if pfRec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("GET /threads/post missing Cache-Control: no-store")
	}
	pfBody := pfRec.Body.String()
	for _, want := range []string{
		`今日の書き込み: 0 / 10 件やで（あと 10 件）`,
		`name="uplift_email"`,
		`autocomplete="username"`,
		`name="uplift_password"`,
		`autocomplete="current-password"`,
		`name="uplift_sid"`,
		`name="donguri_email"`,
		`name="donguri_password"`,
		`name="donguri_acorn"`,
	} {
		if !strings.Contains(pfBody, want) {
			t.Errorf("unlocked post form missing %q", want)
		}
	}
	if strings.Contains(pfBody, `name="uplift" value="1" checked`) || strings.Contains(pfBody, `name="donguri" value="1" checked`) {
		t.Errorf("unlocked post form checkboxes must default OFF")
	}

	// 4. 停止すると即時 403 になり、キャッシュ済み poster が破棄される。
	aliceStub := &stubPoster{}
	srv.poster.mu.Lock()
	srv.poster.byUser["alice"] = aliceStub
	srv.poster.mu.Unlock()

	disForm := url.Values{"csrf": {"tok"}, "action": {"post_disable"}, "username": {"alice"}}
	disReq := httptest.NewRequest(http.MethodPost, "http://example.local/settings/users", strings.NewReader(disForm.Encode()))
	disReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	disReq.AddCookie(bobSess)
	disReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	h.ServeHTTP(httptest.NewRecorder(), disReq)
	if !aliceStub.invalidated {
		t.Errorf("post_disable did not invalidate cached poster")
	}
	afterReq := httptest.NewRequest(http.MethodPost, "http://example.local/threads/post/confirm", strings.NewReader("csrf=tok&token=pending-tok"))
	afterReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	afterReq.AddCookie(aliceSess)
	afterReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	afterRec := httptest.NewRecorder()
	h.ServeHTTP(afterRec, afterReq)
	if afterRec.Code != http.StatusForbidden {
		t.Fatalf("confirm after post_disable = %d, want 403", afterRec.Code)
	}
}

func TestUnlockedUserBrowserCredentialsAndNoEcho(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()
	ctx := context.Background()
	if err := srv.store.SetUserPostEnabled(ctx, "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled: %v", err)
	}
	const threadURL = "https://egg.5ch.io/test/read.cgi/software/1740123456/"
	const shitarabaURL = "https://jbbs.shitaraba.net/bbs/read.cgi/computer/12345/1740123456/"
	if _, err := srv.store.AddThread(ctx, "alice", threadURL, "5chスレ", "★", 10); err != nil {
		t.Fatalf("AddThread 5ch: %v", err)
	}
	if _, err := srv.store.AddThread(ctx, "alice", shitarabaURL, "したらばスレ", "★", 10); err != nil {
		t.Fatalf("AddThread jbbs: %v", err)
	}

	stub := &stubPoster{
		postResult: &post.Result{Kind: post.KindSuccess, ThreadURL: threadURL, PostedBody: "本文"},
	}
	srv.setPosterForTest(stub)
	aliceSess := loginSessionCookie(t, srv, "alice", "alice-pass")

	// 1. UPLIFT チェック ON なのに資格情報不足 → 400、再表示 HTML に秘密値を含めない。
	badForm := url.Values{
		"csrf":             {"tok"},
		"url":              {threadURL},
		"message":          {"テスト"},
		"uplift":           {"1"},
		"uplift_email":     {"secret-mail@example.invalid"},
		"donguri_password": {"SUPER_SECRET_PASS"},
	}
	badReq := httptest.NewRequest(http.MethodPost, "http://example.local/threads/post", strings.NewReader(badForm.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badReq.AddCookie(aliceSess)
	badReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("missing uplift cred = %d, want 400", badRec.Code)
	}
	for _, secret := range []string{"secret-mail@example.invalid", "SUPER_SECRET_PASS"} {
		if strings.Contains(badRec.Body.String(), secret) {
			t.Errorf("re-rendered post form leaked %q", secret)
		}
	}

	// 2. チェック OFF なら資格情報が送られても無視する。
	offForm := url.Values{
		"csrf":             {"tok"},
		"url":              {threadURL},
		"message":          {"テスト"},
		"uplift_email":     {"ignored@example.invalid"},
		"uplift_password":  {"ignored-pw"},
		"donguri_acorn":    {"ignored-acorn"},
	}
	offReq := httptest.NewRequest(http.MethodPost, "http://example.local/threads/post", strings.NewReader(offForm.Encode()))
	offReq.RemoteAddr = "203.0.113.5:5555"
	offReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	offReq.AddCookie(aliceSess)
	offReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	offRec := httptest.NewRecorder()
	h.ServeHTTP(offRec, offReq)
	if offRec.Code != http.StatusSeeOther {
		t.Fatalf("checkbox-off post = %d, want 303", offRec.Code)
	}
	if !stub.lastOpts.StrictCredentials || stub.lastOpts.EphemeralUplift != nil || stub.lastOpts.EphemeralDonguri != nil {
		t.Fatalf("unexpected opts when checkboxes OFF: %+v", stub.lastOpts)
	}

	// 3. したらば対象ではブラウザ資格情報欄を出さず、送られても無視する。
	jgReq := httptest.NewRequest(http.MethodGet, "http://example.local/threads/post?url="+url.QueryEscape(shitarabaURL), nil)
	jgReq.AddCookie(aliceSess)
	jgRec := httptest.NewRecorder()
	h.ServeHTTP(jgRec, jgReq)
	if strings.Contains(jgRec.Body.String(), `name="uplift_email"`) || strings.Contains(jgRec.Body.String(), `name="donguri_email"`) {
		t.Errorf("shitaraba post form must hide browser credential inputs")
	}
	jpForm := url.Values{
		"csrf":            {"tok"},
		"url":             {shitarabaURL},
		"message":         {"したらば本文"},
		"uplift":          {"1"},
		"uplift_sid":      {"SHOULD_BE_IGNORED"},
		"donguri":         {"1"},
		"donguri_acorn":   {"SHOULD_BE_IGNORED"},
	}
	stub.postResult = &post.Result{Kind: post.KindSuccess, ThreadURL: shitarabaURL, PostedBody: "したらば本文"}
	jpReq := httptest.NewRequest(http.MethodPost, "http://example.local/threads/post", strings.NewReader(jpForm.Encode()))
	jpReq.RemoteAddr = "203.0.113.6:5555"
	jpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	jpReq.AddCookie(aliceSess)
	jpReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	h.ServeHTTP(httptest.NewRecorder(), jpReq)
	if stub.lastOpts.EphemeralUplift != nil || stub.lastOpts.EphemeralDonguri != nil || !stub.lastOpts.NoUplift || !stub.lastOpts.NoDonguri {
		t.Fatalf("shitaraba must ignore ephemeral creds and set NoUplift/NoDonguri: %+v", stub.lastOpts)
	}

	// 4. sid / acorn に不正な Cookie 文字（; や空白）が含まれる場合は 400 で拒否し、値を再表示 HTML に戻さない。
	for _, tc := range []struct {
		name  string
		field string
		flag  string
		val   string
	}{
		{"bad_sid", "uplift_sid", "uplift", "SECRET_SID; injected=1"},
		{"bad_acorn", "donguri_acorn", "donguri", "SECRET_ACORN bad"},
	} {
		form := url.Values{
			"csrf":    {"tok"},
			"url":     {threadURL},
			"message": {"テスト"},
			tc.flag:   {"1"},
			tc.field:  {tc.val},
		}
		req := httptest.NewRequest(http.MethodPost, "http://example.local/threads/post", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(aliceSess)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", tc.name, rec.Code)
		}
		if strings.Contains(rec.Body.String(), tc.val) {
			t.Errorf("%s: re-rendered form leaked invalid token value", tc.name)
		}
	}
}

func TestDailyPostLimitConcurrencyAndIPLogging(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "monasync.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.CreateUserWithEmail(ctx, "alice", "K9#mP2$vL7@q", "alice@example.invalid"); err != nil {
		t.Fatalf("CreateUserWithEmail: %v", err)
	}
	if err := st.SetUserPostEnabled(ctx, "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled: %v", err)
	}
	srv := New(config.Config{
		User:       "user",
		Password:   "pass",
		DailyLimit: 99,
		DBPath:     dbPath,
		EnvAccounts: []config.EnvAccount{
			{Username: "user", Password: "pass", IsSuperAdmin: true},
		},
	}, st)
	h := srv.handler()

	const threadURL = "https://egg.5ch.io/test/read.cgi/software/1740123456/"
	const boardURL = "https://egg.5ch.io/software/"
	if _, err := st.AddThread(ctx, "alice", threadURL, "テストスレ", "★", 10); err != nil {
		t.Fatalf("AddThread alice: %v", err)
	}
	if _, err := st.AddThread(ctx, "user", threadURL, "テストスレ", "★", 10); err != nil {
		t.Fatalf("AddThread user: %v", err)
	}

	stub := &stubPoster{
		postResult:   &post.Result{Kind: post.KindSuccess, ThreadURL: threadURL, PostedBody: "ok"},
		createResult: &post.Result{Kind: post.KindSuccess, ThreadURL: threadURL, Subject: "新スレ", PostedBody: "ok"},
	}
	srv.setPosterForTest(stub)

	aliceSess := loginSessionCookie(t, srv, "alice", "K9#mP2$vL7@q")
	adminSess := loginSessionCookie(t, srv, "user", "pass")

	// 1. 9 件書き込み（うち最後の 1 件は新規スレ立てで合算を確認）。
	for i := 0; i < 8; i++ {
		form := url.Values{"csrf": {"tok"}, "url": {threadURL}, "message": {fmt.Sprintf("msg-%d", i)}}
		req := httptest.NewRequest(http.MethodPost, "http://example.local/threads/post", strings.NewReader(form.Encode()))
		req.RemoteAddr = "203.0.113.10:1234"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(aliceSess)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("post %d = %d, want 303", i+1, rec.Code)
		}
	}
	ntForm := url.Values{"csrf": {"tok"}, "board": {boardURL}, "subject": {"新スレ"}, "message": {">>1"}}
	ntReq := httptest.NewRequest(http.MethodPost, "http://example.local/threads/new", strings.NewReader(ntForm.Encode()))
	ntReq.RemoteAddr = "[2001:db8:aaaa:bbbb:1111:2222:3333:4444]:5555"
	ntReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ntReq.AddCookie(aliceSess)
	ntReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	ntRec := httptest.NewRecorder()
	h.ServeHTTP(ntRec, ntReq)
	if ntRec.Code != http.StatusSeeOther {
		t.Fatalf("newthread (9th) = %d, want 303", ntRec.Code)
	}

	// 2. 10 件目を同時送信しても 11 件目は絶対に 429 になる。
	var wg sync.WaitGroup
	codes := make([]int, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			form := url.Values{"csrf": {"tok"}, "url": {threadURL}, "message": {fmt.Sprintf("race-%d", idx)}}
			req := httptest.NewRequest(http.MethodPost, "http://example.local/threads/post", strings.NewReader(form.Encode()))
			req.RemoteAddr = "203.0.113.20:1234"
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(aliceSess)
			req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			codes[idx] = rec.Code
		}(i)
	}
	wg.Wait()
	okCount, limitCount := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusSeeOther:
			okCount++
		case http.StatusTooManyRequests:
			limitCount++
		default:
			t.Errorf("unexpected race status: %d", c)
		}
	}
	if okCount != 1 || limitCount != 2 {
		t.Fatalf("race results = %v (ok=%d, 429=%d), want ok=1 429=2", codes, okCount, limitCount)
	}

	// 3. .env 管理者は 10 件上限の対象外で、かつ IP は全書き込みに記録される（提案 A）。
	for i := 0; i < 12; i++ {
		form := url.Values{"csrf": {"tok"}, "url": {threadURL}, "message": {fmt.Sprintf("admin-%d", i)}}
		req := httptest.NewRequest(http.MethodPost, "http://example.local/threads/post", strings.NewReader(form.Encode()))
		req.RemoteAddr = "198.51.100.7:8888"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(adminSess)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("admin post %d = %d, want 303", i+1, rec.Code)
		}
	}

	aliceIPs := readPostHistoryIPs(t, dbPath, "alice")
	if len(aliceIPs) != 10 {
		t.Fatalf("alice post_history count = %d, want 10", len(aliceIPs))
	}
	if aliceIPs[0] != "203.0.113.10" || aliceIPs[8] != "2001:db8:aaaa:bbbb::/64" || aliceIPs[9] != "203.0.113.20" {
		t.Errorf("unexpected alice IPs: %#v", aliceIPs)
	}
	adminIPs := readPostHistoryIPs(t, dbPath, "user")
	if len(adminIPs) != 12 || adminIPs[0] != "198.51.100.7" {
		t.Errorf("unexpected admin IPs: len=%d first=%q", len(adminIPs), adminIPs[0])
	}

	// 4. /history?kind=post には IP アドレスを表示しない。
	histReq := httptest.NewRequest(http.MethodGet, "http://example.local/history?kind=post", nil)
	histReq.AddCookie(aliceSess)
	histRec := httptest.NewRecorder()
	h.ServeHTTP(histRec, histReq)
	if histRec.Code != http.StatusOK {
		t.Fatalf("GET /history?kind=post = %d, want 200", histRec.Code)
	}
	for _, secretIP := range []string{"203.0.113.10", "2001:db8:aaaa:bbbb::/64", "203.0.113.20"} {
		if strings.Contains(histRec.Body.String(), secretIP) {
			t.Errorf("/history?kind=post leaked IP %q", secretIP)
		}
	}

	// 5. 永続 jar ファイルが作成されないことを確認（ephemeral サービス配線）。
	jarPath := filepath.Join(dir, "post_cookies_alice.json")
	if _, err := os.Stat(jarPath); !os.IsNotExist(err) {
		t.Errorf("ephemeral posting must not create %s", jarPath)
	}
}
