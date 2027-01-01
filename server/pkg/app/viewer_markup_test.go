package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
	"golang.org/x/text/encoding/japanese"
)

func markupTestResult() *dat.Result {
	return &dat.Result{
		Thread: &dat.Thread{
			Title: "マークアップテストスレ",
			Posts: []dat.Post{
				{
					Number: 1,
					Name:   "名無しさん",
					Mail:   "sage",
					Date:   "2027/01/01(金) 08:00:00 ID:slot0001",
					Body:   `回すで<br><hr>【スロット】 <mark>777 大当たり</mark> <font color="red"><b>JACKPOT</b></font> <small>補助</small> <u>下線</u> <s>取消</s>`,
				},
				{
					Number: 2,
					Name:   "名無しさん",
					Mail:   "",
					Date:   "2027/01/01(金) 08:01:00 ID:dong0002",
					Body:   `&gt;&gt;1<br><hr><font color="blue">どんぐり大砲</font> <img src="sssp://img.5ch.io/ico/test.gif"><script>alert(1)</script>`,
				},
				{
					Number: 3,
					Name:   "名無しさん",
					Mail:   "",
					Date:   "2027/01/01(金) 08:02:00 ID:ngxx0003",
					Body:   `NG対象ワード入り <mark>隠される強調</mark><hr>下段`,
				},
			},
		},
		Source: dat.SourceDat,
	}
}

func TestViewerRendersSafeBodyMarkupAndCSS(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: markupTestResult()}
	seedViewerThread(t, srv)

	ctx := context.Background()
	// HTML タグ名や属性値（hr/mark/font/red/bbs-mark）に対する NG ワードが
	// 可視テキストに含まれないレスを誤ってあぼーんしないこと。
	for _, w := range []string{"hr", "mark", "font", "red", "bbs-mark"} {
		if err := st.AddNGRule(ctx, "user", store.NGRuleKindWord, w); err != nil {
			t.Fatalf("AddNGRule(%s): %v", w, err)
		}
	}
	if err := st.AddNGRule(ctx, "user", store.NGRuleKindWord, "NG対象ワード"); err != nil {
		t.Fatalf("AddNGRule NG対象ワード: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	for _, want := range []string{
		`回すで<br><hr>【スロット】 <mark class="bbs-mark">777 大当たり</mark> <font color="red"><b>JACKPOT</b></font> <small>補助</small> <u>下線</u> <s>取消</s>`,
		`<font color="blue">どんぐり大砲</font>`,
		`.post-body hr {`,
		`.post-body mark.bbs-mark {`,
		`.post-body mark.bbs-mark mark {`,
		`.post-body mark.bbs-mark mark.current {`,
		`1件あぼーんしたで`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("viewer body missing %q", want)
		}
	}
	for _, banned := range []string{
		`<img src="sssp://`,
		`<script>alert(1)</script>`,
	} {
		if strings.Contains(body, banned) {
			t.Errorf("viewer body must not contain live %q", banned)
		}
	}
	// レス 3 は hidden div 内に隔離される。
	if !strings.Contains(body, `<div class="aboon-content" hidden>`) || !strings.Contains(body, `<mark class="bbs-mark">隠される強調</mark>`) {
		t.Errorf("NG post markup should remain isolated inside hidden aboon-content")
	}
}

func TestSearchSnippetRemainsPlainTextForMarkupBodies(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	cache, err := dat.OpenCache(filepath.Join(t.TempDir(), "dat_cache.db"))
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	srv := New(config.Config{User: "alice", Password: "pass", DailyLimit: 99}, st)
	srv.dat = dat.NewService(cache)

	ctx := context.Background()
	u := "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000999/"
	if _, err := st.AddThread(ctx, "alice", u, "スロットスレ", "★", 1); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	rawUTF8 := "名無し<>sage<>2027/01/01(金) 08:00:00 ID:slot0001<>回すで<br><hr><mark>777</mark> <font color=\"red\">大当たり</font><>スロットスレ\n"
	rawSJIS, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte(rawUTF8))
	if err != nil {
		t.Fatalf("sjis encode: %v", err)
	}
	if err := cache.Put(ctx, u, rawSJIS, "", dat.SourceDat); err != nil {
		t.Fatalf("cache.Put: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/search?q="+url.QueryEscape("大当たり"), nil)
	attachSessionFor(t, srv, req, "alice")
	rec := httptest.NewRecorder()
	srv.handleSearchPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("search status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<mark>大当たり</mark>") {
		t.Fatalf("search snippet missing highlighted term: %s", body)
	}
	if strings.Contains(body, `class="bbs-mark"`) || strings.Contains(body, "<font") {
		t.Fatalf("search snippet must remain plain text without BBS markup tags")
	}
	// 抜粋 <blockquote/div class="snippet"> に <hr> が入っていないこと。
	if idx := strings.Index(body, `<mark>大当たり</mark>`); idx >= 0 {
		start := idx - 120
		if start < 0 {
			start = 0
		}
		window := body[start : idx+80]
		if strings.Contains(window, "<hr") {
			t.Fatalf("search snippet window contains raw <hr>: %q", window)
		}
	}
}
