package dat

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"testing"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
)

// toEUCJP はフィクスチャ文字列を JBBS が実際に配信する方法で
// エンコードするやつや。したらば フィクスチャは toSJIS を使ったら
// あかんのや：SJIS バイト列では、本物の EUC-JP ワイヤ形式が画面で
// 文字化けしとるのにテストはかつて通ってたんや（ASCII 区切りは
// どっちみちデコードできるから、壊れたのは日本語テキストだけや —
// ユーザーが見るもんとまったく同じや）。
func toEUCJP(t *testing.T, s string) []byte {
	t.Helper()
	out, _, err := transform.String(japanese.EUCJP.NewEncoder(), s)
	if err != nil {
		t.Fatalf("encode euc-jp: %v", err)
	}
	return []byte(out)
}

const shitarabaThreadURL = "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"

// shitarabaFixture は本物のワイヤ形式の rawmode.cgi 応答や：
// 1行に1レス、"<>" 区切りの7フィールド（番号、名前、メール、日付、
// 本文、タイトル、ID）やで。レス3は削除されとるから、板自身の
// 番号付けには欠番があるんや；レス5の本文自体が "<>" を含んどるで。
func shitarabaFixture(t *testing.T) []byte {
	t.Helper()
	return toEUCJP(t, "1<>名無しさん<>sage<>2024/09/01(日) 10:00:00<>スレ立て本文です<>したらばテストスレ<>AbCdEfGh\n"+
		"2<>名無しさん<><>2024/09/01(日) 10:01:00<>>>1 ありがとう<><>XyZ12345\n"+
		"4<>名無しさん<><>2024/09/01(日) 10:03:00<>3は削除済みで欠番です<>\n"+
		"5<>名無しさん<><>2024/09/01(日) 10:04:00<>区切り<>を含む本文<><>\n")
}

func TestParseShitarabaURL(t *testing.T) {
	loc, ok := ParseShitarabaURL(shitarabaThreadURL)
	if !ok {
		t.Fatal("ParseShitarabaURL should succeed for a JBBS read.cgi URL")
	}
	if loc.Category != "computer" || loc.Board != "44649" || loc.Key != "1504256668" {
		t.Fatalf("loc = %+v, want computer/44649/1504256668", loc)
	}
	if got := loc.RawmodeURL(); got != "https://jbbs.shitaraba.net/bbs/rawmode.cgi/computer/44649/1504256668/" {
		t.Fatalf("RawmodeURL = %q", got)
	}
	if got := loc.SubjectURL(); got != "https://jbbs.shitaraba.net/computer/44649/subject.txt" {
		t.Fatalf("SubjectURL = %q", got)
	}
	if got := loc.ThreadURL("1504300000"); got != "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504300000/" {
		t.Fatalf("ThreadURL = %q", got)
	}
	if got, ok := ShitarabaThreadURL(shitarabaThreadURL, "1504300000"); !ok || got != "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504300000/" {
		t.Fatalf("ShitarabaThreadURL = %q, ok=%v", got, ok)
	}
	if !IsShitarabaURL(shitarabaThreadURL) {
		t.Fatal("IsShitarabaURL should be true for the fixture URL")
	}

	// キーの後の末尾の表示サフィックスは許容されるんや。5ch 形式と
	// 同じやで。
	if _, ok := ParseShitarabaURL(shitarabaThreadURL + "l50"); !ok {
		t.Fatal("ParseShitarabaURL should tolerate a view suffix")
	}

	for _, bad := range []string{
		// 5ch 形式や（5ch ホストでも JBBS ホストでも同じや）。
		"https://egg.5ch.io/test/read.cgi/software/1740123456/",
		"https://jbbs.shitaraba.net/bbs/read.cgi/software/1740123456/",
		// 別のホストにあるずれた形は したらば やあらへん。
		"https://example.com/bbs/read.cgi/computer/44649/1504256668/",
		// 板 id とキーは数字でなあかんのや。
		"https://jbbs.shitaraba.net/bbs/read.cgi/computer/abcde/1504256668/",
		"https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/notakey/",
		// キーセグメントが欠けとるんや。
		"https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/",
		"https://example.com/not-a-thread",
		"not a url",
	} {
		if _, ok := ParseShitarabaURL(bad); ok {
			t.Fatalf("ParseShitarabaURL(%q) should fail", bad)
		}
		if IsShitarabaURL(bad) {
			t.Fatalf("IsShitarabaURL(%q) should be false", bad)
		}
	}
	if _, ok := ShitarabaThreadURL("https://egg.5ch.io/test/read.cgi/software/1740123456/", "1740999999"); ok {
		t.Fatal("ShitarabaThreadURL should fail for a 5ch source URL")
	}
	if _, ok := ShitarabaThreadURL(shitarabaThreadURL, ""); ok {
		t.Fatal("ShitarabaThreadURL should fail for an empty key")
	}
}

func TestParseShitaraba(t *testing.T) {
	thread := ParseShitaraba(shitarabaFixture(t))

	if thread.Title != "したらばテストスレ" {
		t.Fatalf("title = %q, want the post-1 title slot", thread.Title)
	}
	if len(thread.Posts) != 4 {
		t.Fatalf("posts = %d, want 4 (post 3 deleted): %+v", len(thread.Posts), thread.Posts)
	}
	// 番号は板自身のやつ（各行の最初のフィールド）や、位置や
	// あらへん：削除されたレス3が欠番を残すんや、ほんでレス番号
	// 単位の総数は最後の番号、5 や — 板の subject.txt が件数として
	// 報告するのと同じ 5 やで。位置で番号付けしたら、パイプラインに
	// 総数 4 を渡して、ChMate の Count/Read と単位が混ざってまうで。
	wantNumbers := []int{1, 2, 4, 5}
	for i, post := range thread.Posts {
		if post.Number != wantNumbers[i] {
			t.Fatalf("posts[%d].Number = %d, want %d (the board's own number)", i, post.Number, wantNumbers[i])
		}
	}
	if got := thread.LastPostNumber(); got != 5 {
		t.Fatalf("LastPostNumber = %d, want 5", got)
	}
	// ID スロットは日付に " ID:xxx" として折り込まれるんや。5ch DAT が
	// 運んでビューアが表示する形やで。
	if thread.Posts[0].Date != "2024/09/01(日) 10:00:00 ID:AbCdEfGh" {
		t.Fatalf("post 1 date = %q, want the ID folded in", thread.Posts[0].Date)
	}
	if thread.Posts[0].Name != "名無しさん" || thread.Posts[0].Mail != "sage" || thread.Posts[0].Body != "スレ立て本文です" {
		t.Fatalf("post 1 = %+v", thread.Posts[0])
	}
	// アンカーはツリービルダーのために手付かずで生き残るんや。
	if thread.Posts[1].Body != ">>1 ありがとう" {
		t.Fatalf("post 2 body = %q", thread.Posts[1].Body)
	}
	if thread.Posts[1].Date != "2024/09/01(日) 10:01:00 ID:XyZ12345" {
		t.Fatalf("post 2 date = %q", thread.Posts[1].Date)
	}
	// 空の ID スロットは日付をそのままにするんや。
	if thread.Posts[2].Date != "2024/09/01(日) 10:03:00" || thread.Posts[2].Body != "3は削除済みで欠番です" {
		t.Fatalf("post 3 (board no. 4) = %+v, want no ID appended", thread.Posts[2])
	}
	// 本文の中の "<>" は再結合されるんや；タイトルと ID なのは
	// 末尾の2スロットだけやで。
	if thread.Posts[3].Body != "区切り<>を含む本文" {
		t.Fatalf("post 4 (board no. 5) body = %q, want the inner <> kept", thread.Posts[3].Body)
	}
}

func TestParseShitarabaSkipsBrokenLines(t *testing.T) {
	raw := toEUCJP(t, "ERROR のような行\n"+
		"x<>名前<>メール<>日付<>本文<>タイトル<>ID\n"+
		"0<>名前<>メール<>日付<>本文<>タイトル<>ID\n"+
		"7<>名前だけ\n"+
		"8<>名前<>メール<>日付<>本文のみ\n")
	thread := ParseShitaraba(raw)
	// 正常な形式の行だけが生き残るんや、自身の板番号（8）を
	// 保持してな：番号が位置に付け直されることはあらへん。
	if len(thread.Posts) != 1 || thread.Posts[0].Number != 8 || thread.Posts[0].Body != "本文のみ" {
		t.Fatalf("posts = %+v, want only the well-formed line, with its own number 8", thread.Posts)
	}
	if thread.Title != "" {
		t.Fatalf("title = %q, want empty (no post 1)", thread.Title)
	}
}

// hostRewriteTransport はリクエストをテストサーバのアドレスに
// 書き換えるやつや、取得テストが本物の jbbs.shitaraba.net URL
// （ParseShitarabaURL が受け入れる唯一のホスト）をローカルモックに
// 対して使えるようにな。テストが本物の したらば に届くことは
// 絶対にあらへん。
type hostRewriteTransport struct {
	target *neturl.URL
	base   http.RoundTripper
}

func (t hostRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = t.target.Scheme
	clone.URL.Host = t.target.Host
	return t.base.RoundTrip(clone)
}

func shitarabaService(t *testing.T, cache *Cache, handler http.HandlerFunc) *Service {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	target, err := neturl.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse test server URL: %v", err)
	}
	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{Transport: hostRewriteTransport{target: target, base: http.DefaultTransport}}
	return svc
}

func TestFetchShitaraba(t *testing.T) {
	cache := openTestCache(t)
	var requests int
	var lastPath, lastUA, lastRange, lastIMS string
	svc := shitarabaService(t, cache, func(w http.ResponseWriter, r *http.Request) {
		requests++
		lastPath, lastUA = r.URL.Path, r.Header.Get("User-Agent")
		lastRange, lastIMS = r.Header.Get("Range"), r.Header.Get("If-Modified-Since")
		_, _ = w.Write(shitarabaFixture(t))
	})

	result, err := svc.Fetch(context.Background(), shitarabaThreadURL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if lastPath != "/bbs/rawmode.cgi/computer/44649/1504256668/" {
		t.Fatalf("request path = %q, want the rawmode.cgi URL", lastPath)
	}
	if lastUA != DefaultUserAgent {
		t.Fatalf("User-Agent = %q, want the Monazilla default", lastUA)
	}
	if result.Source != SourceRawmode || result.FromCache || result.Stale {
		t.Fatalf("result source/cache = %q/%v/%v, want rawmode/false/false", result.Source, result.FromCache, result.Stale)
	}
	if result.Thread.Title != "したらばテストスレ" || len(result.Thread.Posts) != 4 {
		t.Fatalf("thread = %+v", result.Thread)
	}

	// rawmode には差分形式があらへん：2回目の取得はもう1回の
	// 完全な無条件 GET や（Range 無し、If-Modified-Since 無し）、
	// キャッシュが温まっとってもな。
	if _, err := svc.Fetch(context.Background(), shitarabaThreadURL); err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want 2 (one full GET per fetch)", requests)
	}
	if lastRange != "" || lastIMS != "" {
		t.Fatalf("second fetch sent validators (Range=%q, IMS=%q), want none", lastRange, lastIMS)
	}
}

func TestFetchShitarabaServesStaleCacheOnError(t *testing.T) {
	cache := openTestCache(t)
	fail := false
	svc := shitarabaService(t, cache, func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(shitarabaFixture(t))
	})

	if _, err := svc.Fetch(context.Background(), shitarabaThreadURL); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	fail = true
	result, err := svc.Fetch(context.Background(), shitarabaThreadURL)
	if err != nil {
		t.Fatalf("second Fetch should serve the cache, got %v", err)
	}
	if !result.Stale || !result.FromCache || len(result.Thread.Posts) != 4 {
		t.Fatalf("result = stale %v, fromCache %v, posts %d; want true/true/4", result.Stale, result.FromCache, len(result.Thread.Posts))
	}
}

func TestFetchShitarabaErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"error body thread", http.StatusOK, "ERROR:THREAD NOT FOUND", ErrNotFound},
		{"error body storage", http.StatusOK, "ERROR:STORAGE IN", ErrNotFound},
		{"error body board", http.StatusOK, "ERROR:BBS NOT FOUND", ErrNotFound},
		{"status 404", http.StatusNotFound, "", ErrNotFound},
		{"status 403", http.StatusForbidden, "", ErrForbidden},
	} {
		svc := shitarabaService(t, nil, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write(toEUCJP(t, tc.body))
		})
		_, err := svc.Fetch(context.Background(), shitarabaThreadURL)
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestParseShitarabaSubject(t *testing.T) {
	// 本物の JBBS ワイヤ形式や："{key}.cgi,{title}({count})" —
	// カンマ区切り、.cgi サフィックス、件数の前に空白無しやで。
	// （5ch の "{key}.dat<>{title} ({count})" 形式はここでは
	// スレ0件にパースされるんや、逆も同じや。）
	raw := toEUCJP(t, "1504256668.cgi,したらばテストスレ(5)\n"+
		"1504300000.cgi,カンマ,入りタイトル(12)\n"+
		"1504400000.cgi,括弧(その2)入りの話(34)\n"+
		"1504500000.cgi,件数なしスレ\n"+
		"壊れた行\n"+
		"abc.cgi,数字でないキー(3)\n")
	threads := ParseShitarabaSubject(raw)
	if len(threads) != 4 {
		t.Fatalf("threads = %d, want 4: %+v", len(threads), threads)
	}
	if threads[0].Key != "1504256668" || threads[0].Title != "したらばテストスレ" || threads[0].Count != 5 {
		t.Fatalf("threads[0] = %+v", threads[0])
	}
	// タイトル内のカンマは生き残るんや：分割は最初のカンマだけやで。
	if threads[1].Title != "カンマ,入りタイトル" || threads[1].Count != 12 {
		t.Fatalf("threads[1] = %+v", threads[1])
	}
	// タイトル内の括弧は生き残るんや：件数は ")" で終わる行の
	// 最後の "(" から来るで。
	if threads[2].Title != "括弧(その2)入りの話" || threads[2].Count != 34 {
		t.Fatalf("threads[2] = %+v", threads[2])
	}
	// 末尾の件数が無いんや：Count は 0（不明）のまま、タイトルは丸ごとや。
	if threads[3].Title != "件数なしスレ" || threads[3].Count != 0 {
		t.Fatalf("threads[3] = %+v", threads[3])
	}
	// 5ch 形式は JBBS 入力やあらへん。
	if got := ParseShitarabaSubject(toEUCJP(t, "1504256668.dat<>したらばテストスレ (5)\n")); len(got) != 0 {
		t.Fatalf("5ch-form line parsed as %d threads, want 0", len(got))
	}
}

func TestFetchShitarabaSubject(t *testing.T) {
	body := toEUCJP(t, "1504256668.cgi,したらばテストスレ(5)\n1504300000.cgi,二つ目のスレ(12)\n")
	var gotPath string
	svc := shitarabaService(t, nil, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write(body)
	})

	loc, ok := ParseShitarabaURL(shitarabaThreadURL)
	if !ok {
		t.Fatal("ParseShitarabaURL should succeed")
	}
	threads, err := FetchShitarabaSubject(context.Background(), svc.Fetcher.Client, "", loc)
	if err != nil {
		t.Fatalf("FetchShitarabaSubject: %v", err)
	}
	if gotPath != "/computer/44649/subject.txt" {
		t.Fatalf("request path = %q, want /computer/44649/subject.txt", gotPath)
	}
	if len(threads) != 2 || threads[0].Key != "1504256668" || threads[0].Title != "したらばテストスレ" || threads[0].Count != 5 {
		t.Fatalf("threads = %+v", threads)
	}

	// サービスのエントリポイントは したらば URL を同じ取得に
	// 振り分けるんや（板ページが呼ぶのはこれや）。
	threads, err = svc.FetchSubject(context.Background(), shitarabaThreadURL)
	if err != nil {
		t.Fatalf("Service.FetchSubject: %v", err)
	}
	if len(threads) != 2 || threads[1].Key != "1504300000" || threads[1].Count != 12 {
		t.Fatalf("threads = %+v", threads)
	}
	if gotPath != "/computer/44649/subject.txt" {
		t.Fatalf("service request path = %q, want the したらば subject.txt", gotPath)
	}

	// 5ch URL はそれでも 5ch の導出を通るんや（ほんで非スレ URL は
	// それでもそこで失敗するで）。
	if _, err := svc.FetchSubject(context.Background(), "https://example.com/not-a-thread"); err == nil ||
		!strings.Contains(err.Error(), "cannot derive board") {
		t.Fatalf("FetchSubject(bad URL) err = %v, want the cannot-derive-board error", err)
	}
}
