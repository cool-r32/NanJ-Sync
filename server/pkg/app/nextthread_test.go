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
	"github.com/romtenma/monasync/pkg/syncxml"
)

// 次スレ (WishList 17) のテストや。

func TestNextThreadTitle(t *testing.T) {
	cases := []struct{ in, want string }{
		{"なんJ Part2", "なんJ Part3"},
		{"テスト その3", "テスト その4"},
		{"第5スレ", "第6スレ"},
		{"vol.3 テスト", "vol.4 テスト"},
		{"テスト 12", "テスト 13"},
		{"Part２", "Part３"},
		{"テスト", "テスト Part2"},
		{"その１０回目", "その１１回目"},
		{"テストスレ 2", "テストスレ 3"},
		{"Part2 テスト 12", "Part2 テスト 13"},
		{"テスト2026", "テスト2027"},
		{"第1回 Part2", "第1回 Part3"},
	}
	for _, tc := range cases {
		if got := nextThreadTitle(tc.in); got != tc.want {
			t.Errorf("nextThreadTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// seedNextThread は指定タイトルのお気に入りスレを 1 件だけ入れる
// やつや (次スレの下書きテスト用)。
func seedNextThread(t *testing.T, srv *Server, threadURL, title string) {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: threadURL, Title: title, Read: 1, Now: 1, Count: 1},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
}

const nextThreadURL = "https://example.com/test/read.cgi/board/1234567891/"
const nextThreadBoardURL = "https://example.com/board/"

func nextThreadDatResult() *dat.Result {
	return &dat.Result{
		Thread: &dat.Thread{Title: "テスト Part2", Posts: []dat.Post{
			{Number: 1, Name: "名無しさん", Mail: "", Date: "2026/12/18(金) 05:00:00 ID:xxxxxxxx", Body: "一行目<br>二行目 &amp; さん"},
		}},
		Source: dat.SourceDat,
	}
}

func TestHandleNewThreadFormPrefillsNextThread(t *testing.T) {
	poster := &stubPoster{upliftEnabled: true, donguriEnabled: true}
	srv, _ := newPostingServer(t, poster)
	seedNextThread(t, srv, nextThreadURL, "テスト Part2")
	cachedCalls, fetchCalls := 0, 0
	srv.dat = stubDatFetcher{result: nextThreadDatResult(), cached: nextThreadDatResult(), fetchCalls: &fetchCalls, cachedCalls: &cachedCalls}

	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodGet, "/threads/new?board="+url.QueryEscape(nextThreadBoardURL)+"&next="+url.QueryEscape(nextThreadURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// タイトルは 1 つ進むで。
	if !strings.Contains(body, `name="subject" value="テスト Part3"`) {
		t.Fatalf("form should prefill the next title (テスト Part3), got:\n%s", body)
	}
	// >>1 は <br> が改行に、実体参照が戻って、末尾に元スレの
	// タイトルと URL が付くで (ChMate と同じ並び)。
	wantMsg := "一行目\n二行目 &amp; さん\n\nテスト Part2\n" + nextThreadURL
	if !strings.Contains(body, wantMsg) {
		t.Fatalf("form should prefill >>1 + title + URL, want %q in body", wantMsg)
	}
	// 板は指定通りや。
	if !strings.Contains(body, `name="board" value="`+nextThreadBoardURL+`"`) {
		t.Fatal("form should keep the board URL")
	}
	// >>1 は保存しとる dat から取るから、Fetch は呼ばれへんのや。
	if fetchCalls != 0 {
		t.Fatalf("Fetch calls = %d, want 0 (cached dat should be used for >>1)", fetchCalls)
	}
}

// 板が無かったら元スレから導くで。
func TestHandleNewThreadFormDerivesBoardFromNextThread(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})
	seedNextThread(t, srv, nextThreadURL, "テスト Part2")
	fetchCalls := 0
	srv.dat = stubDatFetcher{result: nextThreadDatResult(), fetchCalls: &fetchCalls}

	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodGet, "/threads/new?next="+url.QueryEscape(nextThreadURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `name="board" value="`+nextThreadBoardURL+`"`) {
		t.Fatal("board should be derived from the next thread URL")
	}
	if !strings.Contains(body, `name="subject" value="テスト Part3"`) {
		t.Fatal("form should prefill the next title")
	}
	// キャッシュに無かったら Fetch に落とすで。
	if fetchCalls != 1 {
		t.Fatalf("Fetch calls = %d, want 1 (cache miss falls back to Fetch)", fetchCalls)
	}
}

// 元スレがお気に入りに無かったら下書きは入れへん (フォームは
// 普通に開く)。
func TestHandleNewThreadFormNextThreadNotFavourite(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})

	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodGet, "/threads/new?board="+url.QueryEscape(nextThreadBoardURL)+"&next="+url.QueryEscape(nextThreadURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "お気に入りにあらへん") {
		t.Fatal("form should say the source thread is not a favourite")
	}
	if strings.Contains(body, `name="subject" value="テスト Part3"`) {
		t.Fatal("form should not prefill the title for an unregistered thread")
	}
}

// >>1 が取れへんかったらタイトルだけ入れるで。
func TestHandleNewThreadFormNextThreadFirstPostMissing(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})
	seedNextThread(t, srv, nextThreadURL, "テスト Part2")
	srv.dat = stubDatFetcher{err: errors.New("boom")}

	rec := httptest.NewRecorder()
	srv.handleNewThread(rec, authedRequest(t, srv, http.MethodGet, "/threads/new?board="+url.QueryEscape(nextThreadBoardURL)+"&next="+url.QueryEscape(nextThreadURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `name="subject" value="テスト Part3"`) {
		t.Fatal("form should still prefill the next title when >>1 is unavailable")
	}
	if !strings.Contains(body, "&gt;&gt;1 が取れへんかったわ") {
		t.Fatal("form should say >>1 could not be fetched")
	}
}

// スレ画面のバーに次スレ立てリンクが出るで。
func TestViewerFloatbarNextThreadLink(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	srv.setPosterForTest(&stubPoster{})
	seedPostingThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+url.QueryEscape(postableThreadURL))
	bar := floatbarSection(t, body)
	want := `<a href="/threads/new?board=` + url.QueryEscape(nextThreadBoardURL) + `&next=` + url.QueryEscape(postableThreadURL) + `">次スレや</a>`
	if !strings.Contains(bar, want) {
		t.Fatalf("floating bar should link to the next-thread form, want %q in:\n%s", want, bar)
	}
}

// 書き込みが無効やと次スレ立てリンクも出えへんのや。
func TestViewerFloatbarNextThreadLinkHiddenWithoutPoster(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedPostingThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+url.QueryEscape(postableThreadURL))
	bar := floatbarSection(t, body)
	if strings.Contains(bar, "次スレや") {
		t.Fatal("floating bar should not link to the next-thread form when posting is disabled")
	}
}

// したらばのスレでは次スレ立てリンクは出えへんのや。
func TestViewerFloatbarNextThreadLinkHiddenForShitaraba(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	srv.setPosterForTest(&stubPoster{})
	shitarabaURL := "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1234567890/"
	seedNextThread(t, srv, shitarabaURL, "したらばスレ")

	body := getThreadView(t, srv, "/thread?url="+url.QueryEscape(shitarabaURL))
	bar := floatbarSection(t, body)
	if strings.Contains(bar, "次スレや") {
		t.Fatal("floating bar should not link to the next-thread form for a Shitaraba thread")
	}
}
