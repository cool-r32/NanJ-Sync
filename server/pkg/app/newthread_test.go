package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/post"
)

const newThreadBoardURL = "https://example.com/board/"
const newThreadURL = "https://example.com/test/read.cgi/board/1797517900/"

func TestHandleNewThreadFormRenders(t *testing.T) {
	poster := &stubPoster{upliftEnabled: true, donguriEnabled: true}
	srv, _ := newPostingServer(t, poster)

	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodGet, "/threads/new?board="+url.QueryEscape(newThreadBoardURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`name="subject"`, `name="name"`, `name="mail"`, `name="message"`,
		`name="uplift" value="1"`, `name="donguri" value="1"`,
		`action="/threads/new"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("form missing %q", want)
		}
	}
	for _, banned := range []string{
		`name="uplift" value="1" checked`, `name="donguri" value="1" checked`,
	} {
		if strings.Contains(body, banned) {
			t.Errorf("form should start unchecked by default, found %q", banned)
		}
	}
	if !strings.Contains(body, `href="/board?boardurl=`+url.QueryEscape(newThreadBoardURL)+`"`) {
		t.Errorf("form missing the back link to the board")
	}
}

func TestHandleNewThreadFormHidesCheckboxesWhenNotOffered(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})

	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodGet, "/threads/new?board="+url.QueryEscape(newThreadBoardURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `name="uplift"`) || strings.Contains(body, `name="donguri"`) {
		t.Errorf("form shows UPLIFT/donguri checkboxes when neither is offered")
	}
}

func TestHandleNewThreadSubmitValidation(t *testing.T) {
	poster := &stubPoster{}
	srv, _ := newPostingServer(t, poster)

	// タイトル無し
	form := url.Values{"board": {newThreadBoardURL}, "subject": {""}, "message": {"hello"}}
	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodPost, "/threads/new", form))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "タイトル入れてや") {
		t.Fatalf("empty subject: status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if poster.lastBoardURL != "" {
		t.Errorf("empty subject: CreateThread was called")
	}

	// 本文無し
	form = url.Values{"board": {newThreadBoardURL}, "subject": {"タイトル"}, "message": {""}}
	rec = httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodPost, "/threads/new", form))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "本文入れてや") {
		t.Fatalf("empty message: status = %d, body = %q", rec.Code, rec.Body.String())
	}
}

func TestHandleNewThreadSubmitSuccess(t *testing.T) {
	poster := &stubPoster{
		upliftEnabled: true, donguriEnabled: true,
		createResult: &post.Result{Kind: post.KindSuccess, ThreadURL: newThreadURL, Message: "スレ立てたで！", PostedBody: ">>1 です"},
	}
	srv, st := newPostingServer(t, poster)

	form := url.Values{
		"board": {newThreadBoardURL}, "subject": {"タイトル"}, "name": {"名無し"}, "mail": {"sage"},
		"message": {"hello"}, "uplift": {"1"}, "donguri": {"1"},
	}
	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodPost, "/threads/new", form))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (body %q)", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/thread?url="+url.QueryEscape(newThreadURL) {
		t.Fatalf("Location = %q, want the new thread page", loc)
	}
	if poster.lastBoardURL != newThreadBoardURL || poster.lastSubject != "タイトル" {
		t.Fatalf("CreateThread got board %q subject %q", poster.lastBoardURL, poster.lastSubject)
	}
	if poster.lastOpts.NoUplift || poster.lastOpts.NoDonguri {
		t.Fatalf("CreateThread opts = %+v, want both checked (NoUplift/NoDonguri false)", poster.lastOpts)
	}
	// 書き込み履歴に新しいスレの行が残る (WishList 18)。
	entries, err := st.ListPostHistory(context.Background(), "user", 10, 0)
	if err != nil {
		t.Fatalf("ListPostHistory: %v", err)
	}
	if len(entries) != 1 || entries[0].URL != newThreadURL || entries[0].Title != "タイトル" || entries[0].Excerpt != ">>1 です" {
		t.Fatalf("post history = %+v, want one row for the new thread", entries)
	}
	// 立てたスレがお気に入りに登録されていないと、リダイレクト先の
	// viewer が 404 を返す (立てたては未登録のため)。
	// 成功するとその場で ★組に 1 レスで登録される。
	record, found, err := st.GetThread(context.Background(), "user", newThreadURL)
	if err != nil {
		t.Fatalf("GetThread: %v", err)
	}
	if !found {
		t.Fatal("new thread should be registered as a favourite on success (viewer 404s otherwise)")
	}
	if record.Title != "タイトル" || record.Dir != "★" || record.Count != 1 || record.Read != 0 {
		t.Fatalf("registered thread = %+v, want title タイトル / ★ / count 1 / read 0", record)
	}
}

func TestHandleNewThreadSubmitUpliftOff(t *testing.T) {
	poster := &stubPoster{
		upliftEnabled: true, donguriEnabled: true,
		createResult: &post.Result{Kind: post.KindSuccess, ThreadURL: newThreadURL, Message: "スレ立てたで！", PostedBody: "hello"},
	}
	srv, _ := newPostingServer(t, poster)

	// チェックボックスを出したのに欄が無い = 外した、という扱い
	form := url.Values{
		"board": {newThreadBoardURL}, "subject": {"タイトル"}, "message": {"hello"},
	}
	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodPost, "/threads/new", form))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if !poster.lastOpts.NoUplift || !poster.lastOpts.NoDonguri {
		t.Fatalf("CreateThread opts = %+v, want NoUplift and NoDonguri true", poster.lastOpts)
	}
}

func TestHandleNewThreadSubmitKeepsHistoricalBehaviorWhenNotOffered(t *testing.T) {
	poster := &stubPoster{
		createResult: &post.Result{Kind: post.KindSuccess, ThreadURL: newThreadURL, Message: "スレ立てたで！", PostedBody: "hello"},
	}
	srv, _ := newPostingServer(t, poster)

	// チェックボックス自体が出ていないときは、欄が無くても既定通り
	form := url.Values{
		"board": {newThreadBoardURL}, "subject": {"タイトル"}, "message": {"hello"},
	}
	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodPost, "/threads/new", form))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if poster.lastOpts.NoUplift || poster.lastOpts.NoDonguri {
		t.Fatalf("CreateThread opts = %+v, want historical behavior (both false)", poster.lastOpts)
	}
}

func TestHandleNewThreadConfirmRenders(t *testing.T) {
	poster := &stubPoster{
		confirmResult: &post.Result{
			Kind:      post.KindConfirmation,
			ThreadURL: newThreadBoardURL,
			Message:   "5ch の書き込み確認画面が出たで。",
			Confirmation: &post.Confirmation{
				BodyHTML:    "confirm body",
				Token:       "tok-1",
				SubmitLabel: "スレを立てるで",
			},
		},
	}
	srv, _ := newPostingServer(t, poster)

	form := url.Values{"token": {"tok-1"}}
	rec := httptest.NewRecorder()
	srv.handleNewThreadConfirm(rec, authedRequest(t, srv, http.MethodPost, "/threads/new/confirm", form))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "confirm body") || !strings.Contains(body, `value="tok-1"`) {
		t.Errorf("confirm page missing relayed body/token: %q", body)
	}
	if !strings.Contains(body, `action="/threads/new/confirm"`) {
		t.Errorf("confirm page posts to the wrong endpoint")
	}
	if !strings.Contains(body, `href="/board?boardurl=`+url.QueryEscape(newThreadBoardURL)+`"`) {
		t.Errorf("confirm page missing the back link to the board")
	}
	if poster.lastToken != "tok-1" {
		t.Errorf("Confirm got token %q", poster.lastToken)
	}
}

func TestHandleNewThreadConfirmSuccessRedirects(t *testing.T) {
	poster := &stubPoster{
		confirmResult: &post.Result{Kind: post.KindSuccess, ThreadURL: newThreadURL, Subject: "タイトル", Message: "スレ立てたで！", PostedBody: "hello"},
	}
	srv, st := newPostingServer(t, poster)

	form := url.Values{"token": {"tok-1"}}
	rec := httptest.NewRecorder()
	srv.handleNewThreadConfirm(rec, authedRequest(t, srv, http.MethodPost, "/threads/new/confirm", form))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (body %q)", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/thread?url="+url.QueryEscape(newThreadURL) {
		t.Fatalf("Location = %q, want the new thread page", loc)
	}
	// 確認経由の成功でも書き込み履歴に残る — タイトルは
	// Result.Subject から取る (保存済みスレが無いため)。
	entries, err := st.ListPostHistory(context.Background(), "user", 10, 0)
	if err != nil {
		t.Fatalf("ListPostHistory: %v", err)
	}
	if len(entries) != 1 || entries[0].URL != newThreadURL || entries[0].Title != "タイトル" {
		t.Fatalf("post history = %+v, want one row for the new thread", entries)
	}
	// 確認経由でも立てたスレはお気に入りに登録される
	// (そうしないとリダイレクト先の viewer が 404 を返す)。
	record, found, err := st.GetThread(context.Background(), "user", newThreadURL)
	if err != nil {
		t.Fatalf("GetThread: %v", err)
	}
	if !found {
		t.Fatal("new thread should be registered as a favourite on confirm success (viewer 404s otherwise)")
	}
	if record.Title != "タイトル" || record.Dir != "★" || record.Count != 1 || record.Read != 0 {
		t.Fatalf("registered thread = %+v, want title タイトル / ★ / count 1 / read 0", record)
	}
}

func TestHandleNewThreadBadBoard(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})

	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodGet, "/threads/new?board="+url.QueryEscape("https://example.com/a/b"), nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-board URL: status = %d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodGet, "/threads/new?board="+url.QueryEscape("https://jbbs.shitaraba.net/bbs/read.cgi/computer/12345/1234567890/"), nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("Shitaraba URL: status = %d, want 400", rec.Code)
	}

	srv.setPosterForTest(nil)
	rec = httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodGet, "/threads/new?board="+url.QueryEscape(newThreadBoardURL), nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no poster: status = %d, want 503", rec.Code)
	}
}

func TestHandleBoardPageOffersNewThreadLink(t *testing.T) {
	srv := newBoardTestServer(t)
	srv.setPosterForTest(&stubPoster{})

	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, authedRequest(t, srv, http.MethodGet, "/board?boardurl="+url.QueryEscape(newThreadBoardURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `href="/threads/new?board=`+url.QueryEscape(newThreadBoardURL)+`"`) {
		t.Errorf("board page missing the new-thread link")
	}

	// 書き込み無効だとリンクは出ない。
	srv.setPosterForTest(nil)
	rec = httptest.NewRecorder()
	srv.handleBoardPage(rec, authedRequest(t, srv, http.MethodGet, "/board?boardurl="+url.QueryEscape(newThreadBoardURL), nil))
	if strings.Contains(rec.Body.String(), "/threads/new?board=") {
		t.Errorf("board page shows the new-thread link with no poster")
	}
}

func TestHandleBoardPageHidesNewThreadLinkForShitaraba(t *testing.T) {
	srv := newBoardTestServer(t)
	srv.setPosterForTest(&stubPoster{})

	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, authedRequest(t, srv, http.MethodGet, "/board?from="+url.QueryEscape("https://jbbs.shitaraba.net/bbs/read.cgi/computer/12345/1234567890/"), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "/threads/new?board=") {
		t.Errorf("board page shows the new-thread link for a Shitaraba board")
	}
}
