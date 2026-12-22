package dat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRenderBodyInternalLinks(t *testing.T) {
	cur := Location{
		Scheme: "https",
		Host:   "egg.5ch.io",
		Board:  "software",
		Key:    "1740123456",
	}
	opts := RenderOptions{
		InternalLinks: true,
		CurrentThread: cur,
		AllowedBoards: map[string]bool{
			BoardKey("bbs.example.org", "customboard"): true,
		},
	}

	t.Run("other 5ch thread URLs become internal /thread links", func(t *testing.T) {
		other := "https://egg.5ch.io/test/read.cgi/software/1740000001/"
		wantHref := "/thread?url=" + url.QueryEscape(other)
		// プレーンテキスト URL
		out := RenderBodyWithOptions("前スレ "+other, opts)
		if !strings.Contains(out, `<a href="`+wantHref+`">`+other+`</a>`) {
			t.Errorf("plain other thread = %q, want href %q", out, wantHref)
		}
		if strings.Contains(out, `target="_blank"`) {
			t.Errorf("internal thread link must not open in blank target: %q", out)
		}

		// /l50 サフィックス付き URL は正規スレ URL に正規化されるで
		withSuffix := other + "l50"
		outSuffix := RenderBodyWithOptions(withSuffix, opts)
		if !strings.Contains(outSuffix, `<a href="`+wantHref+`">`+withSuffix+`</a>`) {
			t.Errorf("other thread with /l50 = %q, want href %q", outSuffix, wantHref)
		}

		// 他スレ宛の read.cgi + レス番号リンクは #resN ではなく /thread?url=...#resN に是正されるで
		withPostNum := other + "45"
		wantPostHref := wantHref + "#res45"
		outAnchor := RenderBodyWithOptions(`<a href="`+withPostNum+`">>>45</a>`, opts)
		if !strings.Contains(outAnchor, `<a href="`+wantPostHref+`">&gt;&gt;45</a>`) {
			t.Errorf("other thread post anchor = %q, want href %q", outAnchor, wantPostHref)
		}
		outPlainNum := RenderBodyWithOptions(withPostNum, opts)
		if !strings.Contains(outPlainNum, `<a href="`+wantPostHref+`">`+withPostNum+`</a>`) {
			t.Errorf("other thread plain post URL = %q, want href %q", outPlainNum, wantPostHref)
		}
	})

	t.Run("target board URLs become internal /board links", func(t *testing.T) {
		// 5ch 系板 URL
		board5ch := "https://egg.5ch.io/software/"
		want5ch := "/board?boardurl=" + url.QueryEscape(board5ch)
		out := RenderBodyWithOptions("板はこちら "+board5ch, opts)
		if !strings.Contains(out, `<a href="`+want5ch+`">`+board5ch+`</a>`) {
			t.Errorf("5ch board link = %q, want href %q", out, want5ch)
		}
		if strings.Contains(out, `target="_blank"`) {
			t.Errorf("internal board link must not have target=_blank: %q", out)
		}

		// bbspink 板 URL
		boardPink := "https://mercury.bbspink.com/pinkcafe/"
		wantPink := "/board?boardurl=" + url.QueryEscape(boardPink)
		outPink := RenderBodyWithOptions(boardPink, opts)
		if !strings.Contains(outPink, `<a href="`+wantPink+`">`) {
			t.Errorf("bbspink board link = %q, want href %q", outPink, wantPink)
		}

		// 設定済み BBS MENU に含まれるカスタム板と、その板のスレ
		customBoard := "https://bbs.example.org/customboard/"
		wantCustomBoard := "/board?boardurl=" + url.QueryEscape(customBoard)
		outCustomBoard := RenderBodyWithOptions(customBoard, opts)
		if !strings.Contains(outCustomBoard, `<a href="`+wantCustomBoard+`">`) {
			t.Errorf("custom menu board link = %q, want href %q", outCustomBoard, wantCustomBoard)
		}
		customThread := "https://bbs.example.org/test/read.cgi/customboard/1700000001/"
		wantCustomThread := "/thread?url=" + url.QueryEscape(customThread)
		outCustomThread := RenderBodyWithOptions(customThread, opts)
		if !strings.Contains(outCustomThread, `<a href="`+wantCustomThread+`">`) {
			t.Errorf("custom menu thread link = %q, want href %q", outCustomThread, wantCustomThread)
		}
	})

	t.Run("non-target hosts and external URLs stay external", func(t *testing.T) {
		externals := []string{
			"https://example.org/releases/latest",
			"https://example.com/docs/",
			"https://evil.5ch.xyz/software/",
			"https://evil.5ch.xyz/test/read.cgi/software/1740123456/",
			"https://bbs.example.org/otherboard/",
			"https://jbbs.shitaraba.net/computer/44649/",
			"https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/",
		}
		for _, u := range externals {
			out := RenderBodyWithOptions(u, opts)
			if !strings.Contains(out, `href="`+u+`"`) || !strings.Contains(out, `target="_blank"`) {
				t.Errorf("external URL %q should remain external, got %q", u, out)
			}
			if strings.Contains(out, `href="/thread?`) || strings.Contains(out, `href="/board?`) {
				t.Errorf("external URL %q must not become internal, got %q", u, out)
			}
		}
	})

	t.Run("headless URLs convert identically while keeping original text", func(t *testing.T) {
		rawThread := "ttps://egg.5ch.io/test/read.cgi/software/1740000002/"
		wantThread := "/thread?url=" + url.QueryEscape("https://egg.5ch.io/test/read.cgi/software/1740000002/")
		out := RenderBodyWithOptions("前スレ "+rawThread, opts)
		if !strings.Contains(out, `<a href="`+wantThread+`">`+rawThread+`</a>`) {
			t.Errorf("headless thread URL = %q, want href %q with text %q", out, wantThread, rawThread)
		}

		rawBoard := "ttp://egg.5ch.io/software/"
		wantBoard := "/board?boardurl=" + url.QueryEscape("http://egg.5ch.io/software/")
		outBoard := RenderBodyWithOptions(rawBoard, opts)
		if !strings.Contains(outBoard, `<a href="`+wantBoard+`">`+rawBoard+`</a>`) {
			t.Errorf("headless board URL = %q, want href %q with text %q", outBoard, wantBoard, rawBoard)
		}
	})

	t.Run("in-thread anchors and self-thread links work properly", func(t *testing.T) {
		// >>N は従来どおり #resN
		out := RenderBodyWithOptions("&gt;&gt;12 同意", opts)
		if !strings.Contains(out, `<a href="#res12">&gt;&gt;12</a>`) {
			t.Errorf(">>12 anchor broken: %q", out)
		}

		// 自スレ宛の相対 read.cgi + レス番号は #resN
		outRelSelf := RenderBodyWithOptions(`<a href="../test/read.cgi/software/1740123456/45">&gt;&gt;45</a>`, opts)
		if !strings.Contains(outRelSelf, `<a href="#res45">&gt;&gt;45</a>`) {
			t.Errorf("relative self read.cgi anchor = %q, want #res45", outRelSelf)
		}

		// 他スレ宛の相対 read.cgi + レス番号は /thread?url=...#resN
		wantRelOther := "/thread?url=" + url.QueryEscape("https://egg.5ch.io/test/read.cgi/software/1740000099/") + "#res12"
		outRelOther := RenderBodyWithOptions(`<a href="../test/read.cgi/software/1740000099/12">&gt;&gt;12</a>`, opts)
		if !strings.Contains(outRelOther, `<a href="`+wantRelOther+`">&gt;&gt;12</a>`) {
			t.Errorf("relative other read.cgi anchor = %q, want %q", outRelOther, wantRelOther)
		}

		// 5ch スレ表示中にしたらば相対形式が混入した場合は #resN に誤変換せえへん
		outRelShitaraba := RenderBodyWithOptions(`<a href="../bbs/read.cgi/computer/44649/1504256668/12">他掲示板レス12</a>`, opts)
		if strings.Contains(outRelShitaraba, `href="#res12"`) {
			t.Errorf("shitaraba relative anchor inside 5ch thread must not become #res12: %q", outRelShitaraba)
		}

		// 自スレ宛の絶対 read.cgi + レス番号は #resN
		outAbsSelf := RenderBodyWithOptions(`<a href="https://egg.5ch.io/test/read.cgi/software/1740123456/33">&gt;&gt;33</a>`, opts)
		if !strings.Contains(outAbsSelf, `<a href="#res33">&gt;&gt;33</a>`) {
			t.Errorf("absolute self read.cgi anchor = %q, want #res33", outAbsSelf)
		}

		// 自スレ宛（レス番号なし）は自スレ先頭への内部リンク
		selfURL := "https://egg.5ch.io/test/read.cgi/software/1740123456/"
		wantSelfTop := "/thread?url=" + url.QueryEscape(selfURL) + "#top"
		outSelfTop := RenderBodyWithOptions(selfURL, opts)
		if !strings.Contains(outSelfTop, `<a href="`+wantSelfTop+`">`+selfURL+`</a>`) {
			t.Errorf("self thread without post number = %q, want %q", outSelfTop, wantSelfTop)
		}
	})

	t.Run("SignThreadLink attaches sig query before fragment", func(t *testing.T) {
		signedOpts := opts
		signedOpts.SignThreadLink = func(u string) string { return "sig123" }
		other := "https://egg.5ch.io/test/read.cgi/software/1740000001/"
		out := RenderBodyWithOptions(other+"45", signedOpts)
		want := `/thread?url=` + url.QueryEscape(other) + `&amp;sig=sig123#res45`
		if !strings.Contains(out, `href="`+want+`"`) {
			t.Errorf("signed post link = %q, want href %q", out, want)
		}
		selfURL := "https://egg.5ch.io/test/read.cgi/software/1740123456/"
		outSelf := RenderBodyWithOptions(selfURL, signedOpts)
		wantSelf := `/thread?url=` + url.QueryEscape(selfURL) + `&amp;sig=sig123#top`
		if !strings.Contains(outSelf, `href="`+wantSelf+`"`) {
			t.Errorf("signed self link = %q, want href %q", outSelf, wantSelf)
		}
	})
}

func TestFetcherMenuBoardSetUsesCache(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write(toSJIS(t, `<B>カスタム</B><A HREF="https://bbs.example.org/customboard/">カスタム板</A>`))
	}))
	defer srv.Close()

	svc := &Service{
		Fetcher: &Fetcher{
			Client: srv.Client(),
		},
	}

	first := svc.MenuBoardSet(context.Background(), srv.URL)
	if !first[BoardKey("bbs.example.org", "customboard")] {
		t.Fatalf("first MenuBoardSet missing customboard: %+v", first)
	}
	second := svc.MenuBoardSet(context.Background(), srv.URL)
	if !second[BoardKey("bbs.example.org", "customboard")] {
		t.Fatalf("second MenuBoardSet missing customboard: %+v", second)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("menu HTTP hits = %d, want 1 (must reuse Fetcher cache)", got)
	}
}
