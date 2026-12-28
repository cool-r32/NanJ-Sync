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

// posting_donguri_test.go が検証するのは、書き込みフォームのレスごとの
// どんぐりチェックボックス（WishList 12）：出るのは警備員●設定済みの
// 5ch スレだけで、初期状態はチェックあり、読んだ人の選択が
// そのまま poster に届く仕様。UPLIFT チェックボックス
// （WishList 08）と同型。

func TestPostFormDonguriCheckboxOfferedOnlyWhenConfigured(t *testing.T) {
	// 設定済み：チェックボックスが出て、デフォルトでチェックが入っている。
	poster := &stubPoster{donguriEnabled: true}
	srv, _ := newPostingServer(t, poster)
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodGet, "/threads/post?url="+url.QueryEscape(postableThreadURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `name="donguri"`) || !strings.Contains(body, "どんぐりで書き込む") {
		t.Errorf("configured form should offer the donguri checkbox: %s", body)
	}
	if !strings.Contains(body, `name="donguri" value="1" checked`) {
		t.Errorf("the checkbox should start checked: %s", body)
	}

	// 未設定：チェックボックスは出力されない。従来と同じ。
	poster2 := &stubPoster{}
	srv2, _ := newPostingServer(t, poster2)
	rec = httptest.NewRecorder()
	srv2.handlePost(rec, authedRequest(t, srv2, http.MethodGet, "/threads/post?url="+url.QueryEscape(postableThreadURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `name="donguri"`) {
		t.Errorf("unconfigured form must not offer the donguri checkbox: %s", rec.Body.String())
	}
}

// したらばスレにはチェックボックスは絶対に出ない — どんぐりは 5ch の
// システムのため — 警備員●設定済みでも同じ。
func TestPostFormDonguriCheckboxNotOfferedForShitaraba(t *testing.T) {
	const shitarabaURL = "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"
	poster := &stubPoster{donguriEnabled: true}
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
	if strings.Contains(rec.Body.String(), `name="donguri"`) {
		t.Errorf("shitaraba form must not offer the donguri checkbox: %s", rec.Body.String())
	}
}

func TestPostSubmitDonguriChoiceReachesPoster(t *testing.T) {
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

	// 表示されていてチェックあり：警備員●で書き込みが送信される。
	poster := &stubPoster{postResult: success, donguriEnabled: true}
	submit(t, poster, url.Values{
		"url": {postableThreadURL}, "message": {"テスト"}, "donguri": {"1"},
	})
	if poster.lastOpts.NoDonguri {
		t.Error("checked box: NoDonguri = true, want false")
	}

	// 表示されていてチェックなし（チェックなしのチェックボックスは何も送らないため、
	// フィールド自体が存在しない）：書き込みは opt out になる。
	poster = &stubPoster{postResult: success, donguriEnabled: true}
	submit(t, poster, url.Values{
		"url": {postableThreadURL}, "message": {"テスト"},
	})
	if !poster.lastOpts.NoDonguri {
		t.Error("unchecked box: NoDonguri = false, want true")
	}

	// 一度も表示されていない（警備員●未設定）場合：リクエストが何を運んできても
	// 従来の挙動が適用される。
	poster = &stubPoster{postResult: success}
	submit(t, poster, url.Values{
		"url": {postableThreadURL}, "message": {"テスト"},
	})
	if poster.lastOpts.NoDonguri {
		t.Error("unconfigured: NoDonguri = true, want false (no checkbox was offered)")
	}
}

// エラー再表示でも読んだ人の選択は保持される：チェックなしで
// 送信されたフォームはチェックなしで戻ってくる。そのためリトライも
// 1回目と同じ送り方になる。
func TestPostSubmitErrorRedisplayKeepsDonguriChoice(t *testing.T) {
	poster := &stubPoster{
		donguriEnabled: true,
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
	if !strings.Contains(body, `name="donguri"`) {
		t.Errorf("redisplayed form should still offer the checkbox: %s", body)
	}
	if strings.Contains(body, `name="donguri" value="1" checked`) {
		t.Errorf("redisplayed form should keep the box unchecked: %s", body)
	}
}
