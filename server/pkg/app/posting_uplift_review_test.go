package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/post"
)

// posting_uplift_review_test.go は二周目レビュー用のテスト。
// TestPostSubmitErrorRedisplayKeepsUpliftChoice の補完：
// エラー再表示でチェックなし状態が残る方はそちらで検証している。
// こちらはチェックあり状態も残る必要がある。チェック付きで
// 送信したものをリトライしたら、意図せず opted out に変わってはいけない。

func TestReviewPostSubmitErrorRedisplayKeepsCheckedUpliftChoice(t *testing.T) {
	poster := &stubPoster{
		upliftEnabled: true,
		postResult: &post.Result{
			Kind:      post.KindError,
			ThreadURL: postableThreadURL,
			Message:   "連投規制のため書き込めませんでした。時間をおいてお試しください。",
		},
	}
	srv, _ := newPostingServer(t, poster)

	form := url.Values{"url": {postableThreadURL}, "message": {"本文"}, "uplift": {"1"}}
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if poster.lastOpts.NoUplift {
		t.Error("checked submission should reach the poster with NoUplift = false")
	}
	body := rec.Body.String()
	if !strings.Contains(body, `name="uplift" value="1" checked`) {
		t.Errorf("redisplayed form should keep the box checked: %s", body)
	}
}
