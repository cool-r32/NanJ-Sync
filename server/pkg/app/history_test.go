package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/post"
)

// 履歴ページ (WishList 18) の確認や。空のときの表示、種別の
// 切り替え、ページングの端寄せ、タブバーの履歴タブ、
// スレ表示と書き込み成功が履歴に残ることや
func TestHistoryPageEmptyStates(t *testing.T) {
	srv := newTabBarTestServer(t)

	_, _, body := doGet(t, srv, "/history", srv.handleHistoryPage)
	for _, want := range []string{"履歴やで", "読み込み履歴あらへんわ", `href="/history?kind=read"`, `href="/history?kind=post"`} {
		if !strings.Contains(body, want) {
			t.Errorf("read history page missing %q", want)
		}
	}
	// タブバーに履歴タブがあって、今のページがアクティブや
	if !strings.Contains(body, `<a href="/history" class="active" aria-current="page">履歴やん</a>`) {
		t.Errorf("tab bar should mark the history tab active")
	}

	_, _, body = doGet(t, srv, "/history?kind=post", srv.handleHistoryPage)
	if !strings.Contains(body, "書き込み履歴あらへんわ") {
		t.Errorf("post history page should say it is empty")
	}
}

// タブバーの CSS が履歴ページに入っとることや。マークアップ
// だけあっても、CSS が無かったらバーは画面下に固定されへん
// (18 のセルフレビューで発覚: 他の全ページは tabBarCSS を
// 付けてたのに、履歴ページだけ付け忘れとった)
func TestHistoryPageIncludesTabBarCSS(t *testing.T) {
	srv := newTabBarTestServer(t)
	_, _, body := doGet(t, srv, "/history", srv.handleHistoryPage)
	if !strings.Contains(body, "nav.tabbar {") {
		t.Fatal("history page is missing the tab bar CSS (tabBarCSS)")
	}
	barRule := body[strings.Index(body, "nav.tabbar {"):]
	barRule = barRule[:strings.Index(barRule, "}")]
	if !strings.Contains(barRule, "position: fixed") || !strings.Contains(barRule, "bottom: 0") {
		t.Errorf("history page tab bar should be fixed to the bottom, got %q", barRule)
	}
	if !strings.Contains(barRule, "transform: translateZ(0)") {
		t.Errorf("history page tab bar should sit on its own composited layer")
	}
}

func TestHistoryPageListsEntries(t *testing.T) {
	srv := newTabBarTestServer(t)
	ctx := context.Background()

	if err := srv.store.RecordRead(ctx, "user", "https://example.com/test/read.cgi/board/100/", "読んだスレ"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}
	if err := srv.store.RecordPost(ctx, "user", "https://example.com/test/read.cgi/board/100/", "書いたスレ", "こんにちは世界"); err != nil {
		t.Fatalf("RecordPost: %v", err)
	}

	_, _, body := doGet(t, srv, "/history", srv.handleHistoryPage)
	for _, want := range []string{"読んだスレ", "/thread?url=https%3A%2F%2Fexample.com%2Ftest%2Fread.cgi%2Fboard%2F100%2F"} {
		if !strings.Contains(body, want) {
			t.Errorf("read history page missing %q", want)
		}
	}
	// 時刻は「年/月/日 時:分」の形で出る (生の RFC3339 やない)
	if !strings.Contains(body, time.Now().Format("2006/01/02")) {
		t.Errorf("read history page should show the formatted date")
	}
	if strings.Contains(body, "こんにちは世界") {
		t.Errorf("read history page must not show the post excerpt")
	}

	_, _, body = doGet(t, srv, "/history?kind=post", srv.handleHistoryPage)
	for _, want := range []string{"書いたスレ", "こんにちは世界"} {
		if !strings.Contains(body, want) {
			t.Errorf("post history page missing %q", want)
		}
	}
}

// ページ送りや: 51 件あったら 2 ページになって、2 ページ目には
// 前へのリンクと「2 ページ目 / 全 2 ページ（51 件）」が出る。
// ページャーの add/sub テンプレート関数もここで踏むで
func TestHistoryPagePager(t *testing.T) {
	srv := newTabBarTestServer(t)
	ctx := context.Background()
	for i := 1; i <= 51; i++ {
		url := "https://example.com/test/read.cgi/board/" + string(rune('a'+(i%26))) + string(rune('0'+(i/26))) + "/"
		if err := srv.store.RecordRead(ctx, "user", url, "スレ"); err != nil {
			t.Fatalf("RecordRead %d: %v", i, err)
		}
	}

	_, _, body := doGet(t, srv, "/history?page=2", srv.handleHistoryPage)
	for _, want := range []string{`href="/history?kind=read&amp;page=1"`, "2 ページ目 / 全 2 ページ（51 件）"} {
		if !strings.Contains(body, want) {
			t.Errorf("page 2 missing %q", want)
		}
	}
	_, _, body = doGet(t, srv, "/history?page=1", srv.handleHistoryPage)
	if !strings.Contains(body, `href="/history?kind=read&amp;page=2"`) {
		t.Errorf("page 1 should link to page 2")
	}
}

// ページ番号が範囲外やったら端に寄せるで: 3 件しかないのに
// page=99 を開いたら 1 ページ目が出る
func TestHistoryPageClampsPageNumber(t *testing.T) {
	srv := newTabBarTestServer(t)
	ctx := context.Background()
	for i := 1; i <= 3; i++ {
		if err := srv.store.RecordRead(ctx, "user", "https://example.com/test/read.cgi/board/"+string(rune('0'+i))+"/", "スレ"); err != nil {
			t.Fatalf("RecordRead: %v", err)
		}
	}

	_, _, body := doGet(t, srv, "/history?page=99", srv.handleHistoryPage)
	if !strings.Contains(body, "1 ページ目 / 全 1 ページ（3 件）") {
		t.Errorf("out-of-range page should clamp to page 1, got a different pager")
	}
	_, _, body = doGet(t, srv, "/history?page=0", srv.handleHistoryPage)
	if !strings.Contains(body, "1 ページ目 / 全 1 ページ（3 件）") {
		t.Errorf("page=0 should clamp to page 1")
	}
}

// スレ表示が読み込み履歴に残ることや。ツリー表示でも開いたことは
// 開いたことやから残るで
func TestThreadViewRecordsReadHistory(t *testing.T) {
	srv := newViewedServer(t)
	seedViewedThread(t, srv, 2, 2, 5)
	srv.dat = stubDatFetcher{result: sampleDatResult()}

	getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")

	entries, err := srv.store.ListReadHistory(context.Background(), "user", 10, 0)
	if err != nil {
		t.Fatalf("ListReadHistory: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("read history = %d entries, want 1", len(entries))
	}
	if entries[0].URL != viewerThreadURL || entries[0].Title != "viewer thread" {
		t.Errorf("read history entry = %+v, want the viewed thread", entries[0])
	}

	// もう一回開いても行は増えへん (スレごとの重複排除や)
	getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	count, err := srv.store.CountReadHistory(context.Background(), "user")
	if err != nil {
		t.Fatalf("CountReadHistory: %v", err)
	}
	if count != 1 {
		t.Errorf("read history count after second view = %d, want 1", count)
	}
}

// 書き込み成功が書き込み履歴に残ることや。抜粋は本文の先頭
// 100 文字だけや。確認画面のまま (まだ成功してへん) や
// 失敗した投稿は残らへん
func TestPostSubmitRecordsPostHistory(t *testing.T) {
	longMessage := strings.Repeat("あ", 150)
	poster := &stubPoster{postResult: &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "書き込みました。", PostedBody: longMessage}}
	srv, st := newPostingServer(t, poster)

	form := url.Values{
		"url":     {postableThreadURL},
		"name":    {"名無し"},
		"mail":    {"sage"},
		"message": {longMessage},
	}
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}

	entries, err := st.ListPostHistory(context.Background(), "user", 10, 0)
	if err != nil {
		t.Fatalf("ListPostHistory: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("post history = %d entries, want 1", len(entries))
	}
	if entries[0].Title != "viewer thread" {
		t.Errorf("post history title = %q, want the thread title", entries[0].Title)
	}
	if got := len([]rune(entries[0].Excerpt)); got != 100 {
		t.Errorf("excerpt = %d runes, want 100", got)
	}
	if entries[0].Excerpt != strings.Repeat("あ", 100) {
		t.Errorf("excerpt is not the first 100 runes of the message")
	}
}

// 確認経由の成功も書き込み履歴に残ることや。確認の送信では
// フォームが無い (form が nil) から、タイトルは保存済みスレ
// から取る — その経路の確認や
func TestPostConfirmSuccessRecordsPostHistory(t *testing.T) {
	poster := &stubPoster{confirmResult: &post.Result{Kind: post.KindSuccess, ThreadURL: postableThreadURL, Message: "書き込みました。", PostedBody: "確認経由の本文"}}
	srv, st := newPostingServer(t, poster)

	rec := httptest.NewRecorder()
	srv.handlePostConfirm(rec, authedRequest(t, srv, http.MethodPost, "/threads/post/confirm", url.Values{"token": {"token-abc"}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm status = %d, want 303", rec.Code)
	}

	entries, err := st.ListPostHistory(context.Background(), "user", 10, 0)
	if err != nil {
		t.Fatalf("ListPostHistory: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("post history = %d entries, want 1", len(entries))
	}
	if entries[0].Title != "viewer thread" {
		t.Errorf("post history title = %q, want the stored thread title", entries[0].Title)
	}
	if entries[0].Excerpt != "確認経由の本文" {
		t.Errorf("post history excerpt = %q, want the confirmed message", entries[0].Excerpt)
	}
}

func TestPostConfirmationAndErrorRecordNoHistory(t *testing.T) {
	// 確認画面が出ただけ (まだ成功してへん) は残らへん
	poster := &stubPoster{postResult: &post.Result{Kind: post.KindConfirmation, ThreadURL: postableThreadURL, Message: "確認してや", PostedBody: "まだ送ってへん本文"}}
	srv, st := newPostingServer(t, poster)
	form := url.Values{"url": {postableThreadURL}, "message": {"まだ送ってへん本文"}}
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	if rec.Code != http.StatusOK {
		t.Fatalf("confirmation status = %d, want 200 (confirm page)", rec.Code)
	}
	count, err := st.CountPostHistory(context.Background(), "user")
	if err != nil {
		t.Fatalf("CountPostHistory: %v", err)
	}
	if count != 0 {
		t.Errorf("post history after confirmation = %d, want 0 (not posted yet)", count)
	}

	// 失敗した投稿も残らへん
	poster.postResult = &post.Result{Kind: post.KindError, ThreadURL: postableThreadURL, Message: "エラーや"}
	rec = httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", form))
	count, err = st.CountPostHistory(context.Background(), "user")
	if err != nil {
		t.Fatalf("CountPostHistory: %v", err)
	}
	if count != 0 {
		t.Errorf("post history after error = %d, want 0", count)
	}
}

// excerptOf の境界や: 100 文字ちょうどはそのまま、101 文字は
// 100 文字で切れるで
func TestExcerptOfBoundaries(t *testing.T) {
	if got := excerptOf(strings.Repeat("あ", 100)); len([]rune(got)) != 100 {
		t.Errorf("100-rune excerpt = %d runes, want 100", len([]rune(got)))
	}
	if got := excerptOf(strings.Repeat("あ", 101)); len([]rune(got)) != 100 {
		t.Errorf("101-rune excerpt = %d runes, want 100", len([]rune(got)))
	}
	if got := excerptOf("短い本文"); got != "短い本文" {
		t.Errorf("short excerpt = %q, want it unchanged", got)
	}
}

// formatHistoryTime の確認や: RFC3339Nano が読める形になって、
// 読めへん文字列はそのまま返すで (正午の入力やから、どの
// タイムゾーンでも日付は変わらへん)
func TestFormatHistoryTime(t *testing.T) {
	got := formatHistoryTime("2026-12-17T12:10:00.123456789Z")
	if !strings.HasPrefix(got, "2026/12/17 ") {
		t.Errorf("formatHistoryTime = %q, want a 2026/12/17 date", got)
	}
	if got := formatHistoryTime("not-a-time"); got != "not-a-time" {
		t.Errorf("unparsable time = %q, want it unchanged", got)
	}
}
