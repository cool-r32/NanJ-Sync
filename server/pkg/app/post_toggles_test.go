package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
)

func newMultiEnvToggleServer(t *testing.T, posters map[string]*stubPoster) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	cfg := config.Config{
		User:       "super",
		Password:   "super-pass",
		DailyLimit: 99,
		EnvAccounts: []config.EnvAccount{
			{Username: "super", Password: "super-pass", IsSuperAdmin: true},
			{Username: "admin2", Password: "admin2-pass", IsSuperAdmin: false},
		},
	}
	srv := New(cfg, st)
	srv.poster.factory = func(username string) (threadPoster, error) {
		if p, ok := posters[username]; ok {
			return p, nil
		}
		return &stubPoster{}, nil
	}
	for _, u := range []string{"super", "admin2"} {
		req := syncxml.Request{
			SyncNumber: 0,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: postableThreadURL, Title: "postable thread", Read: 0, Now: 0, Count: 5},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
		}
		if _, _, err := st.ReplaceSnapshot(context.Background(), u, req, 99); err != nil {
			t.Fatalf("seed thread for %s: %v", u, err)
		}
	}
	return srv
}

func assertToggleState(t *testing.T, body string, wantUplift, wantDonguri bool, label string) {
	t.Helper()
	gotUplift := strings.Contains(body, `name="uplift" value="1" checked`)
	gotDonguri := strings.Contains(body, `name="donguri" value="1" checked`)
	if gotUplift != wantUplift || gotDonguri != wantDonguri {
		t.Errorf("%s: uplift=%v donguri=%v, want uplift=%v donguri=%v", label, gotUplift, gotDonguri, wantUplift, wantDonguri)
	}
}

func TestPostTogglesDefaultOffAcrossAllUserTypes(t *testing.T) {
	posters := map[string]*stubPoster{
		"super":  {upliftEnabled: true, donguriEnabled: true},
		"admin2": {upliftEnabled: true, donguriEnabled: true},
		"alice":  {upliftEnabled: false, donguriEnabled: false},
	}
	srv := newMultiEnvToggleServer(t, posters)
	ctx := context.Background()
	if err := srv.store.CreateUser(ctx, "alice", "PassWord!1234", false); err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}
	if err := srv.store.SetUserPostEnabled(ctx, "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled alice: %v", err)
	}
	seedReq := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: postableThreadURL, Title: "alice thread", Read: 0, Now: 0, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "alice", seedReq, 99); err != nil {
		t.Fatalf("seed alice thread: %v", err)
	}

	for _, user := range []string{"super", "admin2", "alice"} {
		for _, target := range []string{
			"/threads/post?url=" + url.QueryEscape(postableThreadURL),
			"/threads/new?board=" + url.QueryEscape(newThreadBoardURL),
		} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			attachSessionFor(t, srv, req, user)
			rec := httptest.NewRecorder()
			if strings.HasPrefix(target, "/threads/post") {
				srv.handlePost(rec, req)
			} else {
				srv.handleNewThread(rec, req)
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("%s %s: status = %d: %s", user, target, rec.Code, rec.Body.String())
			}
			assertToggleState(t, rec.Body.String(), false, false, user+" "+target)
		}
	}
}

func TestPostTogglesSharedAcrossFormsAndPerUserIsolated(t *testing.T) {
	superPoster := &stubPoster{
		upliftEnabled:  true,
		donguriEnabled: true,
		postResult:     &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "ok"},
		createResult:   &post.Result{Kind: post.KindSuccess, ThreadURL: newThreadURL, Message: "ok"},
	}
	admin2Poster := &stubPoster{
		upliftEnabled:  true,
		donguriEnabled: true,
		postResult:     &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "ok"},
	}
	srv := newMultiEnvToggleServer(t, map[string]*stubPoster{"super": superPoster, "admin2": admin2Poster})

	getForm := func(user, path string, handler http.HandlerFunc) string {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		attachSessionFor(t, srv, req, user)
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s (%s): status = %d", path, user, rec.Code)
		}
		return rec.Body.String()
	}
	postForm := func(user, path string, values url.Values, handler http.HandlerFunc) {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		attachSessionFor(t, srv, req, user)
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST %s (%s): status = %d body=%s", path, user, rec.Code, rec.Body.String())
		}
	}

	// super が返信フォームで UPLIFT=ON, どんぐり=OFF 送信 -> 両フォームで共有され、admin2 には影響しない。
	postForm("super", "/threads/post", url.Values{
		"url": {postableThreadURL}, "message": {"test"}, "uplift": {"1"},
	}, srv.handlePost)
	assertToggleState(t, getForm("super", "/threads/post?url="+url.QueryEscape(postableThreadURL), srv.handlePost), true, false, "super reply after uplift=1")
	assertToggleState(t, getForm("super", "/threads/new?board="+url.QueryEscape(newThreadBoardURL), srv.handleNewThread), true, false, "super newthread after uplift=1")
	assertToggleState(t, getForm("admin2", "/threads/post?url="+url.QueryEscape(postableThreadURL), srv.handlePost), false, false, "admin2 isolated")

	// super が新規スレ立てで UPLIFT=OFF, どんぐり=ON 送信 -> 両フォームで反転復元。
	postForm("super", "/threads/new", url.Values{
		"board": {newThreadBoardURL}, "subject": {"sub"}, "message": {"body"}, "donguri": {"1"},
	}, srv.handleNewThread)
	assertToggleState(t, getForm("super", "/threads/post?url="+url.QueryEscape(postableThreadURL), srv.handlePost), false, true, "super reply after newthread donguri=1")
	assertToggleState(t, getForm("super", "/threads/new?board="+url.QueryEscape(newThreadBoardURL), srv.handleNewThread), false, true, "super newthread after donguri=1")
}

func TestPostTogglesUpdateTimingAndErrorRedisplay(t *testing.T) {
	ctx := context.Background()
	poster := &stubPoster{upliftEnabled: true, donguriEnabled: true}
	srv, st := newPostingServer(t, poster)

	// 1. 本文空の入力検証エラー: 記憶は更新しないが、再表示は送信値を維持する。
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
		"url": {postableThreadURL}, "message": {""}, "uplift": {"1"},
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("empty message status = %d", rec.Code)
	}
	assertToggleState(t, rec.Body.String(), true, false, "reply empty message redisplay")
	if got, _ := st.PostUseUplift(ctx, "user"); got {
		t.Errorf("empty message must not persist PostUseUplift")
	}

	// 2. 新規スレタイトル空 / default_action 過長エラー: 記憶は更新しないが再表示は維持。
	rec = httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodPost, "/threads/new", url.Values{
		"board": {newThreadBoardURL}, "subject": {""}, "message": {"body"}, "donguri": {"1"},
	}))
	assertToggleState(t, rec.Body.String(), false, true, "newthread empty subject redisplay")
	if got, _ := st.PostUseDonguri(ctx, "user"); got {
		t.Errorf("empty subject must not persist PostUseDonguri")
	}

	rec = httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
		"url": {postableThreadURL}, "message": {"body"}, "name": {strings.Repeat("あ", 129)},
		"default_action": {"save_thread"}, "uplift": {"1"},
	}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("overlong name status = %d, want 400", rec.Code)
	}
	assertToggleState(t, rec.Body.String(), true, false, "default_action error redisplay")
	if got, _ := st.PostUseUplift(ctx, "user"); got {
		t.Errorf("default_action validation error must not persist PostUseUplift")
	}

	// 3. 掲示板エラー (KindError): 送信実行済みなので記憶更新し、再表示も送信値を維持。
	poster.postResult = &post.Result{Kind: post.KindError, ThreadURL: postableThreadURL, Message: "規制"}
	rec = httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
		"url": {postableThreadURL}, "message": {"body"}, "uplift": {"1"},
	}))
	assertToggleState(t, rec.Body.String(), true, false, "KindError redisplay")
	if gotU, _ := st.PostUseUplift(ctx, "user"); !gotU {
		t.Errorf("KindError should persist PostUseUplift=true")
	}
	if gotD, _ := st.PostUseDonguri(ctx, "user"); gotD {
		t.Errorf("KindError should persist PostUseDonguri=false")
	}

	// 4. 通信エラー: 送信実行済みなので記憶更新（UPLIFT OFF, どんぐり ON に反転）。
	poster.postResult = nil
	poster.postErr = errors.New("network timeout")
	rec = httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
		"url": {postableThreadURL}, "message": {"body"}, "donguri": {"1"},
	}))
	assertToggleState(t, rec.Body.String(), false, true, "transport error redisplay")
	if gotU, _ := st.PostUseUplift(ctx, "user"); gotU {
		t.Errorf("transport error should persist PostUseUplift=false")
	}
	if gotD, _ := st.PostUseDonguri(ctx, "user"); !gotD {
		t.Errorf("transport error should persist PostUseDonguri=true")
	}

	// 5. 確認画面 (KindConfirmation): 送信実行済みなので記憶更新し、確認画面でも再送信できる。
	poster.postErr = nil
	poster.postResult = &post.Result{
		Kind:         post.KindConfirmation,
		ThreadURL:    postableThreadURL,
		Message:      "確認",
		Confirmation: &post.Confirmation{Token: "tok1", BodyHTML: "<p>confirm</p>", SubmitLabel: "送るで"},
	}
	rec = httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
		"url": {postableThreadURL}, "message": {"body"}, "uplift": {"1"}, "donguri": {"1"},
	}))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `name="token"`) {
		t.Fatalf("confirmation page unexpected: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotU, _ := st.PostUseUplift(ctx, "user"); !gotU {
		t.Errorf("KindConfirmation should persist PostUseUplift=true")
	}
	if gotD, _ := st.PostUseDonguri(ctx, "user"); !gotD {
		t.Errorf("KindConfirmation should persist PostUseDonguri=true")
	}
	if poster.lastOpts.NoUplift || poster.lastOpts.NoDonguri {
		t.Errorf("KindConfirmation opts = %+v, want both false", poster.lastOpts)
	}
	poster.confirmResult = &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "ok"}
	crec := httptest.NewRecorder()
	srv.handlePostConfirm(crec, authedRequest(t, srv, http.MethodPost, "/threads/post/confirm", url.Values{"token": {"tok1"}}))
	if crec.Code != http.StatusSeeOther {
		t.Fatalf("confirm status = %d, want 303", crec.Code)
	}
	if gotU, _ := st.PostUseUplift(ctx, "user"); !gotU {
		t.Errorf("after confirm PostUseUplift should remain true")
	}
	if gotD, _ := st.PostUseDonguri(ctx, "user"); !gotD {
		t.Errorf("after confirm PostUseDonguri should remain true")
	}

	// 6. 新規スレ立ての掲示板エラー (KindError): 送信実行済みなので記憶更新し、再表示も送信値を維持。
	poster.createResult = &post.Result{Kind: post.KindError, ThreadURL: newThreadBoardURL, Message: "規制"}
	rec = httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodPost, "/threads/new", url.Values{
		"board": {newThreadBoardURL}, "subject": {"sub"}, "message": {"body"}, "uplift": {"1"},
	}))
	assertToggleState(t, rec.Body.String(), true, false, "newthread KindError redisplay")
	if gotU, _ := st.PostUseUplift(ctx, "user"); !gotU {
		t.Errorf("newthread KindError should persist PostUseUplift=true")
	}
	if gotD, _ := st.PostUseDonguri(ctx, "user"); gotD {
		t.Errorf("newthread KindError should persist PostUseDonguri=false")
	}
}

func TestPostTogglesPreservedWhenCheckboxNotOffered(t *testing.T) {
	const shitarabaURL = "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"
	ctx := context.Background()
	poster := &stubPoster{
		upliftEnabled:  true,
		donguriEnabled: true,
		postResult:     &post.Result{Kind: post.KindSuccess, ThreadURL: shitarabaURL, Message: "ok"},
	}
	srv, st := newPostingServer(t, poster)

	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "9", URL: shitarabaURL, Title: "shitaraba", Read: 0, Now: 0, Count: 3},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "9"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "user", req, 99); err != nil {
		t.Fatalf("seed shitaraba: %v", err)
	}
	// 事前状態: UPLIFT=ON, どんぐり=OFF
	if err := st.SetPostUseUplift(ctx, "user", true); err != nil {
		t.Fatalf("SetPostUseUplift: %v", err)
	}
	if err := st.SetPostUseDonguri(ctx, "user", false); err != nil {
		t.Fatalf("SetPostUseDonguri: %v", err)
	}

	// したらば送信（両方未提示; resolvePostOptions は true を返す）で記憶値が汚染されない。
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
		"url": {shitarabaURL}, "message": {"jbbs body"},
	}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("shitaraba post status = %d, want 303", rec.Code)
	}
	if gotU, _ := st.PostUseUplift(ctx, "user"); !gotU {
		t.Errorf("shitaraba post altered PostUseUplift to false")
	}
	if gotD, _ := st.PostUseDonguri(ctx, "user"); gotD {
		t.Errorf("shitaraba post polluted PostUseDonguri with true")
	}

	// 片方のみ設定 (UPLIFT=true, どんぐり=false): UPLIFT OFF で送信してもどんぐりは保持。
	poster.upliftEnabled = true
	poster.donguriEnabled = false
	poster.postResult = &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "ok"}
	if err := st.SetPostUseDonguri(ctx, "user", true); err != nil {
		t.Fatalf("SetPostUseDonguri(true): %v", err)
	}
	rec = httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
		"url": {postableThreadURL}, "message": {"body"},
	}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("partial post status = %d, want 303", rec.Code)
	}
	if gotU, _ := st.PostUseUplift(ctx, "user"); gotU {
		t.Errorf("offered UPLIFT unchecked should save false")
	}
	if gotD, _ := st.PostUseDonguri(ctx, "user"); !gotD {
		t.Errorf("unoffered donguri should stay preserved as true")
	}

	// 両方未設定で送信しても UPLIFT / どんぐりとも変更されない。
	if err := st.SetPostUseUplift(ctx, "user", true); err != nil {
		t.Fatalf("SetPostUseUplift(true): %v", err)
	}
	poster.upliftEnabled = false
	poster.donguriEnabled = false
	rec = httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
		"url": {postableThreadURL}, "message": {"body"},
	}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("unconfigured post status = %d, want 303", rec.Code)
	}
	if gotU, _ := st.PostUseUplift(ctx, "user"); !gotU {
		t.Errorf("unconfigured post altered PostUseUplift")
	}
	if gotD, _ := st.PostUseDonguri(ctx, "user"); !gotD {
		t.Errorf("unconfigured post altered PostUseDonguri")
	}

	// 再設定後に 5ch フォームを開くと記憶値が復元される。
	poster.upliftEnabled = true
	poster.donguriEnabled = true
	grec := httptest.NewRecorder()
	srv.handlePost(grec, authedRequest(t, srv, http.MethodGet, "/threads/post?url="+url.QueryEscape(postableThreadURL), nil))
	assertToggleState(t, grec.Body.String(), true, true, "re-enabled 5ch form restores both")
}

func TestPostTogglesIgnoredForUnlockedDBUserBrowserCredentials(t *testing.T) {
	ctx := context.Background()
	poster := &stubPoster{
		postResult: &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "ok"},
	}
	srv := newMultiEnvToggleServer(t, map[string]*stubPoster{"alice": poster})
	if err := srv.store.CreateUser(ctx, "alice", "PassWord!1234", false); err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}
	if err := srv.store.SetUserPostEnabled(ctx, "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled alice: %v", err)
	}
	seedReq := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: postableThreadURL, Title: "alice thread", Read: 0, Now: 0, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "alice", seedReq, 99); err != nil {
		t.Fatalf("seed alice thread: %v", err)
	}

	form := url.Values{
		"url":              {postableThreadURL},
		"message":          {"hello"},
		"uplift":           {"1"},
		"uplift_sid":       {"SECRET_SID_VALUE"},
		"donguri":          {"1"},
		"donguri_acorn":    {"SECRET_ACORN_VALUE"},
		"uplift_password":  {"SECRET_UPLIFT_PW"},
		"donguri_password": {"SECRET_DONGURI_PW"},
	}
	req := httptest.NewRequest(http.MethodPost, "/threads/post", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachSessionFor(t, srv, req, "alice")
	rec := httptest.NewRecorder()
	srv.handlePost(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("unlocked post status = %d: %s", rec.Code, rec.Body.String())
	}

	if _, found, err := srv.store.GetSetting(ctx, "alice", store.SettingPostUseUplift); err != nil || found {
		t.Errorf("unlocked user must not write post_use_uplift: found=%v err=%v", found, err)
	}
	if _, found, err := srv.store.GetSetting(ctx, "alice", store.SettingPostUseDonguri); err != nil || found {
		t.Errorf("unlocked user must not write post_use_donguri: found=%v err=%v", found, err)
	}
	// settings に事前値が入っていても一般 DB ユーザーの GET はバイパスして OFF にする。
	if err := srv.store.SetPostUseUplift(ctx, "alice", true); err != nil {
		t.Fatalf("seed alice uplift setting: %v", err)
	}
	if err := srv.store.SetPostUseDonguri(ctx, "alice", true); err != nil {
		t.Fatalf("seed alice donguri setting: %v", err)
	}

	greq := httptest.NewRequest(http.MethodGet, "/threads/post?url="+url.QueryEscape(postableThreadURL), nil)
	attachSessionFor(t, srv, greq, "alice")
	grec := httptest.NewRecorder()
	srv.handlePost(grec, greq)
	assertToggleState(t, grec.Body.String(), false, false, "unlocked user remains default off even if setting exists")
	for _, secret := range []string{"SECRET_SID_VALUE", "SECRET_ACORN_VALUE", "SECRET_UPLIFT_PW", "SECRET_DONGURI_PW"} {
		if strings.Contains(grec.Body.String(), secret) {
			t.Errorf("GET form leaked secret %q", secret)
		}
	}
}
