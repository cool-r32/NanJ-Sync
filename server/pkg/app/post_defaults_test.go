package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
	"golang.org/x/text/encoding/japanese"
)

type appRoundTripFunc func(*http.Request) (*http.Response, error)

func (f appRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func appSJISResp(t *testing.T, status int, page string) *http.Response {
	t.Helper()
	b, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte(page))
	if err != nil {
		t.Fatalf("sjis encode: %v", err)
	}
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func extractConfirmToken(t *testing.T, htmlBody string) string {
	t.Helper()
	re := regexp.MustCompile(`name="token" value="([^"]+)"`)
	m := re.FindStringSubmatch(htmlBody)
	if len(m) != 2 {
		t.Fatalf("confirm token not found in:\n%s", htmlBody)
	}
	return m[1]
}

func newRealPostDefaultServer(t *testing.T, rt http.RoundTripper) (*Server, *store.Store) {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	cfg := config.Config{User: "admin", Password: "adminpass", DailyLimit: 30}
	srv := New(cfg, st)
	srv.SetPosterFactory(func(string) (*post.Service, error) {
		svc := post.NewEphemeralService()
		svc.Client = &http.Client{Transport: rt}
		return svc, nil
	})
	if err := st.CreateUser(context.Background(), "alice", "alice-pass-123A!", false); err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}
	if err := st.SetUserPostEnabled(context.Background(), "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled alice: %v", err)
	}
	if err := st.CreateUser(context.Background(), "bob", "bob-pass-123A!", false); err != nil {
		t.Fatalf("CreateUser bob: %v", err)
	}
	return srv, st
}

func postFormRequest(t *testing.T, srv *Server, username, password, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	const csrf = "pd-csrf-token"
	form.Set("csrf", csrf)
	req := httptest.NewRequest(http.MethodPost, "http://example.local"+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(loginSessionCookie(t, srv, username, password))
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
	rec := httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	return rec
}

func getAuthedRequest(t *testing.T, srv *Server, username, password, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://example.local"+path, nil)
	req.AddCookie(loginSessionCookie(t, srv, username, password))
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "pd-csrf-token"})
	rec := httptest.NewRecorder()
	srv.handler().ServeHTTP(rec, req)
	return rec
}

func TestPostDefaultsConfirmationFlowAndNoCredentialLeak(t *testing.T) {
	ctx := context.Background()
	step := 0
	confirmFail := false
	rt := appRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		step++
		// 確認中継: 1 回目は確認画面、2 回目は成功またはエラー。
		if step%2 == 1 {
			page := `<html><head><title>■ 書き込み確認 ■</title></head><body>` +
				`<form method="post" action="https://eagle.5ch.io/test/bbs.cgi">` +
				`<input type="hidden" name="FROM" value="確認コテ">` +
				`<input type="hidden" name="mail" value="sage">` +
				`<input type="hidden" name="MESSAGE" value="本文やで">` +
				`<input type="submit" name="submit" value="書き込む">` +
				`</form></body></html>`
			return appSJISResp(t, http.StatusOK, page), nil
		}
		if confirmFail {
			return appSJISResp(t, http.StatusOK, `<html><head><title>ＥＲＲＯＲ！</title></head><body>ERROR: 連投規制</body></html>`), nil
		}
		return appSJISResp(t, http.StatusOK, `<html><head><title>書きこみました</title></head><body>書きこみました。</body></html>`), nil
	})
	srv, st := newRealPostDefaultServer(t, rt)

	threadURL := "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000001/"
	if _, err := st.AddThread(ctx, "alice", threadURL, "確認テストスレ", "★", 10); err != nil {
		t.Fatalf("AddThread: %v", err)
	}

	// 1) 確認画面が出た時点ではまだ DB に保存されない。
	sub := postFormRequest(t, srv, "alice", "alice-pass-123A!", "/threads/post", url.Values{
		"url":              {threadURL},
		"name":             {"確認コテ"},
		"mail":             {"sage"},
		"message":          {"本文やで"},
		"default_action":   {"save_thread"},
		"uplift":           {"1"},
		"uplift_sid":       {"secret-uplift-sid-value"},
		"uplift_email":     {"secret@example.com"},
		"uplift_password":  {"secret-uplift-password"},
		"donguri":          {"1"},
		"donguri_acorn":    {"secret-donguri-acorn-value"},
		"donguri_email":    {"donguri-secret@example.com"},
		"donguri_password": {"secret-donguri-password"},
	})
	if sub.Code != http.StatusOK || !strings.Contains(sub.Body.String(), "/threads/post/confirm") {
		t.Fatalf("expected confirm page, got %d %s", sub.Code, sub.Body.String())
	}
	if res, _ := st.ResolvePostDefaultForThread(ctx, "alice", threadURL); res.HasThreadDefault {
		t.Fatalf("default must NOT be saved before confirmation succeeds: %+v", res)
	}

	// 2) 確認送信が成功したら保存される。
	tok := extractConfirmToken(t, sub.Body.String())
	conf := postFormRequest(t, srv, "alice", "alice-pass-123A!", "/threads/post/confirm", url.Values{"token": {tok}})
	if conf.Code != http.StatusSeeOther {
		t.Fatalf("confirm post status = %d, want 303: %s", conf.Code, conf.Body.String())
	}
	res, err := st.ResolvePostDefaultForThread(ctx, "alice", threadURL)
	if err != nil || !res.HasThreadDefault || res.Name != "確認コテ" || res.Mail != "sage" {
		t.Fatalf("expected saved thread default after confirm success, got %+v err=%v", res, err)
	}

	// 3) .cred-box の資格情報が DB・フォーム・設定画面のどこにも一切混ざっていないこと。
	rawJSON, _, _ := st.GetSetting(ctx, "alice", store.SettingPostDefaults)
	getForm := getAuthedRequest(t, srv, "alice", "alice-pass-123A!", "/threads/post?url="+url.QueryEscape(threadURL))
	getSettings := getAuthedRequest(t, srv, "alice", "alice-pass-123A!", "/settings")
	for _, secret := range []string{
		"secret-uplift-sid-value", "secret@example.com", "secret-uplift-password",
		"secret-donguri-acorn-value", "donguri-secret@example.com", "secret-donguri-password",
	} {
		for label, haystack := range map[string]string{
			"settings JSON": rawJSON,
			"post form":     getForm.Body.String(),
			"settings HTML": getSettings.Body.String(),
		} {
			if strings.Contains(haystack, secret) {
				t.Fatalf("credential %q leaked in %s", secret, label)
			}
		}
	}
	formBody := getForm.Body.String()
	for _, want := range []string{
		`id="f-name" name="name" value="確認コテ"`,
		`id="f-mail" name="mail" value="sage"`,
		"いまはこのスレの既定値が入っとるで",
		`<option value="clear_thread">このスレの既定を消す</option>`,
	} {
		if !strings.Contains(formBody, want) {
			t.Errorf("post form missing %q", want)
		}
	}
	if strings.Contains(formBody, `name="uplift" value="1" checked`) || strings.Contains(formBody, `name="donguri" value="1" checked`) {
		t.Errorf("uplift/donguri checkboxes must remain unchecked by default for unlocked user")
	}

	// 4) 確認送信がエラーで終わった場合は板別デフォルトを保存しない。
	confirmFail = true
	subFail := postFormRequest(t, srv, "alice", "alice-pass-123A!", "/threads/post", url.Values{
		"url":            {threadURL},
		"name":           {"失敗名"},
		"mail":           {"age"},
		"message":        {"本文やで"},
		"default_action": {"save_board"},
	})
	tokFail := extractConfirmToken(t, subFail.Body.String())
	confFail := postFormRequest(t, srv, "alice", "alice-pass-123A!", "/threads/post/confirm", url.Values{"token": {tokFail}})
	if confFail.Code != http.StatusOK {
		t.Fatalf("confirm fail expected 200 result page, got %d", confFail.Code)
	}
	if r, _ := st.ResolvePostDefaultForThread(ctx, "alice", threadURL); r.HasBoardDefault {
		t.Fatalf("failed confirmation must not save board default: %+v", r)
	}
}

func TestPostDefaultsNewThreadConfirmationFlow(t *testing.T) {
	ctx := context.Background()
	step := 0
	const boardURL = "https://eagle.5ch.io/livejupiter/"
	const newURL = "https://eagle.5ch.io/test/read.cgi/livejupiter/1700009999/"
	rt := appRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		step++
		switch step {
		case 1:
			return appSJISResp(t, http.StatusOK, `<html><body><form method="post" action="https://eagle.5ch.io/test/bbs.cgi"><input type="text" name="subject"><input type="text" name="FROM"><input type="text" name="mail"><textarea name="MESSAGE"></textarea><input type="submit" name="submit" value="新規スレッド作成"></form></body></html>`), nil
		case 2:
			return appSJISResp(t, http.StatusOK, `<html><head><title>■ 書き込み確認 ■</title></head><body><form method="post" action="https://eagle.5ch.io/test/bbs.cgi"><input type="hidden" name="subject" value="新スレ"><input type="hidden" name="FROM" value="新スレ主"><input type="hidden" name="mail" value="sage"><input type="hidden" name="MESSAGE" value=">>1"><input type="submit" name="submit" value="書き込む"></form></body></html>`), nil
		default:
			return appSJISResp(t, http.StatusOK, `<html><head><title>書きこみました</title></head><body>書きこみました <a href="/test/read.cgi/livejupiter/1700009999/">スレ</a></body></html>`), nil
		}
	})
	srv, st := newRealPostDefaultServer(t, rt)

	sub := postFormRequest(t, srv, "admin", "adminpass", "/threads/new", url.Values{
		"board":          {boardURL},
		"subject":        {"新スレ"},
		"name":           {"新スレ主"},
		"mail":           {"sage"},
		"message":        {">>1"},
		"default_action": {"save_thread"},
	})
	if sub.Code != http.StatusOK || !strings.Contains(sub.Body.String(), "/threads/new/confirm") {
		t.Fatalf("expected newthread confirm page, got %d %s", sub.Code, sub.Body.String())
	}
	tok := extractConfirmToken(t, sub.Body.String())
	conf := postFormRequest(t, srv, "admin", "adminpass", "/threads/new/confirm", url.Values{"token": {tok}})
	if conf.Code != http.StatusSeeOther {
		t.Fatalf("newthread confirm = %d, want 303", conf.Code)
	}
	got, err := st.ResolvePostDefaultForThread(ctx, "admin", newURL)
	if err != nil || !got.HasThreadDefault || got.Name != "新スレ主" || got.Mail != "sage" {
		t.Fatalf("expected new thread default saved after confirm, got %+v err=%v", got, err)
	}
}

func TestPostDefaultsErrorRedisplayPreservesUserInput(t *testing.T) {
	ctx := context.Background()
	poster := &stubPoster{
		postResult: &post.Result{
			Kind:    post.KindError,
			Message: "規制中や",
		},
	}
	srv, st := newPostingServer(t, poster)
	_ = st.SetBoardPostDefault(ctx, "user", postableThreadURL, "既定板名", "sage", "")
	_ = st.SetThreadPostDefault(ctx, "user", postableThreadURL, "既定スレ名", "sage", "viewer thread")

	// 1) 本文空エラー: 意図的に空欄にした name と age の mail が上書きされない。
	rec1 := postFormRequest(t, srv, "user", "pass", "/threads/post", url.Values{
		"url":            {postableThreadURL},
		"name":           {""},
		"mail":           {"age"},
		"message":        {""},
		"default_action": {"save_thread"},
	})
	b1 := rec1.Body.String()
	for _, want := range []string{
		`id="f-name" name="name" value=""`,
		`id="f-mail" name="mail" value="age"`,
		`<option value="save_thread" selected>`,
	} {
		if !strings.Contains(b1, want) {
			t.Errorf("empty-body redisplay missing %q", want)
		}
	}
	if strings.Contains(b1, "いまはこのスレの既定値が入っとるで") {
		t.Errorf("error redisplay must not show applied-default notice")
	}

	// 2) 掲示板 KindError 再表示でも送信値が維持され、デフォルト値は書き換わらない。
	rec2 := postFormRequest(t, srv, "user", "pass", "/threads/post", url.Values{
		"url":            {postableThreadURL},
		"name":           {"一時名"},
		"mail":           {""},
		"message":        {"本文やで"},
		"default_action": {"save_board"},
	})
	b2 := rec2.Body.String()
	if !strings.Contains(b2, `id="f-name" name="name" value="一時名"`) || !strings.Contains(b2, `id="f-mail" name="mail" value=""`) {
		t.Errorf("KindError redisplay overwrote user input")
	}
	got, _ := st.ResolvePostDefaultForThread(ctx, "user", postableThreadURL)
	if got.Name != "既定スレ名" || got.Mail != "sage" {
		t.Fatalf("KindError must not mutate saved defaults: %+v", got)
	}
}

func TestPostDefaultsSettingsUIIsolationSnapshotAndXSS(t *testing.T) {
	ctx := context.Background()
	rt := appRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return appSJISResp(t, http.StatusOK, `<html><body>書きこみました</body></html>`), nil
	})
	srv, st := newRealPostDefaultServer(t, rt)

	// alice が設定画面から板別事前登録（XSS 文字列入り）。
	save := postFormRequest(t, srv, "alice", "alice-pass-123A!", "/settings/post-defaults/save", url.Values{
		"url":  {"https://eagle.5ch.io/livejupiter/"},
		"name": {`<script>alert(1)</script>"'`},
		"mail": {"sage"},
	})
	if save.Code != http.StatusSeeOther {
		t.Fatalf("settings save status = %d", save.Code)
	}
	sPage := getAuthedRequest(t, srv, "alice", "alice-pass-123A!", "/settings")
	body := sPage.Body.String()
	if strings.Contains(body, `<script>alert(1)</script>`) {
		t.Fatalf("XSS leaked in settings HTML")
	}
	if !strings.Contains(body, `[板] livejupiter (eagle.5ch.io)`) || !strings.Contains(body, `メール: sage`) {
		t.Fatalf("settings page missing saved entry: %s", body)
	}

	// bob の設定画面には見えず、削除もできない。
	bobPage := getAuthedRequest(t, srv, "bob", "bob-pass-123A!", "/settings")
	if strings.Contains(bobPage.Body.String(), "[板] livejupiter (eagle.5ch.io)") || strings.Contains(bobPage.Body.String(), "alert(1)") {
		t.Fatalf("bob saw alice's post default")
	}
	_ = postFormRequest(t, srv, "bob", "bob-pass-123A!", "/settings/post-defaults/delete", url.Values{
		"scope": {"board"},
		"key":   {"5ch:livejupiter"},
	})
	if r, _ := st.ResolvePostDefaultForThread(ctx, "alice", "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000001/"); !r.HasBoardDefault {
		t.Fatalf("bob deleted alice's post default")
	}

	// 不正 URL / 長さ超過バリデーション。
	badURL := postFormRequest(t, srv, "alice", "alice-pass-123A!", "/settings/post-defaults/save", url.Values{
		"url": {"javascript:alert(1)"},
	})
	if loc, _ := url.QueryUnescape(badURL.Header().Get("Location")); !strings.Contains(loc, "板またはスレの URL がおかしいで") {
		t.Fatalf("bad URL redirect = %q", loc)
	}
	tooLong := postFormRequest(t, srv, "alice", "alice-pass-123A!", "/settings/post-defaults/save", url.Values{
		"url":  {"https://eagle.5ch.io/livejupiter/"},
		"name": {strings.Repeat("a", 129)},
	})
	if loc, _ := url.QueryUnescape(tooLong.Header().Get("Location")); !strings.Contains(loc, "名前・メールが長すぎるで（128 文字までにしてや）") {
		t.Fatalf("too long redirect = %q", loc)
	}

	// 同期スナップショット復元後も post_defaults は巻き戻らない。
	_, _ = st.AddThread(ctx, "alice", "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000001/", "スレ1", "★", 5)
	syncReq := syncxml.Request{
		SyncNumber: 1,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000002/", Title: "スレ2", Read: 1, Now: 1, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", syncReq, 30); err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	snaps, err := st.ListSyncSnapshots(ctx, "alice")
	if err != nil || len(snaps) == 0 {
		t.Fatalf("ListSyncSnapshots: len=%d err=%v", len(snaps), err)
	}
	_ = st.SetBoardPostDefault(ctx, "alice", "https://eagle.5ch.io/livejupiter/", "最新名", "sage", "")
	if _, err := st.RestoreSyncSnapshot(ctx, "alice", snaps[0].ID); err != nil {
		t.Fatalf("RestoreSyncSnapshot: %v", err)
	}
	afterSnap, _ := st.ResolvePostDefaultForThread(ctx, "alice", "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000001/")
	if afterSnap.Name != "最新名" {
		t.Fatalf("snapshot restore reverted post defaults: %+v", afterSnap)
	}

	// 退会・ユーザー削除で完全削除される。
	if err := st.DeleteUser(ctx, "alice"); err != nil {
		t.Fatalf("DeleteUser alice: %v", err)
	}
	if _, found, _ := st.GetSetting(ctx, "alice", store.SettingPostDefaults); found {
		t.Fatalf("expected post_defaults deleted with user")
	}
}
