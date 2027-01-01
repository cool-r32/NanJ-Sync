package dat

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/japanese"
)

func encodeSJISForTest(t *testing.T, s string) []byte {
	t.Helper()
	b, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encode sjis: %v", err)
	}
	return b
}

func encodeEUCJPForTest(t *testing.T, s string) []byte {
	t.Helper()
	b, err := japanese.EUCJP.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encode euc-jp: %v", err)
	}
	return b
}

func TestParseSearchQuery(t *testing.T) {
	trimmed, terms, err := ParseSearchQuery("  \u3000  \t ")
	if err != nil || trimmed != "" || len(terms) != 0 {
		t.Fatalf("blank query = (%q, %v, %v), want empty", trimmed, terms, err)
	}

	trimmed, terms, err = ParseSearchQuery("  Ｐａｒｔ23　part２３\tﾜｯﾁｮｲ  ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(terms) != 2 || terms[0] != "part23" || terms[1] != "ワッチョイ" {
		t.Fatalf("terms = %v, want [part23 ワッチョイ]", terms)
	}

	longQ := strings.Repeat("あ", MaxSearchQueryRunes+1)
	if _, _, err := ParseSearchQuery(longQ); err != ErrSearchQueryTooLong {
		t.Fatalf("long query err = %v, want ErrSearchQueryTooLong", err)
	}

	exactMax := strings.Repeat("あ", MaxSearchQueryRunes)
	if _, _, err := ParseSearchQuery(exactMax); err != nil {
		t.Fatalf("exact max query err = %v, want nil", err)
	}

	tooMany := "1 2 3 4 5 6 7 8 9"
	if _, _, err := ParseSearchQuery(tooMany); err != ErrSearchTooManyTerms {
		t.Fatalf("too many terms err = %v, want ErrSearchTooManyTerms", err)
	}

	exactTerms := "a b c d e f g h"
	if _, got, err := ParseSearchQuery(exactTerms); err != nil || len(got) != 8 {
		t.Fatalf("exact 8 terms = (%v, %v), want 8 terms nil err", got, err)
	}
}

func TestHighlightSearchHTMLFoldingAndOffsets(t *testing.T) {
	// 半角濁点結合（ｶﾞ ↔ ガ）でハイライト範囲がずれないこと。
	got := HighlightSearchHTML("テストｶﾞﾁ勢やで", []string{"ガチ"})
	want := "テスト<mark>ｶﾞﾁ</mark>勢やで"
	if got != want {
		t.Fatalf("halfwidth voiced highlight = %q, want %q", got, want)
	}

	_, terms, err := ParseSearchQuery("ｶﾞﾁ パン part23")
	if err != nil {
		t.Fatalf("ParseSearchQuery: %v", err)
	}
	got = HighlightSearchHTML("ガチ勢とﾊﾟﾝとＰａｒｔ２３", terms)
	want = "<mark>ガチ</mark>勢と<mark>ﾊﾟﾝ</mark>と<mark>Ｐａｒｔ２３</mark>"
	if got != want {
		t.Fatalf("mixed folding highlight = %q, want %q", got, want)
	}

	// HTML/script インジェクションが完全にエスケープされ <mark> 以外が出ないこと。
	got = HighlightSearchHTML(`<script>alert("x")</script> テスト`, []string{"alert", "テスト"})
	want = `&lt;script&gt;<mark>alert</mark>(&#34;x&#34;)&lt;/script&gt; <mark>テスト</mark>`
	if got != want {
		t.Fatalf("escaped highlight = %q, want %q", got, want)
	}
}

func TestBuildSearchSnippetHTMLWindow(t *testing.T) {
	prefix := strings.Repeat("前", 50)
	suffix := strings.Repeat("後", 100)
	body := prefix + " ﾜｯﾁｮｲ " + suffix
	got := BuildSearchSnippetHTML(body, []string{"ワッチョイ"})
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Fatalf("expected leading and trailing ellipsis, got %q", got)
	}
	if !strings.Contains(got, "<mark>ﾜｯﾁｮｲ</mark>") {
		t.Fatalf("expected <mark>ﾜｯﾁｮｲ</mark> in snippet, got %q", got)
	}

	// 一致なし（タイトル/名前のみ一致時）は先頭 100 文字抜粋。
	longPlain := strings.Repeat("あ", 120)
	fallback := BuildSearchSnippetHTML(longPlain, []string{"存在しない"})
	if !strings.HasSuffix(fallback, "…") || strings.HasPrefix(fallback, "…") {
		t.Fatalf("fallback ellipsis mismatch: %q", fallback)
	}
	if len([]rune(strings.TrimSuffix(fallback, "…"))) != 100 {
		t.Fatalf("fallback rune len = %d, want 100", len([]rune(strings.TrimSuffix(fallback, "…"))))
	}
}

func TestSearchThreadRulesAndEncodings(t *testing.T) {
	// 5ch Shift_JIS DAT
	rawDAT := "<b>名無しさん</b> </b>◆AbCdEf12<b><>sage<>2026/12/31(木) 12:00:00.00 ID:aaaa1111<> 最初のｶﾞﾁ本文やで <>野球ニュース Part23\n" +
		"名無しさん<>sage<>2026/12/31(木) 12:01:00.00 ID:bbbb2222<> 関係ないレス <>\n" +
		"<b>ワイ</b><>sage<>2026/12/31(木) 12:02:00.00 ID:cccc3333<> <script>x</script> 阪神優勝 <>\n" +
		"名無しさん<>sage<>2026/12/31(木) 12:03:00.00 ID:dddd4444<> 2件目 阪神 <>\n" +
		"名無しさん<>sage<>2026/12/31(木) 12:04:00.00 ID:eeee5555<> 3件目 阪神 <>\n" +
		"名無しさん<>sage<>2026/12/31(木) 12:05:00.00 ID:ffff6666<> 4件目 阪神 <>\n"
	th, err := ParseCachedEntry(Entry{
		URL:    "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000001/",
		Body:   encodeSJISForTest(t, rawDAT),
		Source: SourceDat,
	})
	if err != nil {
		t.Fatalf("ParseCachedEntry dat: %v", err)
	}

	// スレタイ語 + 本文語のクロス AND。
	_, terms, err := ParseSearchQuery("part23 ガチ")
	if err != nil {
		t.Fatalf("ParseSearchQuery: %v", err)
	}
	m := SearchThread(th, "", terms, nil, 3)
	if !m.Matched || m.TitleOnly || m.PostHitCount != 1 || len(m.Excerpts) != 1 || m.Excerpts[0].Number != 1 {
		t.Fatalf("cross AND match = %+v", m)
	}

	// トリップ検索（名前欄）。
	_, tripTerms, _ := ParseSearchQuery("◆abcdef12")
	tm := SearchThread(th, "", tripTerms, nil, 3)
	if !tm.Matched || tm.PostHitCount != 1 || !strings.Contains(tm.Excerpts[0].AuthorHTML, "<mark>◆AbCdEf12</mark>") {
		t.Fatalf("trip match = %+v", tm)
	}

	// スレタイのみ一致 → TitleOnly で 1 件だけ（全 6 レスにならない）。
	_, titleTerms, _ := ParseSearchQuery("野球ニュース")
	tt := SearchThread(th, "", titleTerms, nil, 3)
	if !tt.Matched || !tt.TitleOnly || tt.PostHitCount != 0 || len(tt.Excerpts) != 1 || tt.Excerpts[0].Number != 1 {
		t.Fatalf("title-only match = %+v", tt)
	}

	// #res1 が NG 対象ならスレタイのみ一致も除外。
	ttHidden := SearchThread(th, "", titleTerms, func(p Post) bool { return p.Number == 1 }, 3)
	if ttHidden.Matched {
		t.Fatalf("title-only should be excluded when #res1 is hidden, got %+v", ttHidden)
	}

	// 同一スレ 4 件ヒット → 抜粋 3 件、PostHitCount = 4。
	_, multiTerms, _ := ParseSearchQuery("阪神")
	mm := SearchThread(th, "", multiTerms, nil, 3)
	if !mm.Matched || mm.PostHitCount != 4 || len(mm.Excerpts) != 3 {
		t.Fatalf("multi hit match = %+v", mm)
	}
	if strings.Contains(mm.Excerpts[0].SnippetHTML, "<script>") {
		t.Fatalf("raw script tag leaked in snippet: %q", mm.Excerpts[0].SnippetHTML)
	}

	// したらば EUC-JP。
	rawSTB := "1<>名無し<>sage<>2026/12/31(木) 13:00:00<> したらばのﾜｯﾁｮｲ検証やで <>したらばスレタイ<>ID:shita111\n"
	sth, err := ParseCachedEntry(Entry{
		URL:    "https://jbbs.shitaraba.net/bbs/read.cgi/sports/12345/1700000002/",
		Body:   encodeEUCJPForTest(t, rawSTB),
		Source: SourceRawmode,
	})
	if err != nil {
		t.Fatalf("ParseCachedEntry shitaraba: %v", err)
	}
	_, stbTerms, _ := ParseSearchQuery("ワッチョイ")
	sm := SearchThread(sth, "", stbTerms, nil, 3)
	if !sm.Matched || sm.PostHitCount != 1 || !strings.Contains(sm.Excerpts[0].SnippetHTML, "<mark>ﾜｯﾁｮｲ</mark>") {
		t.Fatalf("shitaraba match = %+v", sm)
	}
}

func TestScanRawByURLsDoesNotUpdateLastUsedAtAndSupportsEncryptedCache(t *testing.T) {
	run := func(t *testing.T, key []byte) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "dat_cache.db")
		cache, err := OpenCacheWithKey(path, key)
		if err != nil {
			t.Fatalf("OpenCacheWithKey: %v", err)
		}
		t.Cleanup(func() { _ = cache.Close() })

		ctx := context.Background()
		urls := make([]string, 0, 70)
		for i := 0; i < 70; i++ {
			u := fmt.Sprintf("https://eagle.5ch.io/test/read.cgi/livejupiter/%d/", 1700000000+i)
			urls = append(urls, u)
			if err := cache.Put(ctx, u, []byte(fmt.Sprintf("body-%d", i)), "", SourceDat); err != nil {
				t.Fatalf("Put %d: %v", i, err)
			}
		}
		const fixedTime = "2026-01-01T00:00:00.000000000Z"
		if _, err := cache.db.ExecContext(ctx, `UPDATE dat_cache SET last_used_at = ?`, fixedTime); err != nil {
			t.Fatalf("set fixed last_used_at: %v", err)
		}

		// 重複・空文字込みで 64 件超を走査する。
		queryURLs := append([]string{"", urls[0]}, urls...)
		seen := make(map[string]bool)
		if err := cache.ScanRawByURLs(ctx, queryURLs, func(e Entry) error {
			if seen[e.URL] {
				t.Fatalf("duplicate callback for %s", e.URL)
			}
			seen[e.URL] = true
			return nil
		}); err != nil {
			t.Fatalf("ScanRawByURLs: %v", err)
		}
		if len(seen) != 70 {
			t.Fatalf("scanned count = %d, want 70", len(seen))
		}

		// 全行の last_used_at が 1 文字も変わっていないこと。
		rows, err := cache.db.QueryContext(ctx, `SELECT url, last_used_at FROM dat_cache`)
		if err != nil {
			t.Fatalf("query last_used_at: %v", err)
		}
		defer rows.Close()
		for rows.Next() {
			var u, ts string
			if err := rows.Scan(&u, &ts); err != nil {
				t.Fatalf("scan: %v", err)
			}
			if ts != fixedTime {
				t.Fatalf("last_used_at mutated for %s: got %q, want %q", u, ts, fixedTime)
			}
		}

		// ErrStopScan で早期打ち切りできること。
		stoppedCount := 0
		if err := cache.ScanRawByURLs(ctx, urls, func(Entry) error {
			stoppedCount++
			if stoppedCount == 3 {
				return ErrStopScan
			}
			return nil
		}); err != nil {
			t.Fatalf("ScanRawByURLs stop: %v", err)
		}
		if stoppedCount != 3 {
			t.Fatalf("stoppedCount = %d, want 3", stoppedCount)
		}
	}

	t.Run("plain", func(t *testing.T) { run(t, nil) })
	t.Run("encrypted", func(t *testing.T) {
		key := make([]byte, 32)
		for i := range key {
			key[i] = byte(i + 1)
		}
		run(t, key)
	})
}

func TestCachedMenuBoardSetNoNetwork(t *testing.T) {
	svc := NewService(nil)
	// キャッシュが空なら nil を返し、ネットワークへは触らない。
	if got := svc.CachedMenuBoardSet(""); got != nil {
		t.Fatalf("empty cache = %v, want nil", got)
	}
	// メモリキャッシュに投入済みの板だけが返る。
	svc.Fetcher.menus = map[string]*menuCacheEntry{
		DefaultMenuURL: {
			boards: map[string][]Location{
				"news": {{Scheme: "https", Host: "asahi.5ch.io", Board: "news"}},
			},
		},
	}
	got := svc.CachedMenuBoardSet("")
	if !got[BoardKey("asahi.5ch.io", "news")] {
		t.Fatalf("expected asahi.5ch.io/news in cached set, got %v", got)
	}
}
