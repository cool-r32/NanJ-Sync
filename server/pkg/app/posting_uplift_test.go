package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/syncxml"
)

// posting_uplift_test.go が見とるのは、書き込みフォームのレスごとの
// UPLIFT チェックボックスや（WishList 08）：出るのは会員設定済みの
// 5ch スレだけ、初期状態はチェックありで、読んだ人の選択が
// そのまま poster に届く、ちゅうやつやで。

func TestPostFormUpliftCheckboxOfferedOnlyWhenConfigured(t *testing.T) {
	// 設定済みや：チェックボックスが出るし、デフォルトでチェック入っとるで。
	poster := &stubPoster{upliftEnabled: true}
	srv, _ := newPostingServer(t, poster)
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodGet, "/threads/post?url="+url.QueryEscape(postableThreadURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `name="uplift"`) || !strings.Contains(body, "UPLIFT で書き込む") {
		t.Errorf("configured form should offer the UPLIFT checkbox: %s", body)
	}
	if !strings.Contains(body, `name="uplift" value="1" checked`) {
		t.Errorf("the checkbox should start checked: %s", body)
	}

	// 未設定や：チェックボックスの痕跡はあらへん。前と一緒や。
	poster2 := &stubPoster{}
	srv2, _ := newPostingServer(t, poster2)
	rec = httptest.NewRecorder()
	srv2.handlePost(rec, authedRequest(t, srv2, http.MethodGet, "/threads/post?url="+url.QueryEscape(postableThreadURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `name="uplift"`) {
		t.Errorf("unconfigured form must not offer the UPLIFT checkbox: %s", rec.Body.String())
	}
}

// したらばスレにはチェックボックスは絶対に出えへん — UPLIFT は 5ch の
// 会員やからな — 会員設定済みでも一緒やで。
func TestPostFormUpliftCheckboxNotOfferedForShitaraba(t *testing.T) {
	const shitarabaURL = "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"
	poster := &stubPoster{upliftEnabled: true}
	srv, _ := newPostingServer(t, poster)

	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "9", URL: shitarabaURL, Title: "shitaraba thread", Read: 0, Now: 0, Count: 3},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "9"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed shitaraba thread: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodGet, "/threads/post?url="+url.QueryEscape(shitarabaURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `name="uplift"`) {
		t.Errorf("shitaraba form must not offer the UPLIFT checkbox: %s", rec.Body.String())
	}
}

func TestPostSubmitUpliftChoiceReachesPoster(t *testing.T) {
	success := &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "書き込みました。"}

	submit := func(t *testing.T, poster *stubPoster, form url.Values) {
		t.Helper()
		srv, _ := newPostingServer(t, poster)
		rec := httptest.NewRecorder()
		srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303: %s", rec.Code, rec.Body.String())
		}
	}

	// 出とってチェックありや：セッション付きで書き込みが出ていくで。
	poster := &stubPoster{postResult: success, upliftEnabled: true}
	submit(t, poster, url.Values{
		"url": {postableThreadURL}, "message": {"テスト"}, "uplift": {"1"},
	})
	if poster.lastOpts.NoUplift {
		t.Error("checked box: NoUplift = true, want false")
	}

	// 出とるけどチェックなしや（チェックなしのチェックボックスは何も送らんから、
	// フィールド自体がおらんのや）：書き込みは opt out になるで。
	poster = &stubPoster{postResult: success, upliftEnabled: true}
	submit(t, poster, url.Values{
		"url": {postableThreadURL}, "message": {"テスト"},
	})
	if !poster.lastOpts.NoUplift {
		t.Error("unchecked box: NoUplift = false, want true")
	}

	// 一回も出とらん（会員未設定）やつは：リクエストが何を運んできても
	// 昔ながらの挙動が適用されるんや。
	poster = &stubPoster{postResult: success}
	submit(t, poster, url.Values{
		"url": {postableThreadURL}, "message": {"テスト"},
	})
	if poster.lastOpts.NoUplift {
		t.Error("unconfigured: NoUplift = true, want false (no checkbox was offered)")
	}
}

// エラー再表示でも読んだ人の選択は保持されるで：チェックなしで
// 出ていったフォームはチェックなしで戻ってくる。せやからリトライも
// 1回目と同じ送り方になるんや。
func TestPostSubmitErrorRedisplayKeepsUpliftChoice(t *testing.T) {
	poster := &stubPoster{
		upliftEnabled: true,
		postResult: &post.Result{
			Kind:      post.KindError,
			ThreadURL: postableThreadURL,
			Message:   "連投規制のため書き込めませんでした。時間をおいてお試しください。",
		},
	}
	srv, _ := newPostingServer(t, poster)

	form := url.Values{"url": {postableThreadURL}, "message": {"本文"}}
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `name="uplift"`) {
		t.Errorf("redisplayed form should still offer the checkbox: %s", body)
	}
	if strings.Contains(body, `name="uplift" value="1" checked`) {
		t.Errorf("redisplayed form should keep the box unchecked: %s", body)
	}
}
