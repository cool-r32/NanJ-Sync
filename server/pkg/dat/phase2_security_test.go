package dat

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/safehttp"
)

func TestPhase2URLValidationAndSSRFBlock(t *testing.T) {
	badThreadURLs := []string{
		"http://127.0.0.1:8080/test/read.cgi/admin%3Fx=/1/",
		"http://127.0.0.1:8080/test/read.cgi/admin%23frag/1/",
		"http://user:pass@egg.5ch.io/test/read.cgi/software/1/",
		"javascript:alert(1)/test/read.cgi/software/1/",
		"file:///test/read.cgi/software/1/",
		"https://egg.5ch.io/test/read.cgi/../1/",
	}
	for _, u := range badThreadURLs {
		if _, ok := ParseThreadURL(u); ok {
			t.Errorf("ParseThreadURL(%q) succeeded, want false", u)
		}
	}
	if _, ok := ParseShitarabaURL("ftp://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1/"); ok {
		t.Error("ParseShitarabaURL accepted ftp scheme")
	}
	if _, ok := ParseBoardURL("https://egg.5ch.io/software/?x=1"); ok {
		t.Error("ParseBoardURL accepted query string")
	}
	if threads := ParseSubject([]byte("../../evil.dat<>Bad (1)\n1740123456.dat<>Good (2)\n")); len(threads) != 1 || threads[0].Key != "1740123456" {
		t.Fatalf("ParseSubject = %+v, want only valid key", threads)
	}

	// デフォルトの Fetcher (Client 未指定) はループバックへの SSRF を遮断すること
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("SECRET_INTERNAL_DATA\n"))
	}))
	defer srv.Close()
	svc := NewService(nil)
	if _, err := svc.Fetch(context.Background(), srv.URL+"/test/read.cgi/board/1/"); !errors.Is(err, safehttp.ErrBlocked) {
		t.Fatalf("default Fetch to loopback err = %v, want safehttp.ErrBlocked", err)
	}
}

func TestPhase2Range416AndMismatchedContentRangeFallbackToFull(t *testing.T) {
	cache := openTestCache(t)
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0:
			// 初回は長い DAT (2行)
			_, _ = w.Write(toSJIS(t, "1<>a<>d<>line1<>Title\n2<>a<>d<>line2<>\n"))
		case 1:
			// 透明あぼーんで短くなり Range に対して 416 を返す
			if r.Header.Get("Range") != "" {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			_, _ = w.Write(toSJIS(t, "1<>a<>d<>shortened<>Title\n"))
		case 2:
			// 206 だが Content-Range 開始位置が不一致
			if r.Header.Get("Range") != "" {
				w.Header().Set("Content-Range", "bytes 0-5/100")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write([]byte("\nfake"))
				return
			}
			_, _ = w.Write(toSJIS(t, "1<>a<>d<>refreshed<>Title\n"))
		}
	}))
	defer srv.Close()

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	u := srv.URL + "/test/read.cgi/board/100/"

	if res, err := svc.Fetch(context.Background(), u); err != nil || len(res.Thread.Posts) != 2 {
		t.Fatalf("initial Fetch: res=%+v err=%v", res, err)
	}
	mode.Store(1)
	if res, err := svc.Fetch(context.Background(), u); err != nil || res.Stale || len(res.Thread.Posts) != 1 || res.Thread.Posts[0].Body != "shortened" {
		t.Fatalf("416 fallback Fetch: res=%+v err=%v", res, err)
	}
	mode.Store(2)
	if res, err := svc.Fetch(context.Background(), u); err != nil || res.Stale || res.Thread.Posts[0].Body != "refreshed" {
		t.Fatalf("mismatched Content-Range fallback Fetch: res=%+v err=%v", res, err)
	}
}

func TestPhase2UnmovedBoardNotMisroutedOrHijacked(t *testing.T) {
	liveSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/" {
			// 板トップに別ドメインの同名パスリンクがあっても乗っ取られないこと
			_, _ = w.Write([]byte(`<a href="https://evil.example/board/">hijack</a>`))
			return
		}
		http.NotFound(w, r)
	})
	pinkSrv, pinkHits := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "1<>a<>d<>pink<>T\n"))
	})
	menuSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "<A HREF="+liveSrv.URL+"/board/>live</A><A HREF="+pinkSrv.URL+"/board/>pink</A>"))
	})
	svc := NewService(openTestCache(t))
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	_, err := svc.Fetch(context.Background(), liveSrv.URL+"/test/read.cgi/board/999999/")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("unmoved board 404 err = %v, want ErrNotFound", err)
	}
	if pinkHits.Load() != 0 {
		t.Fatalf("pinkHits = %d, want 0 (must not misroute unmoved board)", pinkHits.Load())
	}
}

func TestPhase2SlowMenuDoesNotBlockRememberedLocation(t *testing.T) {
	release := make(chan struct{})
	slowMenu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		_, _ = w.Write(toSJIS(t, "<A HREF=https://egg.5ch.io/software/>soft</A>"))
	}))
	defer func() {
		close(release)
		slowMenu.Close()
	}()

	svc := NewService(nil)
	svc.Fetcher.Client = &http.Client{}

	done := make(chan struct{})
	go func() {
		_ = svc.FetchMenus(context.Background(), slowMenu.URL)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)

	// 別ゴルーチンの rememberedLocation が slowMenu 待ちでブロックしないこと
	locDone := make(chan struct{})
	go func() {
		_, _ = svc.Fetcher.rememberedLocation(Location{Scheme: "https", Host: "egg.5ch.io", Board: "software", Key: "1"})
		close(locDone)
	}()
	select {
	case <-locDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("rememberedLocation blocked by slow fetchMenus")
	}
}

func TestPhase2RenderNoNestedAnchorsAndCrossThreadReadcgi(t *testing.T) {
	out := RenderBody(`<a href="../test/read.cgi/board/1234567890/45">&gt;&gt;45</a>`)
	if strings.Count(out, "<a ") != 1 || strings.Count(out, "</a>") != 1 {
		t.Fatalf("nested <a> tags in read.cgi anchor: %s", out)
	}
	out2 := RenderBody(`<a href="https://example.com/a">https://example.com/a</a>`)
	if strings.Count(out2, "<a ") != 1 || strings.Count(out2, "</a>") != 1 {
		t.Fatalf("nested <a> tags in http anchor: %s", out2)
	}
	// 別スレへのリンク (レス番号なし) がスレキーを #resN として誤変換しないこと
	other := `<a href="https://egg.5ch.io/test/read.cgi/other/1740123456/">別スレ</a>`
	out3 := RenderBody(other)
	if strings.Contains(out3, "#res1740123456") {
		t.Fatalf("cross-thread link became #res jump: %s", out3)
	}
	if n := FirstAnchor(other); n != 0 {
		t.Fatalf("FirstAnchor(cross-thread link) = %d, want 0", n)
	}
	// ワッチョイの / と + が途切れないこと
	hp := SplitHeader("2026/12/04(金) 20:15:30 ﾜｯﾁｮｲ cfb0-dN/i+1")
	if hp.Watchoi != "cfb0-dN/i+1" {
		t.Fatalf("Watchoi = %q, want cfb0-dN/i+1", hp.Watchoi)
	}
	// CountPosts が空行をスキップすること
	if got := CountPosts([]byte("a<>b<>c<>d<>T\n\n1<>2<>3<>4<>\n")); got != 2 {
		t.Fatalf("CountPosts with blank line = %d, want 2", got)
	}
}

func TestPhase2DatCacheLRUEviction(t *testing.T) {
	c, err := OpenCache(filepath.Join(t.TempDir(), "dat.db"))
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}
	defer c.Close()
	c.MaxBytes = 20

	ctx := context.Background()
	_ = c.Put(ctx, "u1", []byte("1234567890"), "", SourceDat)
	_ = c.Put(ctx, "u2", []byte("1234567890"), "", SourceDat)
	// u1 を参照して最新化 -> u2 が追い出されること
	if _, ok, err := c.Get(ctx, "u1"); err != nil || !ok {
		t.Fatalf("Get u1: ok=%v err=%v", ok, err)
	}
	_ = c.Put(ctx, "u3", []byte("1234567890"), "", SourceDat)
	if _, ok, _ := c.Get(ctx, "u2"); ok {
		t.Fatal("u2 should have been evicted by LRU")
	}
	if _, ok, _ := c.Get(ctx, "u1"); !ok {
		t.Fatal("u1 should remain after LRU eviction")
	}
}

func TestSelfReviewBBSMenuHostFamilyStaleMoveAndInflightCancel(t *testing.T) {
	// hostFamily: 5ch.net / 5ch.io / 末尾ドットは同一、偽 TLD や co.jp は別扱い
	if hostFamily("egg.5ch.net") != "5ch" || hostFamily("EGG.5ch.io.") != "5ch" {
		t.Fatalf("5ch family mismatch: net=%q io=%q", hostFamily("egg.5ch.net"), hostFamily("EGG.5ch.io."))
	}
	if hostFamily("evil.5ch.xyz") == "5ch" {
		t.Fatalf("spoofed evil.5ch.xyz matched 5ch family")
	}
	if hostFamily("evil.co.jp") == hostFamily("good.co.jp") {
		t.Fatalf("multi-label TLD evil.co.jp matched good.co.jp: %q", hostFamily("evil.co.jp"))
	}

	// ShitarabaThreadURL: 数字以外のキーを拒否
	if _, ok := ShitarabaThreadURL("https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/", "../../evil"); ok {
		t.Fatal("ShitarabaThreadURL accepted non-digit key")
	}

	// 古い bbsmenu キャッシュが旧ホストを指したままでも、同一ファミリーへの移転告知を追跡できること
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/" {
			http.Redirect(w, r, newSrv.URL+"/board/", http.StatusMovedPermanently)
			return
		}
		http.NotFound(w, r)
	})
	staleMenuSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "<A HREF="+oldSrv.URL+"/board/>old</A>"))
	})
	svc := NewService(openTestCache(t))
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = staleMenuSrv.URL

	res, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/")
	if err != nil || len(res.Thread.Posts) != 1 || res.Thread.Posts[0].Body != "引っ越した先の本文" {
		t.Fatalf("stale-menu same-family relocation failed: res=%+v err=%v", res, err)
	}

	// menuInflight: 先頭リクエストがキャンセルされても合流待機中の健全リクエストが成功すること
	started := make(chan struct{})
	release := make(chan struct{})
	slowMenu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = w.Write(toSJIS(t, "<A HREF=https://egg.5ch.io/software/>soft</A>"))
	}))
	defer slowMenu.Close()

	f := &Fetcher{Client: &http.Client{}}
	leaderCtx, leaderCancel := context.WithCancel(context.Background())
	leaderDone := make(chan struct{})
	go func() {
		_ = f.getOrRefreshMenu(leaderCtx, slowMenu.URL)
		close(leaderDone)
	}()
	<-started

	waiterRes := make(chan menuCacheEntry, 1)
	go func() {
		waiterRes <- f.getOrRefreshMenu(context.Background(), slowMenu.URL)
	}()
	time.Sleep(30 * time.Millisecond)
	leaderCancel()
	<-leaderDone
	close(release)

	got := <-waiterRes
	if len(got.boards["software"]) == 0 {
		t.Fatalf("coalesced waiter failed after leader cancel: %+v", got)
	}
}
