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
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
)

// stubPoster はハンドラテストで post.Service の代役。
// 送信を依頼された内容を記録し、設定された結果を
// 返す。
type stubPoster struct {
	postResult     *post.Result
	postErr        error
	confirmResult  *post.Result
	confirmErr     error
	createResult   *post.Result
	createErr      error
	upliftEnabled  bool
	donguriEnabled bool
	invalidated    bool

	lastThreadURL string
	lastName      string
	lastMail      string
	lastMessage   string
	lastOpts      post.PostOptions
	lastToken     string
	lastBoardURL  string
	lastSubject   string
}

func (s *stubPoster) Post(ctx context.Context, threadURL, name, mail, message string) (*post.Result, error) {
	return s.PostWithOptions(ctx, threadURL, name, mail, message, post.PostOptions{})
}

func (s *stubPoster) PostWithOptions(_ context.Context, threadURL, name, mail, message string, opts post.PostOptions) (*post.Result, error) {
	s.lastThreadURL, s.lastName, s.lastMail, s.lastMessage = threadURL, name, mail, message
	s.lastOpts = opts
	if s.postErr != nil {
		return nil, s.postErr
	}
	return s.postResult, nil
}

func (s *stubPoster) UpliftEnabled() bool { return s.upliftEnabled }

func (s *stubPoster) DonguriEnabled() bool { return s.donguriEnabled }

func (s *stubPoster) Invalidate() { s.invalidated = true }

// setPosterForTest はテスト用に「user」の書き込みサービスを
// 差し替えるヘルパー (WishList 06: poster はユーザー別になった)。
// nil の場合は書き込み無効。
func (s *Server) setPosterForTest(poster threadPoster) {
	if poster == nil {
		s.poster.byUser = nil
		s.poster.factory = nil
		return
	}
	s.poster.byUser = map[string]threadPoster{"user": poster}
	s.poster.factory = func(username string) (threadPoster, error) {
		return poster, nil
	}
}

func (s *stubPoster) Confirm(_ context.Context, token string) (*post.Result, error) {
	s.lastToken = token
	if s.confirmErr != nil {
		return nil, s.confirmErr
	}
	return s.confirmResult, nil
}

func (s *stubPoster) CreateThread(_ context.Context, boardURL, subject, name, mail, message string, opts post.PostOptions) (*post.Result, error) {
	s.lastBoardURL, s.lastSubject = boardURL, subject
	s.lastName, s.lastMail, s.lastMessage = name, mail, message
	s.lastOpts = opts
	if s.createErr != nil {
		return nil, s.createErr
	}
	return s.createResult, nil
}

func newPostingServer(t *testing.T, poster threadPoster) (*Server, *store.Store) {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	srv.setPosterForTest(poster)
	seedPostingThread(t, srv)
	return srv, st
}

// postableThreadURL は 5ch 書き込みフォームのお気に入り（タイムスタンプ
// スレキー）。共有 viewer フィクスチャのキー（"100"）は書き込みフォーム
// チェックより前からあるもので書き込みできないため、書き込みテストは
// 自分用のスレを seed する。
const postableThreadURL = "https://example.com/test/read.cgi/board/1234567890/"

func seedPostingThread(t *testing.T, srv *Server) {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: postableThreadURL, Title: "viewer thread", Read: 2, Now: 2, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
}

func authedRequest(t *testing.T, srv *Server, method, target string, form url.Values) *http.Request {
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
	attachDefaultSession(t, srv, req)
	return req
}

func TestHandlePostFormRenders(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})

	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodGet, "/threads/post?url="+url.QueryEscape(postableThreadURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"書き込み", "viewer thread", `name="message"`, `name="name"`, `name="mail"`, `action="/threads/post"`} {
		if !strings.Contains(body, want) {
			t.Errorf("form page missing %q", want)
		}
	}
}

func TestHandlePostFormGuards(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})

	// 保存済みお気に入りでない → 404（書き込みプロキシは無い）。
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodGet, "/threads/post?url="+url.QueryEscape("https://example.com/test/read.cgi/board/999/"), nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown thread status = %d, want 404", rec.Code)
	}

	// 書き込み無効 → 503 のページ。
	srv.setPosterForTest(nil)
	rec = httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodGet, "/threads/post?url="+url.QueryEscape(postableThreadURL), nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled status = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "書き込みはこのサーバーでは使えんのや") {
		t.Errorf("disabled page should say posting is off: %s", rec.Body.String())
	}

	// 未認証 → 401。
	srv.setPosterForTest(&stubPoster{})
	req := httptest.NewRequest(http.MethodGet, "/threads/post?url="+url.QueryEscape(postableThreadURL), nil)
	rec = httptest.NewRecorder()
	srv.handlePost(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
}

func TestHandlePostSubmitSuccessRedirectsToThread(t *testing.T) {
	poster := &stubPoster{postResult: &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "書き込みました。"}}
	srv, _ := newPostingServer(t, poster)

	form := url.Values{
		"url":     {postableThreadURL},
		"name":    {"名無し"},
		"mail":    {"sage"},
		"message": {"テストです"},
	}
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	if location := rec.Header().Get("Location"); location != "/thread?url="+url.QueryEscape(postableThreadURL) {
		t.Fatalf("Location = %q, want the thread page", location)
	}
	if poster.lastThreadURL != postableThreadURL || poster.lastName != "名無し" || poster.lastMail != "sage" || poster.lastMessage != "テストです" {
		t.Fatalf("poster got %+v, want the submitted values", poster)
	}
}

func TestHandlePostSubmitEmptyMessageStays(t *testing.T) {
	poster := &stubPoster{}
	srv, _ := newPostingServer(t, poster)

	form := url.Values{"url": {postableThreadURL}, "message": {"  "}}
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (form redisplay)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "本文入れてや") {
		t.Errorf("empty message should be called out: %s", rec.Body.String())
	}
	if poster.lastThreadURL != "" {
		t.Error("poster must not be called for an empty message")
	}
}

func TestHandlePostSubmitErrorRedisplaysForm(t *testing.T) {
	poster := &stubPoster{postResult: &post.Result{
		Kind:      post.KindError,
		ThreadURL: postableThreadURL,
		Message:   "連投規制のため書き込めませんでした。時間をおいてお試しください。",
		Detail:    "ＥＲＲＯＲ - 連続投稿はできません。",
	}}
	srv, _ := newPostingServer(t, poster)

	form := url.Values{"url": {postableThreadURL}, "name": {"n"}, "mail": {""}, "message": {"本文そのまま"}}
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"連投規制のため書き込めませんでした", "ＥＲＲＯＲ - 連続投稿はできません", "本文そのまま"} {
		if !strings.Contains(body, want) {
			t.Errorf("error redisplay missing %q", want)
		}
	}
}

func TestHandlePostSubmitTransportErrorRedisplaysForm(t *testing.T) {
	poster := &stubPoster{postErr: errors.New("connection refused")}
	srv, _ := newPostingServer(t, poster)

	form := url.Values{"url": {postableThreadURL}, "message": {"消えたら困る本文"}}
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "投稿送れんかったわ") || !strings.Contains(body, "消えたら困る本文") {
		t.Errorf("transport error should redisplay the form with the text kept: %s", body)
	}
}

func TestHandlePostConfirmationRelayAndConfirm(t *testing.T) {
	poster := &stubPoster{
		postResult: &post.Result{
			Kind:      post.KindConfirmation,
			ThreadURL: postableThreadURL,
			Message:   "5ch の書き込み確認画面が表示されました。",
			Confirmation: &post.Confirmation{
				Token:       "token-abc",
				BodyHTML:    "書き込み確認<br>本文：テストです<br>注意：Cookie を受け入れる設定にしてください。",
				SubmitLabel: "書き込む",
			},
		},
		confirmResult: &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "書き込みました。"},
	}
	srv, _ := newPostingServer(t, poster)

	form := url.Values{"url": {postableThreadURL}, "message": {"テストです"}}
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusOK {
		t.Fatalf("submit status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`action="/threads/post/confirm"`, `value="token-abc"`, "本文：テストです", "注意：Cookie を受け入れる設定にしてください", ">書き込む</button>"} {
		if !strings.Contains(body, want) {
			t.Errorf("relay page missing %q", want)
		}
	}

	confirmForm := url.Values{"token": {"token-abc"}}
	rec = httptest.NewRecorder()
	srv.handlePostConfirm(rec, authedRequest(t, srv, http.MethodPost, "/threads/post/confirm", confirmForm))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm status = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	if location := rec.Header().Get("Location"); location != "/thread?url="+url.QueryEscape(postableThreadURL) {
		t.Fatalf("confirm Location = %q, want the thread page", location)
	}
	if poster.lastToken != "token-abc" {
		t.Fatalf("poster token = %q, want token-abc", poster.lastToken)
	}
}

func TestHandlePostConfirmErrorShowsResultPage(t *testing.T) {
	poster := &stubPoster{confirmResult: &post.Result{
		Kind:    post.KindError,
		Message: "確認画面の有効期限が切れているか、既に送信済みです。",
	}}
	srv, _ := newPostingServer(t, poster)

	rec := httptest.NewRecorder()
	srv.handlePostConfirm(rec, authedRequest(t, srv, http.MethodPost, "/threads/post/confirm", url.Values{"token": {"stale"}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "有効期限が切れている") {
		t.Errorf("expired token should be explained: %s", rec.Body.String())
	}
}

func TestThreadViewShowsPostLinkOnlyWhenEnabled(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})

	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, authedRequest(t, srv, http.MethodGet, "/thread?url="+postableThreadURL, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "/threads/post?url=") {
		t.Error("thread page should link to the compose form when posting is enabled")
	}

	srv.setPosterForTest(nil)
	rec = httptest.NewRecorder()
	srv.handleThreadView(rec, authedRequest(t, srv, http.MethodGet, "/thread?url="+postableThreadURL, nil))
	if strings.Contains(rec.Body.String(), "/threads/post?url=") {
		t.Error("thread page must not link to the compose form when posting is disabled")
	}
}

// URL の形が 5ch の書き込みフォームでも、したらばのフォームでも
// ない板のお気に入り（ここではキーがタイムスタンプでない read.cgi URL）には
// 書き込みリンクが付かない。書き込みエンドポイントは、
// 間違った bbs.cgi/write.cgi ターゲットを導出する代わりに、
// 理由付きで拒否する。
func TestHandlePostUnsupportedBoardForm(t *testing.T) {
	const unsupportedURL = "https://example.com/test/read.cgi/board/100/"
	poster := &stubPoster{}
	srv, _ := newPostingServer(t, poster)

	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "9", URL: unsupportedURL, Title: "unsupported thread", Read: 0, Now: 0, Count: 3},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "9"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed unsupported thread: %v", err)
	}

	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodGet, "/threads/post?url="+url.QueryEscape(unsupportedURL), nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("compose status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "対応しとらんのや") {
		t.Errorf("compose page should name the unsupported form: %s", rec.Body.String())
	}

	form := url.Values{"url": {unsupportedURL}, "message": {"テスト"}}
	rec = httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("submit status = %d, want 400", rec.Code)
	}
	if poster.lastThreadURL != "" {
		t.Error("poster must not be called for an unsupported board form")
	}

	rec = httptest.NewRecorder()
	srv.handleThreadView(rec, authedRequest(t, srv, http.MethodGet, "/thread?url="+url.QueryEscape(unsupportedURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "/threads/post?url=") {
		t.Error("thread page must not offer posting for an unsupported board form")
	}
}

// したらばのお気に入りは 5ch のものと同じく書き込みゲートを通る：
// フォームは描画され、送信すると保存済みのしたらば URL が
// そのまま poster に渡る（書き込みモジュールが write.cgi
// ターゲットをそこから導出する）。
func TestHandlePostShitarabaFormAndSubmit(t *testing.T) {
	const shitarabaURL = "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"
	poster := &stubPoster{postResult: &post.Result{Kind: post.KindSuccess, ThreadURL: shitarabaURL, Message: "書き込みました。"}}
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
		t.Fatalf("compose status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"書き込み", "shitaraba thread", `name="message"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("compose page should contain %q", want)
		}
	}

	form := url.Values{
		"url":     {shitarabaURL},
		"name":    {""},
		"mail":    {"sage"},
		"message": {"したらばへのテスト"},
	}
	rec = httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("submit status = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	if location := rec.Header().Get("Location"); location != "/thread?url="+url.QueryEscape(shitarabaURL) {
		t.Fatalf("Location = %q, want the thread page", location)
	}
	if poster.lastThreadURL != shitarabaURL || poster.lastMessage != "したらばへのテスト" {
		t.Fatalf("poster got url=%q message=%q, want the submitted values", poster.lastThreadURL, poster.lastMessage)
	}
}

func TestHandlePostSuccessRefreshesThread(t *testing.T) {
	// CheckFreshOnOpen が OFF（既定）かつキャッシュが 5 レス、Fetch が 6 レスを返す状態。
	posts6 := append([]dat.Post(nil), sampleDatResult().Thread.Posts...)
	posts6 = append(posts6, dat.Post{Number: 6, Name: "名無しさん", Date: "2026/12/30(水) 15:00:00 ID:newpost1", Body: "自分のレス"})
	res6 := &dat.Result{Thread: &dat.Thread{Title: "viewer thread", Posts: posts6}, Source: dat.SourceDat}

	t.Run("direct submit refreshes count and keeps read position", func(t *testing.T) {
		var fetchCalls int
		poster := &stubPoster{postResult: &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "ok"}}
		srv, st := newPostingServer(t, poster)
		srv.dat = stubDatFetcher{result: res6, cached: sampleDatResult(), fetchCalls: &fetchCalls}

		form := url.Values{"url": {postableThreadURL}, "message": {"自分のレス"}}
		rec := httptest.NewRecorder()
		srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if fetchCalls != 1 {
			t.Fatalf("fetchCalls = %d, want 1", fetchCalls)
		}
		record, found, err := st.GetThread(context.Background(), "user", postableThreadURL)
		if err != nil || !found {
			t.Fatalf("GetThread: found=%v err=%v", found, err)
		}
		if record.Count != 6 || record.Read != 2 {
			t.Errorf("after post: count/read = %d/%d, want 6/2", record.Count, record.Read)
		}
	})

	t.Run("confirm submit refreshes count", func(t *testing.T) {
		var fetchCalls int
		poster := &stubPoster{confirmResult: &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "ok"}}
		srv, st := newPostingServer(t, poster)
		srv.dat = stubDatFetcher{result: res6, cached: sampleDatResult(), fetchCalls: &fetchCalls}

		rec := httptest.NewRecorder()
		srv.handlePostConfirm(rec, authedRequest(t, srv, http.MethodPost, "/threads/post/confirm", url.Values{"token": {"tok"}}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if fetchCalls != 1 {
			t.Fatalf("fetchCalls = %d, want 1", fetchCalls)
		}
		record, _, _ := st.GetThread(context.Background(), "user", postableThreadURL)
		if record.Count != 6 || record.Read != 2 {
			t.Errorf("after confirm post: count/read = %d/%d, want 6/2", record.Count, record.Read)
		}
	})

	t.Run("refresh failure does not break redirect", func(t *testing.T) {
		var fetchCalls int
		poster := &stubPoster{postResult: &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "ok"}}
		srv, _ := newPostingServer(t, poster)
		srv.dat = stubDatFetcher{err: errors.New("network down"), fetchCalls: &fetchCalls}

		form := url.Values{"url": {postableThreadURL}, "message": {"自分のレス"}}
		rec := httptest.NewRecorder()
		srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303 even when refresh fails", rec.Code)
		}
		if fetchCalls != 1 {
			t.Fatalf("fetchCalls = %d, want 1", fetchCalls)
		}
	})
}
