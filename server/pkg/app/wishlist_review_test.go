package app

// 二周目レビューの追加分や（WishList バッチ）：実装自身のテストが
// カバーしとらんかった実行時チェックやで — そのテストが飛ばした
// ページに出るフォントサイズ断片、抽出の端っこフロー、
// それとスレ追加の return ターゲットの優先順位やで。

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
)

const probeFontRule = "<style id=\"font-scale-style\">html { font-size: 50%; }</style>"

func probeGet(t *testing.T, handler http.HandlerFunc, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec.Code, rec.Body.String()
}

func probeWantFont(t *testing.T, name string, code int, body string) {
	t.Helper()
	if code != http.StatusOK && code != http.StatusBadGateway && code != http.StatusServiceUnavailable {
		t.Errorf("%s: status = %d", name, code)
	}
	if !strings.Contains(body, probeFontRule) {
		t.Errorf("%s: missing the 50%% font rule", name)
	}
}

// フォントサイズの断片は全ページに届かなあかんのや。
// TestFontSizeSettingAppliesToEveryPage が描かへんページも含めてな：
// 板（両モード）、板エラー、メニュー、スレ表示、
// スレエラー、書き込みフォーム、書き込み確認、書き込み結果や。
func TestFontStyleOnRemainingPages(t *testing.T) {
	ctx := context.Background()

	// 板ページ（from モードとメニューモード）と板エラーや。
	bsrv := newBoardTestServer(t)
	if err := bsrv.store.SetFontSizePercent(ctx, "user", 50); err != nil {
		t.Fatal(err)
	}
	code, body := probeGet(t, bsrv.handleBoardPage, "/board?from="+url.QueryEscape(viewerThreadURL))
	probeWantFont(t, "board page (from)", code, body)
	code, body = probeGet(t, bsrv.handleBoardPage, "/board?boardurl="+url.QueryEscape("https://example.com/board/"))
	probeWantFont(t, "board page (menu mode)", code, body)

	esrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, bsrv.store)
	esrv.subject = stubSubjectFetcher{err: errors.New("boom")}
	code, body = probeGet(t, esrv.handleBoardPage, "/board?from="+url.QueryEscape(viewerThreadURL))
	probeWantFont(t, "board error page", code, body)

	// メニューブラウザや。
	msrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, bsrv.store)
	msrv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
		{URL: "https://menu.example/bbsmenu.html", Categories: []dat.MenuCategory{
			{Name: "テスト", Boards: []dat.MenuBoard{{Name: "板", Location: dat.Location{Scheme: "https", Host: "example.com", Board: "board"}}}},
		}},
	}}
	code, body = probeGet(t, msrv.handleMenuPage, "/boards/menu")
	probeWantFont(t, "menu page", code, body)

	// スレ表示とそのエラーページや。
	vsrv := newFilterTestServer(t)
	if err := vsrv.store.SetFontSizePercent(ctx, "user", 50); err != nil {
		t.Fatal(err)
	}
	code, body = probeGet(t, vsrv.handleThreadView, "/thread?url="+url.QueryEscape(viewerThreadURL))
	probeWantFont(t, "thread view", code, body)

	vsrv.dat = stubDatFetcher{err: errors.New("boom")}
	code, body = probeGet(t, vsrv.handleThreadView, "/thread?url="+url.QueryEscape(viewerThreadURL))
	probeWantFont(t, "thread error page", code, body)

	// 書き込みページや：フォーム、確認、結果やで。
	poster := &stubPoster{postResult: &post.Result{
		Kind:      post.KindConfirmation,
		ThreadURL: postableThreadURL,
		Message:   "confirm",
		Confirmation: &post.Confirmation{
			Token: "tok", BodyHTML: "<p>confirm body</p>", SubmitLabel: "送信",
		},
	}}
	psrv, _ := newPostingServer(t, poster)
	if err := psrv.store.SetFontSizePercent(ctx, "user", 50); err != nil {
		t.Fatal(err)
	}
	code, body = probeGet(t, psrv.handlePostForm, "/threads/post?url="+url.QueryEscape(postableThreadURL))
	probeWantFont(t, "post form", code, body)

	form := url.Values{"name": {""}, "mail": {""}, "message": {"hello"}}
	req := httptest.NewRequest(http.MethodPost, "/threads/post?url="+url.QueryEscape(postableThreadURL), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	psrv.handlePostSubmit(rec, req)
	probeWantFont(t, "post confirm", rec.Code, rec.Body.String())

	// 結果ページや：書き込み無効やと直接描かれるんや。
	nsrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, psrv.store)
	seedPostingThread(t, nsrv)
	code, body = probeGet(t, nsrv.handlePostForm, "/threads/post?url="+url.QueryEscape(postableThreadURL))
	probeWantFont(t, "post result (unavailable)", code, body)
}

// 値が何にも一致せえへん抽出は、件数ゼロでレスなしのバナーを
// 描くで — それでも読み位置は
// 動かへんのや。
func TestThreadViewExtractionZeroMatches(t *testing.T) {
	srv := newFilterTestServer(t)
	body := getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL)+"&filter=id&fv=NoSuchID")
	if !strings.Contains(body, "だけ出してるで（0件）") {
		t.Errorf("zero-match extraction should show the banner with 0件")
	}
	if strings.Contains(body, "の本文") || strings.Contains(body, "の1つ目") {
		t.Errorf("zero-match extraction should show no posts")
	}
	record, found, err := srv.store.GetThread(context.Background(), "user", viewerThreadURL)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.Read != 2 {
		t.Errorf("read after zero-match extraction = %d, want 2", record.Read)
	}
}

// 全体デフォルトビューがツリーに設定されとっても、抽出は相変わらず
// フラットで時系列に描かれるで。表示済み追跡スクリプトは出えへんし、
// 読み位置も進まへんのや。
func TestThreadViewExtractionUnderTreeDefault(t *testing.T) {
	srv := newFilterTestServer(t)
	if err := srv.store.SetDefaultViewTree(context.Background(), "user", true); err != nil {
		t.Fatal(err)
	}
	body := getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL)+"&filter=id&fv=PosterA1")
	if strings.Contains(body, "IntersectionObserver") {
		t.Errorf("extraction page must not emit the viewed-tracking script")
	}
	first := strings.Index(body, "Aの1つ目")
	second := strings.Index(body, "Aの2つ目")
	if first < 0 || second < 0 || first > second {
		t.Errorf("extraction under tree default should be flat and chronological")
	}
	record, _, err := srv.store.GetThread(context.Background(), "user", viewerThreadURL)
	if err != nil {
		t.Fatal(err)
	}
	if record.Read != 2 {
		t.Errorf("read after extraction (tree default) = %d, want 2", record.Read)
	}
}

// 両方の return ターゲットが post された時は、from モードの板ページが
// 勝つで — お気に入り経由で来た板ページの、メニュー以前の挙動は
// 変わっとらんのや。
func TestAddThreadPrefersFromOverBoardURL(t *testing.T) {
	srv := newBoardTestServer(t)
	form := url.Values{
		"url":      {boardThreadNew},
		"title":    {"brand new thread"},
		"count":    {"42"},
		"from":     {viewerThreadURL},
		"boardurl": {"https://example.com/board/"},
	}
	req := httptest.NewRequest(http.MethodPost, "/threads/add", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleAddThread(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("add status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/board?from=") {
		t.Errorf("add redirect = %q, want the from-mode board page", loc)
	}
}
