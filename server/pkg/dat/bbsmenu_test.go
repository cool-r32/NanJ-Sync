package dat

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// moveTestServer はリクエストを数える httptest サーバや。
func moveTestServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

const moveTestDAT = "名無し<>sage<>2026/12/04(金) 20:15:30 ID:aaaa<>引っ越した先の本文<>移転スレ\n"

// menuServer は板 → ベース URL ペアから組み立てた bbsmenu.html を
// 配信するやつや。本物のファイルの形でな（カテゴリヘッダ、
// 引用符無し HREF、SJIS や）。
func menuServer(t *testing.T, pairs ...[2]string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var body strings.Builder
	body.WriteString("<HTML><HEAD><TITLE>BBS MENU</TITLE></HEAD><BODY>\n<font size=2>\n<BR><B>テストカテゴリ</B><BR>\n")
	for _, pair := range pairs {
		fmt.Fprintf(&body, "<A HREF=%s/%s/>%s板</A><br>\n", pair[1], pair[0], pair[0])
	}
	body.WriteString("</font>\n</BODY></HTML>\n")
	raw := toSJIS(t, body.String())
	return moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(raw)
	})
}

func TestParseBBSMenuRealisticShape(t *testing.T) {
	// 本物のメニューの形や：カテゴリヘッダ、だいたい引用符無しの
	// 板リンク、最後に BBSPINK セクション — ほんでファイルが運ぶ
	// 非板リンク（サイトルート、メニュー自身、read.cgi リンク）も
	// 付いとる、それらは板になったらあかんのや。
	raw := toSJIS(t, `<HTML><HEAD><TITLE>BBS MENU</TITLE></HEAD><BODY>
<font size=2>
<BR><B>コンピュータ</B><BR>
<A HREF=https://egg.5ch.io/software/>ソフトウェア</A><br>
<A HREF="https://kila.5ch.io/sec2chd/">2ch証券取引所</A><br>
<A HREF=https://www.5ch.io/>5chトップ</A><br>
<A HREF=https://menu.5ch.io/bbsmenu.html>BBS MENU</A><br>
<A HREF=https://egg.5ch.io/test/read.cgi/software/1740123456/>スレリンク</A><br>
<A HREF=https://other.5ch.io/software/>重複エントリ</A><br>
<BR><B>BBSPINK</B><BR>
<A HREF=https://mercury.bbspink.com/eroanime/>エロアニメ</A><br>
</font>
</BODY></HTML>`)

	boards := ParseBBSMenu(raw)
	if len(boards) != 3 {
		t.Fatalf("boards = %v, want exactly software/sec2chd/eroanime", boards)
	}
	if got := boards["software"]; got.Host != "egg.5ch.io" || got.Scheme != "https" {
		t.Fatalf("software = %+v, want the first entry (egg.5ch.io)", got)
	}
	if got := boards["sec2chd"]; got.Host != "kila.5ch.io" {
		t.Fatalf("sec2chd = %+v, want kila.5ch.io (quoted href)", got)
	}
	if got := boards["eroanime"]; got.Host != "mercury.bbspink.com" {
		t.Fatalf("eroanime = %+v, want mercury.bbspink.com (BBSPINK section)", got)
	}
}

func TestFetchResolvesMoveViaMenu(t *testing.T) {
	cache := openTestCache(t)
	newSrv, newHits := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			w.Header().Set("Last-Modified", "Thu, 03 Dec 2026 11:15:30 GMT")
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, oldHits := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, menuHits := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "<HTML><BODY><font size=2><BR><B>テスト</B><BR><A HREF="+newSrv.URL+"/board/>テスト板</A></font></BODY></HTML>"))
	})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL
	threadURL := oldSrv.URL + "/test/read.cgi/board/1234567890/"

	result, err := svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Source != SourceDat || len(result.Thread.Posts) != 1 ||
		result.Thread.Posts[0].Body != "引っ越した先の本文" {
		t.Fatalf("result = %+v, want the DAT from the new host", result)
	}
	if got := oldHits.Load(); got != 2 {
		t.Fatalf("old host hits = %d, want 2 (DAT + oyster, both 404)", got)
	}
	if got := menuHits.Load(); got != 1 {
		t.Fatalf("menu hits = %d, want 1", got)
	}

	// 2回目の取得や：覚えた移転がそれを真っ直ぐ新しいホストへ
	// 連れて行くんや — 旧ホストへのリクエスト無し、メニューの
	// 再取得も無しやで。
	result, err = svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if len(result.Thread.Posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(result.Thread.Posts))
	}
	if got := oldHits.Load(); got != 2 {
		t.Fatalf("old host hits after second fetch = %d, want still 2", got)
	}
	if got := menuHits.Load(); got != 1 {
		t.Fatalf("menu hits after second fetch = %d, want still 1", got)
	}
	if got := newHits.Load(); got < 2 {
		t.Fatalf("new host hits = %d, want >= 2 (both fetches)", got)
	}
}

func TestFetchResolvesMoveToOysterAtNewHost(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/oyster/") {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "<HTML><BODY><font size=2><A HREF="+newSrv.URL+"/board/>板</A></font></BODY></HTML>"))
	})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	result, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Source != SourceOyster {
		t.Fatalf("source = %q, want oyster at the new host", result.Source)
	}
}

func TestFetchMoveFallsBackToBoardRedirect(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		_, _ = w.Write([]byte("<html>board top</html>"))
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/" {
			w.Header().Set("Location", newSrv.URL+"/board/")
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		http.NotFound(w, r)
	})
	// メニューはきちんとパースできるけど、この板は載せとらんのや。
	menuSrv, _ := menuServer(t, [2]string{"otherboard", "https://example.com"})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	result, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(result.Thread.Posts) != 1 {
		t.Fatalf("posts = %d, want 1 via the board-top redirect", len(result.Thread.Posts))
	}
}

func TestFetchMoveFallsBackToBoardNotice(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/" {
			// 旧ホスト上の移転告知や。別のホストにある別の板への
			// おとりリンクが先に付いとるで。
			_, _ = w.Write(toSJIS(t, `<html><body>この板は移転しました。
<a href="https://decoy.example/otherboard/">別の板</a>
<a href="`+newSrv.URL+`/board/">新しい板はこちら</a></body></html>`))
			return
		}
		http.NotFound(w, r)
	})
	menuSrv, _ := menuServer(t, [2]string{"otherboard", "https://example.com"})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	result, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(result.Thread.Posts) != 1 {
		t.Fatalf("posts = %d, want 1 via the move notice", len(result.Thread.Posts))
	}
}

func TestFetchMoveNewHostAlsoNotFound(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "<HTML><BODY><font size=2><A HREF="+newSrv.URL+"/board/>板</A></font></BODY></HTML>"))
	})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	_, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestFetchMoveMenuUnavailableFallsBackCleanly(t *testing.T) {
	cache := openTestCache(t)
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, menuHits := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL
	threadURL := oldSrv.URL + "/test/read.cgi/board/1234567890/"

	// メニュー無し、板トップの答えも無しや：従来の ErrNotFound やで。
	_, err := svc.Fetch(context.Background(), threadURL)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	// 直後の2回目の死んだスレ表示がメニューを叩き続けたら
	// あかんのや：失敗した試行はレート制限されとるで。
	_, err = svc.Fetch(context.Background(), threadURL)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("second err = %v, want ErrNotFound", err)
	}
	if got := menuHits.Load(); got != 1 {
		t.Fatalf("menu hits = %d, want 1 (failed attempts are rate-limited)", got)
	}
}

func TestFetchUnmovedThreadSkipsResolution(t *testing.T) {
	cache := openTestCache(t)
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	menuSrv, menuHits := menuServer(t, [2]string{"board", "https://example.com"})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	result, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(result.Thread.Posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(result.Thread.Posts))
	}
	if got := menuHits.Load(); got != 0 {
		t.Fatalf("menu hits = %d, want 0 (no resolution for a live thread)", got)
	}
}

func TestFetchMoveStaleMenuUsedWhenRefreshFails(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1111111111.dat" || r.URL.Path == "/board2/dat/2222222222.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	var menuDown atomic.Bool
	menuSrv, menuHits := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if menuDown.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(toSJIS(t, "<HTML><BODY><font size=2>"+
			"<A HREF="+newSrv.URL+"/board/>板1</A><br>"+
			"<A HREF="+newSrv.URL+"/board2/>板2</A></font></BODY></HTML>"))
	})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL
	// ナノ秒 TTL で全キャッシュコピーが即座に古くなるんや、
	// やから2回目の解決は更新を試みなあかん — ほんで失敗したら
	// 古いメニューにフォールバックするで。
	svc.Fetcher.MenuTTL = time.Nanosecond

	if _, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1111111111/"); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	menuDown.Store(true)
	result, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board2/2222222222/")
	if err != nil {
		t.Fatalf("second Fetch should resolve via the stale menu: %v", err)
	}
	if len(result.Thread.Posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(result.Thread.Posts))
	}
	if got := menuHits.Load(); got != 2 {
		t.Fatalf("menu hits = %d, want 2 (initial fetch + failed refresh)", got)
	}
}

func TestFetchReResolvesWhenRememberedMoveDies(t *testing.T) {
	cache := openTestCache(t)
	var midDown atomic.Bool
	midSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if !midDown.Load() && r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	newSrv, newHits := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	var boardTopMoved atomic.Bool
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/" && boardTopMoved.Load() {
			w.Header().Set("Location", newSrv.URL+"/board/")
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		http.NotFound(w, r)
	})
	// メニューは中間ホストを指し続けるんや（2回目の移転に
	// 遅れとる）；最終ホームを知っとるのは古い板トップだけや。
	menuSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "<HTML><BODY><font size=2><A HREF="+midSrv.URL+"/board/>板</A></font></BODY></HTML>"))
	})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL
	threadURL := oldSrv.URL + "/test/read.cgi/board/1234567890/"

	if _, err := svc.Fetch(context.Background(), threadURL); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}

	// 覚えたホストが死ぬんや；板は先へ移転してもうた。次の
	// 取得は死んだ記憶を忘れて、メニューの古い答え（ちょうど
	// 失敗したホスト）を拒否して、板トップを追わなあかんのや。
	midDown.Store(true)
	boardTopMoved.Store(true)
	result, err := svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if len(result.Thread.Posts) != 1 {
		t.Fatalf("posts = %d, want 1 from the final host", len(result.Thread.Posts))
	}
	if got := newHits.Load(); got < 1 {
		t.Fatalf("new host hits = %d, want >= 1", got)
	}
}

func TestFetchSubjectResolvesMove(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/subject.txt" {
			_, _ = w.Write(toSJIS(t, "1234567890.dat<>テストスレ (5)\n"))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "<HTML><BODY><font size=2><A HREF="+newSrv.URL+"/board/>板</A></font></BODY></HTML>"))
	})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	threads, err := svc.FetchSubject(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/")
	if err != nil {
		t.Fatalf("FetchSubject: %v", err)
	}
	if len(threads) != 1 || threads[0].Key != "1234567890" ||
		threads[0].Title != "テストスレ" || threads[0].Count != 5 {
		t.Fatalf("threads = %+v, want the subject from the new host", threads)
	}
}

// --- 二周目レビューで追加された回帰テストや ----------
//
// 最初の実装は、解決された新しいホームでキャッシュエントリを
// 再生して、メニューの板を名前だけでマッチさせとったんや。両方とも
// 間違いやと測定されたで（二周目レビューで発覚）；下のテストは修正された挙動を
// 固定するもんや。

// condDAT は If-Modified-Since を先に尊重して（ファイルが
// バリデータより新しくなかったら 304）、Range を次に尊重する
// （206 差分）DAT エンドポイントや — 本物の 5ch サーバが適用する
// 順番やで。
type condDAT struct {
	body atomic.Value // []byte
	lm   atomic.Value // time.Time
}

func (c *condDAT) set(body []byte, lm time.Time) {
	c.body.Store(body)
	c.lm.Store(lm)
}

func (c *condDAT) handler(w http.ResponseWriter, r *http.Request) {
	body := c.body.Load().([]byte)
	lm := c.lm.Load().(time.Time)
	if ims := r.Header.Get("If-Modified-Since"); ims != "" {
		if t, err := http.ParseTime(ims); err == nil && !lm.After(t) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Last-Modified", lm.Format(http.TimeFormat))
	if rng := r.Header.Get("Range"); rng != "" {
		var start int
		if _, err := fmt.Sscanf(rng, "bytes=%d-", &start); err == nil && start < len(body) {
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[start:])
			return
		}
	}
	_, _ = w.Write(body)
}

const reviewPost1 = "名無し<>sage<>2026/12/04(金) 20:15:30 ID:aaaa<>1つ目<>スレタイ\n"
const reviewPost2 = "名無し<>sage<>2026/12/04(金) 20:16:30 ID:bbbb<>2つ目<>スレタイ\n"

// 解決されたホームでの最初の取得は、旧ホームの
// If-Modified-Since を再生したらあかんのや：ここでは新しい
// ホームのファイルはキャッシュ済みバリデータより古いけど
// （移転中の時計ずれ / スプリットブレインや）、レスは多く
// 運んどるんや、やから IMS を尊重するサーバは偽の 304 を
// 答えて、古い1レスのキャッシュが現在のものとして出てまうで。
func TestFetchResolvedFetchIgnoresOldHomeValidators(t *testing.T) {
	cache := openTestCache(t)
	newDAT := &condDAT{}
	newDAT.set(toSJIS(t, reviewPost1+reviewPost2), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			newDAT.handler(w, r)
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, _ := menuServer(t, [2]string{"board", newSrv.URL})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL
	threadURL := oldSrv.URL + "/test/read.cgi/board/1234567890/"

	lmOld := time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := cache.Put(context.Background(), threadURL, toSJIS(t, reviewPost1), lmOld.Format(http.TimeFormat), SourceDat); err != nil {
		t.Fatalf("seed cache: %v", err)
	}

	res, err := svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(res.Thread.Posts) != 2 {
		t.Fatalf("posts = %d, want 2 from the new home (the old home's validator must not be replayed there)", len(res.Thread.Posts))
	}
}

// 旧ホームでアーカイブされたスレ（キャッシュのソース=oyster）は、
// 新しい方では現行かもしれんのや。解決のリトライは oyster の
// 近道を持ち越したらあかん：新しいホームのアーカイブ（404）から
// 始めたら、現行 DAT を丸ごと見逃してまうで。
func TestFetchResolvedFetchIgnoresOysterShortcut(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, reviewPost1))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, _ := menuServer(t, [2]string{"board", newSrv.URL})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL
	threadURL := oldSrv.URL + "/test/read.cgi/board/1234567890/"

	if err := cache.Put(context.Background(), threadURL, toSJIS(t, reviewPost1), "", SourceOyster); err != nil {
		t.Fatalf("seed cache: %v", err)
	}

	res, err := svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if res.Stale || res.Source != SourceDat || len(res.Thread.Posts) != 1 {
		t.Fatalf("result = source %q stale %v posts %d, want the live DAT at the new home", res.Source, res.Stale, len(res.Thread.Posts))
	}
}

// hostRouter は偽の公開ホスト名をローカルのテストバックエンドに
// ダイヤルするやつや。最長のホスト名サフィックスで選ぶんや、
// テストが 127.0.0.1 ポートの代わりに本物のドメインの形
// （5ch.io / 5ch.net / bbspink.com）を使えるようにな — ドメインの
// 同一性こそが、ネットワークを跨ぐ板名衝突の全問題やからや。
type hostRouter struct {
	routes map[string]string // hostname suffix → backend base URL
}

func (h hostRouter) client() *http.Client {
	suffixes := make([]string, 0, len(h.routes))
	for suffix := range h.routes {
		suffixes = append(suffixes, suffix)
	}
	sort.Slice(suffixes, func(i, j int) bool { return len(suffixes[i]) > len(suffixes[j]) })
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			for _, suffix := range suffixes {
				if strings.HasSuffix(host, suffix) {
					u, err := neturl.Parse(h.routes[suffix])
					if err != nil {
						return nil, err
					}
					var d net.Dialer
					return d.DialContext(ctx, network, u.Host)
				}
			}
			return nil, fmt.Errorf("no backend for host %s", host)
		},
	}}
}

// collisionWorld は偽ホストのバックエンドを組み立てるやつや：
// 現行の 5ch.io サーバ、死んだ 5ch.net サーバ（全部 404）、ほんで
// Host ヘッダでキー付けされた bbspink サーバ（mercury.* は死んで、
// phoebe.* が配信中）や。メニューは板 "foo" を両ネットワークに
// 載せとる（5ch.io が先）し、板 "soft" は 5ch.io にだけ載せとるで。
type collisionWorld struct {
	client  *http.Client
	menuURL string
}

func newCollisionWorld(t *testing.T) collisionWorld {
	t.Helper()
	ioSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/foo/dat/1234567890.dat" || r.URL.Path == "/soft/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, "名無し<>sage<>2026/12/04(金) 20:15:30 ID:io<>io側の本文<>スレタイ\n"))
			return
		}
		http.NotFound(w, r)
	})
	deadSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	pinkSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Host, "phoebe.") && r.URL.Path == "/foo/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, "名無し<>sage<>2026/12/04(金) 20:15:30 ID:pk<>pink側の本文<>スレタイ\n"))
			return
		}
		http.NotFound(w, r)
	})
	menuSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "<HTML><BODY><font size=2>"+
			"<A HREF=http://egg.5ch.io/foo/>ふー</A><br>"+
			"<A HREF=http://phoebe.bbspink.com/foo/>ふー(pink)</A><br>"+
			"<A HREF=http://egg.5ch.io/soft/>そふと</A>"+
			"</font></BODY></HTML>"))
	})
	router := hostRouter{routes: map[string]string{
		"menu.5ch.io":  menuSrv.URL,
		".5ch.net":     deadSrv.URL,
		".5ch.io":      ioSrv.URL,
		".bbspink.com": pinkSrv.URL,
	}}
	return collisionWorld{client: router.client(), menuURL: "http://menu.5ch.io/bbsmenu.html"}
}

func (w collisionWorld) service(t *testing.T) *Service {
	t.Helper()
	svc := NewService(openTestCache(t))
	svc.Fetcher.Client = w.client
	svc.Fetcher.MenuURL = w.menuURL
	return svc
}

// 板名が 5ch.io にも存在する保存済み BBSPINK スレは、メニューが
// 5ch.io エントリを先に載せとっても、自身のネットワーク内で
// 解決されなあかんのや：別のネットワークの板にある同じキーは
// 別のスレやからな。
func TestFetchResolvesMoveWithinOwnNetwork(t *testing.T) {
	world := newCollisionWorld(t)
	svc := world.service(t)

	res, err := svc.Fetch(context.Background(), "http://mercury.bbspink.com/test/read.cgi/foo/1234567890/")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := res.Thread.Posts[0].Body; got != "pink側の本文" {
		t.Fatalf("body = %q, want the pink thread; board-name matching crossed networks", got)
	}
}

// 鏡像や：メニューは pink エントリを先に載せて、保存済み URL は
// （死んだ）5ch.net のやつや — 解決はそれでも 5ch.io ホームに
// 着地せなあかんのや。それは net→io ドメイン移行が同じ
// ネットワークファミリーと読めることの証明にもなるで。
func TestFetchResolvesMoveWithinOwnNetworkReversed(t *testing.T) {
	ioSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/baz/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, "名無し<>sage<>2026/12/04(金) 20:15:30 ID:io<>io側の本文<>スレタイ\n"))
			return
		}
		http.NotFound(w, r)
	})
	pinkSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/baz/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, "名無し<>sage<>2026/12/04(金) 20:15:30 ID:pk<>pink側の本文<>スレタイ\n"))
			return
		}
		http.NotFound(w, r)
	})
	deadSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "<HTML><BODY><font size=2>"+
			"<A HREF=http://phoebe.bbspink.com/baz/>ばず(pink)</A><br>"+
			"<A HREF=http://egg.5ch.io/baz/>ばず</A>"+
			"</font></BODY></HTML>"))
	})
	router := hostRouter{routes: map[string]string{
		"menu.5ch.io":  menuSrv.URL,
		".5ch.net":     deadSrv.URL,
		".5ch.io":      ioSrv.URL,
		".bbspink.com": pinkSrv.URL,
	}}
	svc := NewService(openTestCache(t))
	svc.Fetcher.Client = router.client()
	svc.Fetcher.MenuURL = "http://menu.5ch.io/bbsmenu.html"

	res, err := svc.Fetch(context.Background(), "http://kila.5ch.net/test/read.cgi/baz/1234567890/")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := res.Thread.Posts[0].Body; got != "io側の本文" {
		t.Fatalf("body = %q, want the io thread despite the pink entry coming first", got)
	}
}

// メニューが板を別のネットワークにだけ載せとるときは、その
// エントリはそれでも使われるんや — ファミリー優先は優先であって、
// 厳格なフィルタやあらへん。
func TestFetchMoveFallsBackToOnlyMenuEntry(t *testing.T) {
	world := newCollisionWorld(t)
	svc := world.service(t)

	res, err := svc.Fetch(context.Background(), "http://mercury.bbspink.com/test/read.cgi/soft/1234567890/")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := res.Thread.Posts[0].Body; got != "io側の本文" {
		t.Fatalf("body = %q, want the only menu entry's thread", got)
	}
}

// 新着チェック形式の負荷や：現行の板と移転した板を跨ぐ多数の
// 並行取得やで。移転した板はちょうど1回だけ解決されて（メニュー
// 取得1回）、全取得が成功するんや。
func TestFetchConcurrentMovedBoardResolvesOnce(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/moved/dat/") {
			_, _ = w.Write(toSJIS(t, reviewPost1))
			return
		}
		http.NotFound(w, r)
	})
	liveSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/live/dat/") {
			_, _ = w.Write(toSJIS(t, reviewPost1))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, menuHits := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(toSJIS(t, "<HTML><BODY><font size=2><A HREF="+newSrv.URL+"/moved/>移転板</A></font></BODY></HTML>"))
	})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	const n = 16
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			key := fmt.Sprintf("12345678%02d", i)
			base := liveSrv.URL
			board := "live"
			if i%2 == 0 {
				base = oldSrv.URL
				board = "moved"
			}
			_, err := svc.Fetch(context.Background(), base+"/test/read.cgi/"+board+"/"+key+"/")
			errs <- err
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent fetch %d: %v", i, err)
		}
	}
	if got := menuHits.Load(); got != 1 {
		t.Fatalf("menu hits = %d, want exactly 1 for a whole run over one moved board", got)
	}
}

// WishList 04 や：メニューの場所は動的ソース（bbsmenu_url
// 設定）から来ることがあるんや。ValidMenuURL は全ての利用側が
// 設定値を信頼する前に適用する関門やで。
func TestValidMenuURL(t *testing.T) {
	for _, raw := range []string{
		"https://menu.5ch.io/bbsmenu.html",
		"http://example.com/menu.html",
		"  https://example.com/bbsmenu.html  ",
	} {
		if !ValidMenuURL(raw) {
			t.Errorf("ValidMenuURL(%q) = false, want true", raw)
		}
	}
	for _, raw := range []string{
		"",
		"   ",
		"menu.5ch.io/bbsmenu.html", // スキーム無しや
		"/bbsmenu.html",            // 相対や
		"ftp://example.com/menu",   // スキームが違うんや
		"javascript:alert(1)",      // http ですらあらへん
		"https://",                 // ホスト無しや
		"://missing-scheme",        // 絶対 URL としてパースできん
	} {
		if ValidMenuURL(raw) {
			t.Errorf("ValidMenuURL(%q) = true, want false", raw)
		}
	}
}

// WishList 06 や：板移転の解決はデフォルトメニュー (MenuURL)
// 固定や。その値が変わったら、次の解決は古いやつのキャッシュ
// コピーを出さんと新しいメニューを取得するで。
func TestFetchRelocationMenuChangeRefetches(t *testing.T) {
	cache := openTestCache(t)
	var aDown atomic.Bool
	srvA, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if !aDown.Load() && r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, "名無し<>sage<>2026/12/05(土) 08:00:00 ID:aaaa<>Aの本文<>\n"))
			return
		}
		http.NotFound(w, r)
	})
	srvB, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, "名無し<>sage<>2026/12/05(土) 08:00:00 ID:bbbb<>Bの本文<>\n"))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuA, hitsA := menuServer(t, [2]string{"board", srvA.URL})
	menuB, hitsB := menuServer(t, [2]string{"board", srvB.URL})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuA.URL
	threadURL := oldSrv.URL + "/test/read.cgi/board/1234567890/"

	result, err := svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	if len(result.Thread.Posts) != 1 || result.Thread.Posts[0].Body != "Aの本文" {
		t.Fatalf("first Fetch body = %+v, want the DAT from menu A's host", result.Thread.Posts)
	}
	if got := hitsA.Load(); got != 1 {
		t.Fatalf("menu A hits = %d, want 1", got)
	}

	// デフォルトメニューが B に変わって、メニュー A の中の板の
	// ホームが死ぬんや：覚えた移転が失敗して、再解決はメニュー B を
	// 取得せなあかん（A のキャッシュコピーを出したらあかん）し、
	// B に着地せなあかんのや。
	aDown.Store(true)
	svc.Fetcher.MenuURL = menuB.URL
	result, err = svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if len(result.Thread.Posts) != 1 || result.Thread.Posts[0].Body != "Bの本文" {
		t.Fatalf("second Fetch body = %+v, want the DAT from menu B's host", result.Thread.Posts)
	}
	if got := hitsB.Load(); got != 1 {
		t.Fatalf("menu B hits = %d, want 1 (the URL change must refetch)", got)
	}
}

// WishList 06 や：ユーザーのメニュー設定が使えん値ばっかり
// やったら無視されて、デフォルトメニュー (MenuURL) が適用
// されるんや — 壊れた設定が板ブラウザを壊すことはあらへんで。
func TestFetchMenusInvalidConfiguredFallsBack(t *testing.T) {
	cache := openTestCache(t)
	newSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	})
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, menuHits := menuServer(t, [2]string{"board", newSrv.URL})

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	sections := svc.FetchMenus(context.Background(), "not a url at all")
	if len(sections) != 1 || sections[0].Failed || sections[0].URL != menuSrv.URL {
		t.Fatalf("sections = %+v, want the default menu as fallback", sections)
	}
	_ = oldSrv
	_ = newSrv
	if got := menuHits.Load(); got != 1 {
		t.Fatalf("fallback menu hits = %d, want 1", got)
	}
}

// WishList 05 や：メニューブラウザの裏にあるカテゴリパースやで。
// フィクスチャは本物のファイルの形に従っとる：<B> カテゴリ
// ヘッダ、引用符無し HREF、混ざった非板リンク、セクションに板を
// 持たん太字の非カテゴリラベル、ほんで第2カテゴリで繰り返される
// 板（おすすめ パターン）や。
func TestParseBBSMenuCategories(t *testing.T) {
	raw := toSJIS(t, `<HTML><HEAD><TITLE>BBS MENU</TITLE></HEAD><BODY>
<font size=2>
<B>運営窓口</B><br>
<A HREF=https://www.5ch.io/>5chトップ</A><br>
<BR><B>地震</B><BR>
<A HREF=https://egg.5ch.io/namazuplus/>地震速報</A><br>
<A HREF="https://mao.5ch.io/namazu/">臨時地震</A><br>
<A HREF=https://info.5ch.io/?guide>案内</A><br>
<BR><B>おすすめ</B><BR>
<A HREF=https://egg.5ch.io/namazuplus/>地震速報</A><br>
<A HREF=https://krsw.5ch.io/umamusume/>ウマ娘</A><br>
<BR><B>BBSPINK</B><BR>
<A HREF=https://mercury.bbspink.com/eroanime/>エロアニメ</A><br>
</font>
</BODY></HTML>`)

	categories := ParseBBSMenuCategories(raw)
	if len(categories) != 3 {
		t.Fatalf("categories = %+v, want 地震/おすすめ/BBSPINK (the board-less label section dropped)", categories)
	}
	if categories[0].Name != "地震" || len(categories[0].Boards) != 2 {
		t.Fatalf("category 0 = %+v, want 地震 with 2 boards", categories[0])
	}
	first := categories[0].Boards[0]
	if first.Name != "地震速報" || first.Location.Host != "egg.5ch.io" || first.Location.Board != "namazuplus" {
		t.Fatalf("first board = %+v, want 地震速報 at egg.5ch.io/namazuplus", first)
	}
	// 繰り返された板は第2カテゴリにも載ったままやで。
	if categories[1].Name != "おすすめ" || len(categories[1].Boards) != 2 ||
		categories[1].Boards[0].Location.Board != "namazuplus" {
		t.Fatalf("category 1 = %+v, want おすすめ re-listing namazuplus", categories[1])
	}
	if categories[2].Name != "BBSPINK" || categories[2].Boards[0].Location.Host != "mercury.bbspink.com" {
		t.Fatalf("category 2 = %+v, want the BBSPINK section", categories[2])
	}
}

// WishList 05 や：FetchMenus は閲覧形式を、解決が使うのと同じ
// メニューキャッシュから出すんや — 両方で取得1回やで。
// （WishList 06: 設定が空やったらデフォルトメニュー1件が
// ちょうど1セクションを出すんや。）
func TestFetchMenuSharesMenuCache(t *testing.T) {
	cache := openTestCache(t)
	menuSrv, menuHits := menuServer(t,
		[2]string{"board", "https://egg.5ch.io"},
		[2]string{"board2", "https://mao.5ch.io"},
	)
	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	sections := svc.FetchMenus(context.Background(), "")
	if len(sections) != 1 || sections[0].Failed || sections[0].URL != menuSrv.URL {
		t.Fatalf("sections = %+v, want one loaded section for the configured menu", sections)
	}
	categories := sections[0].Categories
	if len(categories) != 1 || categories[0].Name != "テストカテゴリ" || len(categories[0].Boards) != 2 {
		t.Fatalf("categories = %+v, want the fixture's one category with 2 boards", categories)
	}
	if categories[0].Boards[1].Location.Host != "mao.5ch.io" {
		t.Fatalf("board 1 = %+v, want mao.5ch.io", categories[0].Boards[1])
	}

	if sections := svc.FetchMenus(context.Background(), ""); len(sections) != 1 || sections[0].Failed {
		t.Fatalf("second FetchMenus sections = %+v, want the cached section", sections)
	}
	if got := menuHits.Load(); got != 1 {
		t.Fatalf("menu hits = %d, want 1 (second call served from cache)", got)
	}
}

// WishList 05 や：板トップ URL は ParseBoardURL を往復するんや、
// ほんで非板 URL は拒否されるで。
func TestParseBoardURL(t *testing.T) {
	loc, ok := ParseBoardURL("https://egg.5ch.io/software/")
	if !ok || loc.Host != "egg.5ch.io" || loc.Board != "software" || loc.Scheme != "https" {
		t.Fatalf("ParseBoardURL = %+v, %v", loc, ok)
	}
	if got := loc.BoardURL(); got != "https://egg.5ch.io/software/" {
		t.Fatalf("BoardURL = %q, want the round trip", got)
	}
	if got := loc.ThreadURL("1740123456"); got != "https://egg.5ch.io/test/read.cgi/software/1740123456/" {
		t.Fatalf("ThreadURL = %q, want the canonical read.cgi form", got)
	}
	for _, raw := range []string{
		"",
		"https://egg.5ch.io/",
		"https://egg.5ch.io/test/read.cgi/software/1740123456/",
		"https://menu.5ch.io/bbsmenu.html",
		"ftp://egg.5ch.io/software/",
		"not a url",
	} {
		if _, ok := ParseBoardURL(raw); ok {
			t.Errorf("ParseBoardURL(%q) = ok, want rejected", raw)
		}
	}
}
