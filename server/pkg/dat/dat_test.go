package dat

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
)

func toSJIS(t *testing.T, s string) []byte {
	t.Helper()
	out, _, err := transform.String(japanese.ShiftJIS.NewEncoder(), s)
	if err != nil {
		t.Fatalf("encode sjis: %v", err)
	}
	return []byte(out)
}

func TestParseThreadURLAndDatURLs(t *testing.T) {
	loc, ok := ParseThreadURL("https://egg.5ch.io/test/read.cgi/software/1740123456/")
	if !ok {
		t.Fatal("ParseThreadURL should succeed for a read.cgi URL")
	}
	if loc.Board != "software" || loc.Key != "1740123456" {
		t.Fatalf("loc = %+v, want board software / key 1740123456", loc)
	}
	if got := loc.DatURL(); got != "https://egg.5ch.io/software/dat/1740123456.dat" {
		t.Fatalf("DatURL = %q", got)
	}
	if got := loc.OysterURL(); got != "https://egg.5ch.io/software/oyster/1740/1740123456.dat" {
		t.Fatalf("OysterURL = %q", got)
	}

	if _, ok := ParseThreadURL("https://example.com/not-a-thread"); ok {
		t.Fatal("ParseThreadURL should fail for a non read.cgi URL")
	}
	if _, ok := ParseThreadURL("not a url"); ok {
		t.Fatal("ParseThreadURL should fail for garbage")
	}
}

func TestParseExtractsTitleAndPosts(t *testing.T) {
	raw := toSJIS(t, "名無しさん<>sage<>2026/12/03(木) 20:15:30.25 ID:AbCdEfGh<>1行目です<>テストスレタイ\n"+
		"名無しさん<><>2026/12/03(木) 20:16:01.00 ID:XyZ12345<>2行目<br>続きです<>\n"+
		"あぼーん<><>あぼーん<>あぼーん<>\n")

	thread := Parse(raw)
	if thread.Title != "テストスレタイ" {
		t.Fatalf("title = %q, want テストスレタイ", thread.Title)
	}
	if len(thread.Posts) != 3 {
		t.Fatalf("posts = %d, want 3", len(thread.Posts))
	}
	if thread.Posts[0].Body != "1行目です" {
		t.Fatalf("post1 body = %q", thread.Posts[0].Body)
	}
	if thread.Posts[1].Body != "2行目<br>続きです" {
		t.Fatalf("post2 body = %q", thread.Posts[1].Body)
	}
	if thread.Posts[1].Number != 2 {
		t.Fatalf("post2 number = %d, want 2", thread.Posts[1].Number)
	}
	if thread.Posts[2].Name != "あぼーん" {
		t.Fatalf("post3 name = %q, want あぼーん", thread.Posts[2].Name)
	}
	if got := CountPosts(raw); got != 3 {
		t.Fatalf("CountPosts = %d, want 3", got)
	}
}

func TestDecodeSJISToleratesMachineDependentChars(t *testing.T) {
	// 髙（hashigodaka）は古典的な MS932 機種依存文字や。
	raw := toSJIS(t, "髙橋さん")
	if got := DecodeSJIS(raw); got != "髙橋さん" {
		t.Fatalf("DecodeSJIS = %q, want 髙橋さん", got)
	}
	// おかしなバイト列がデコードを失敗させたらあかんのや。
	if got := DecodeSJIS([]byte{0x82, 0x20, 0x82}); strings.Contains(got, "\x00") {
		t.Fatalf("DecodeSJIS produced NUL for invalid input: %q", got)
	}
}

func TestRenderBodyEscapesScriptAndEventHandlers(t *testing.T) {
	out := RenderBody(`<script>alert(1)</script>`)
	if strings.Contains(out, "<script>") {
		t.Fatalf("script tag survived: %s", out)
	}
	if !strings.Contains(out, "&lt;script&gt;") {
		t.Fatalf("script tag should be escaped: %s", out)
	}

	out = RenderBody(`<img src=x onerror=alert(1)>`)
	if strings.Contains(out, "<img") {
		t.Fatalf("img tag survived: %s", out)
	}
}

func TestRenderBodyKeepsBreaksAndAnchors(t *testing.T) {
	out := RenderBody("1行目<br>2行目 >>123 参照")
	if !strings.Contains(out, "1行目<br>2行目") {
		t.Fatalf("br should pass through: %s", out)
	}
	if !strings.Contains(out, `<a href="#res123">&gt;&gt;123</a>`) {
		t.Fatalf("anchor should become an in-thread jump: %s", out)
	}
}

func TestRenderBodyReadcgiAnchorBecomesJump(t *testing.T) {
	out := RenderBody(`<a href="../test/read.cgi/board/1234567890/45">>>45</a>`)
	if !strings.Contains(out, `<a href="#res45">`) {
		t.Fatalf("read.cgi anchor should become #res45: %s", out)
	}
}

func TestRenderBodyDropsUnsafeHref(t *testing.T) {
	out := RenderBody(`<a href="javascript:alert(1)">click</a>`)
	if strings.Contains(out, "javascript:") || strings.Contains(out, "<a href") {
		t.Fatalf("javascript href should be dropped: %s", out)
	}
	if !strings.Contains(out, "click") {
		t.Fatalf("link text should remain: %s", out)
	}
}

func TestRenderBodyLinkifiesURLs(t *testing.T) {
	out := RenderBody("see https://example.com/page?a=1&b=2 end")
	if !strings.Contains(out, `<a href="https://example.com/page?a=1&amp;b=2"`) {
		t.Fatalf("URL should be linkified with escaped query: %s", out)
	}
}

func TestRenderBodyLinkifiesHeadlessURLs(t *testing.T) {
	// WishList 09 や：先頭の "h" 無しで打たれた URL もリンク化
	// されるんや。見えるテキストは書かれたまま正確に残るで；
	// "h" を復元するのは href だけや（ttps は https に復元される）。
	cases := []struct {
		body string
		want string
	}{
		{"see ttp://example.com/page end",
			`<a href="http://example.com/page" rel="noopener noreferrer" target="_blank">ttp://example.com/page</a>`},
		{"see tp://example.com/page end",
			`<a href="http://example.com/page" rel="noopener noreferrer" target="_blank">tp://example.com/page</a>`},
		{"see ttps://example.com/page end",
			`<a href="https://example.com/page" rel="noopener noreferrer" target="_blank">ttps://example.com/page</a>`},
		// クエリは生き残るで。完全な URL のやつと同じ方法でエスケープされるんや。
		{"ttp://example.com/?a=1&b=2",
			`<a href="http://example.com/?a=1&amp;b=2" rel="noopener noreferrer" target="_blank">ttp://example.com/?a=1&amp;b=2</a>`},
		// 文の句読点はリンクの外に残るで。完全な URL に対するのと
		// まったく同じや。
		{"これ ttp://example.com/page。",
			`<a href="http://example.com/page" rel="noopener noreferrer" target="_blank">ttp://example.com/page</a>。`},
		{"（ttp://example.com/page）",
			`<a href="http://example.com/page" rel="noopener noreferrer" target="_blank">ttp://example.com/page</a>）`},
	}
	for _, tc := range cases {
		if out := RenderBody(tc.body); !strings.Contains(out, tc.want) {
			t.Errorf("RenderBody(%q) = %q, want it to contain %q", tc.body, out, tc.want)
		}
	}

	// 完全な http URL はそれでも自身の最初の文字でマッチするんや：
	// アンカー1つ、本物の href、ほんでその真ん中から切り出された
	// 入れ子の頭無しマッチはあらへん。
	out := RenderBody("see http://example.com/page end")
	want := `<a href="http://example.com/page" rel="noopener noreferrer" target="_blank">http://example.com/page</a>`
	if !strings.Contains(out, want) {
		t.Fatalf("full URL should linkify as before: %s", out)
	}
	if strings.Count(out, "<a ") != 1 {
		t.Fatalf("full URL should produce exactly one anchor: %s", out)
	}

	// 頭無し URL と完全な URL は1つの本文に共存するんや、ほんで
	// その隣にある >>N アンカーはそれでもジャンプリンクになるで。
	out = RenderBody("&gt;&gt;12 ttp://example.com/a と https://example.com/b")
	for _, want := range []string{
		`<a href="#res12">&gt;&gt;12</a>`,
		`<a href="http://example.com/a" rel="noopener noreferrer" target="_blank">ttp://example.com/a</a>`,
		`<a href="https://example.com/b" rel="noopener noreferrer" target="_blank">https://example.com/b</a>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("mixed body missing %q: %s", want, out)
		}
	}
}

func TestRenderBodyHandlesBBSEscapedText(t *testing.T) {
	// 本物の DAT 本文は投稿者テキストを BBS が既に HTML
	// エスケープした状態で保存しとる：投稿者の ">>123" は
	// "&gt;&gt;123" として届くんや。表示はそいつを ">>123" と
	// 表示するジャンプリンクに変えなあかん、リテラルテキスト
	// "&gt;&gt;123" を見せたらあかんのや。
	out := RenderBody("テスト &gt;&gt;123 です")
	if !strings.Contains(out, `<a href="#res123">&gt;&gt;123</a>`) {
		t.Fatalf("stored anchor should become an in-thread jump: %s", out)
	}
	if strings.Contains(out, "&amp;gt;") {
		t.Fatalf("anchor was double-escaped: %s", out)
	}

	// 投稿者が打った "<script>" は "&lt;script&gt;" として届くんや：
	// テキスト "<script>" として表示されなあかん、生きとるタグとしては
	// 絶対にあかん。
	out = RenderBody(`&lt;script&gt;alert(1)&lt;/script&gt;`)
	if strings.Contains(out, "<script>") {
		t.Fatalf("script tag survived: %s", out)
	}
	if !strings.Contains(out, "&lt;script&gt;") {
		t.Fatalf("stored script text should display as text: %s", out)
	}

	// 保存されたエンティティは投稿者が打った文字に往復するんや：
	// "&amp;" は "&" と表示されて、"&gt;" をリテラルに打った
	// 投稿者（"&amp;gt;" として保存される）はそれでも "&gt;" を
	// 見るで。
	out = RenderBody("a &amp; b &gt; c")
	if out != "a &amp; b &gt; c" {
		t.Fatalf("stored entities should round-trip: %s", out)
	}
	out = RenderBody("&amp;gt;")
	if out != "&amp;gt;" {
		t.Fatalf("poster-typed entity should stay literal: %s", out)
	}

	// エスケープされたクエリで保存された URL は、生のやつと
	// 同じ方法でリンク化されるんや。
	out = RenderBody("see https://example.com/page?a=1&amp;b=2 end")
	if !strings.Contains(out, `<a href="https://example.com/page?a=1&amp;b=2"`) {
		t.Fatalf("stored URL should linkify with escaped query: %s", out)
	}

	// 内側テキストがエスケープされて保存された read.cgi アンカーは、
	// それでも ">>45" と表示するジャンプになるんや。
	out = RenderBody(`<a href="../test/read.cgi/board/1234567890/45">&gt;&gt;45</a>`)
	if !strings.Contains(out, `<a href="#res45">`) || !strings.Contains(out, "&gt;&gt;45") {
		t.Fatalf("read.cgi anchor with stored inner text: %s", out)
	}
	if strings.Contains(out, "&amp;gt;") {
		t.Fatalf("inner anchor text was double-escaped: %s", out)
	}
}

func TestRenderNameFormatsBBSDecorations(t *testing.T) {
	// 本番で見られた形や：長い投稿者名、板の太字ラッピングから
	// 残った迷子の "</b>"、緑のログインレベル span、ワッチョイ
	// サフィックス、ほんで絶対に閉じられへん末尾の "<b>" や。
	// 迷子の閉じは落とされて、閉じられとらんタグは最後に閉じられるんや；
	// それ以外は全部 read.cgi が見せるように表示されるで。
	in := `今、天王星のwiki見てきたら軌道傾斜角(i) が0.774°だった</b> <span style="color:green;">警備員[Lv.0][新芽]</span><b> </b>(ﾜｯﾁｮｲ 97a8-IhGB)<b>`
	want := `今、天王星のwiki見てきたら軌道傾斜角(i) が0.774°だった <span style="color:green">警備員[Lv.0][新芽]</span><b> </b>(ﾜｯﾁｮｲ 97a8-IhGB)<b></b>`
	if out := RenderName(in); out != want {
		t.Fatalf("RenderName =\n%s\nwant:\n%s", out, want)
	}
}

func TestRenderNameAllowsPlainFormattingTags(t *testing.T) {
	// 本番で見られた2番目の形や：板は投稿者テキストの後に空の
	// <small></small>（CSS バッジのプレースホルダ）を追加するんや。
	// そいつは通って何も無いものとして表示されるから、名前は
	// 打たれたとおり正確に表示されるで。
	in := `今、天王星のwiki見てきたら軌道傾斜角(i) が0.774°だった <small></small> (ﾜｯﾁｮｲ cfb0-dN/i)`
	if out := RenderName(in); out != in {
		t.Fatalf("RenderName =\n%s\nwant unchanged:\n%s", out, in)
	}

	cases := map[string]string{
		// プレーンな書式タグは通るで。
		`<small>小</small>`: `<small>小</small>`,
		`<i>斜</i>`:         `<i>斜</i>`,
		`<u>下線</u>`:        `<u>下線</u>`,
		`<s>取消</s>`:        `<s>取消</s>`,
		// <small> の中のテキストは保持されるんや、ほんで色装飾との
		// 入れ子は両方向で動くで。
		`<small><span style="color:green">警備員</span></small>`: `<small><span style="color:green">警備員</span></small>`,
		`<span style="color:red"><small>x</small></span>`:     `<span style="color:red"><small>x</small></span>`,
		// 属性を運ぶ書式タグはホワイトリストに入っとらん：属性付き
		// <b> と同じく、開きタグはテキストとして出されて、その閉じは
		// 迷子になって落ちるんや。
		`<small class="badge">x</small>`: `&lt;small class=&#34;badge&#34;&gt;x`,
		`<i onclick="alert(1)">x</i>`:    `&lt;i onclick=&#34;alert(1)&#34;&gt;x`,
		// 閉じられとらんタグは最後に閉じられるんや、ほんで入れ子が
		// おかしい閉じは他のホワイトリスト入りのタグと同じく
		// バランスを取り直すで。
		`<small>小`:            `<small>小</small>`,
		`<small><b>x</small>`: `<small><b>x</b></small>`,
	}
	for in, want := range cases {
		if out := RenderName(in); out != want {
			t.Errorf("RenderName(%q) = %q, want %q", in, out, want)
		}
	}
}

func TestRenderNamePlainNamesUnchanged(t *testing.T) {
	for _, in := range []string{
		"名無しさん＠お腹いっぱい。",
		"名無しさん",
		"あぼーん",
		"fusianasan",
		"",
	} {
		if out := RenderName(in); out != in {
			t.Fatalf("RenderName(%q) = %q, want unchanged", in, out)
		}
	}
	// 保存されたエンティティは本文テキストとまったく同じように
	// 往復するんや：投稿者の ">"（"&gt;" として保存）は ">" と
	// 表示されるで。
	if out := RenderName("名無し &gt; テスト &amp; 例"); out != "名無し &gt; テスト &amp; 例" {
		t.Fatalf("stored entities should round-trip: %s", out)
	}
	// 投稿者が打ったタグは "&lt;b&gt;" として保存されて届くんや。
	// テキストのままでおらなあかん、生きとるマークアップになったら
	// 絶対にあかん。
	if out := RenderName("&lt;b&gt;太字&lt;/b&gt;"); out != "&lt;b&gt;太字&lt;/b&gt;" {
		t.Fatalf("poster-typed tag should stay text: %s", out)
	}
}

func TestRenderNameNeutralisesXSS(t *testing.T) {
	cases := []struct {
		in     string
		banned string
	}{
		{`<script>alert(1)</script>`, "<script>"},
		{`<img src=x onerror=alert(1)>`, "<img"},
		{`<a href="javascript:alert(1)">click</a>`, "<a href"},
		{`<span style="color:expression(alert(1))">x</span>`, "<span"},
		{`<span style="color:red;background:url(javascript:alert(1))">x</span>`, "javascript:"},
		{`<span style="color:red" onclick="alert(1)">x</span>`, "onclick"},
		{`<font color="red" onmouseover="alert(1)">x</font>`, "onmouseover"},
		{`<font color="&quot;&gt;&lt;script&gt;alert(1)">x</font>`, "<script>"},
		{`<span style="color&#58;red">x</span>`, "<span"},
	}
	for _, tc := range cases {
		out := RenderName(tc.in)
		if strings.Contains(out, tc.banned) {
			t.Errorf("RenderName(%q) = %q, must not contain %q", tc.in, out, tc.banned)
		}
	}
	// 敵対的なタグを落としても、そのテキストは保持されるんや。
	if out := RenderName(`<a href="javascript:alert(1)">click</a>`); !strings.Contains(out, "click") {
		t.Fatalf("link text should remain: %s", out)
	}
	// 敵対的な余分な属性を運ぶ有効な span は、正規化された色
	// だけを持って通るで。
	out := RenderName(`<span style="color:red" onclick="alert(1)">x</span>`)
	if out != `<span style="color:red">x</span>` {
		t.Fatalf("span should be re-emitted with the color only: %s", out)
	}
}

func TestRenderNameRepairsBrokenTags(t *testing.T) {
	cases := map[string]string{
		// 閉じられとらんタグは最後に閉じられるんや。
		`<b>太字`:                      `<b>太字</b>`,
		`<span style="color:blue">x`: `<span style="color:blue">x</span>`,
		// 入れ子がおかしい閉じは、その内側で開かれたタグのバランスを取り直すで。
		`<b><span style="color:red">x</b>y`: `<b><span style="color:red">x</span></b>y`,
		// 迷子の閉じタグは落とされるんや。
		`前</span>後`: `前後`,
		`</b>名前`:    `名前`,
		// 有効な色の無い span/font はタグを落とすけど、テキストは
		// 保持するで。
		`<span class="badge">x</span>`:            `x`,
		`<font size="4">x</font>`:                 `x`,
		`<span style="font-weight:bold">x</span>`: `x`,
	}
	for in, want := range cases {
		if out := RenderName(in); out != want {
			t.Errorf("RenderName(%q) = %q, want %q", in, out, want)
		}
	}
}

func TestRenderNameNormalisesColors(t *testing.T) {
	cases := map[string]string{
		`<font color="#FF0000">x</font>`:                   `<font color="#ff0000">x</font>`,
		`<font color=red>x</font>`:                         `<font color="red">x</font>`,
		`<span style="COLOR: RGB(255, 0, 0);">x</span>`:    `<span style="color:rgb(255,0,0)">x</span>`,
		`<span style='color:#00FF00'>x</span>`:             `<span style="color:#00ff00">x</span>`,
		`<span style="color: rgba(1, 2, 3, 0.5)">x</span>`: `<span style="color:rgba(1,2,3,0.5)">x</span>`,
	}
	for in, want := range cases {
		if out := RenderName(in); out != want {
			t.Errorf("RenderName(%q) = %q, want %q", in, out, want)
		}
	}
	// 範囲外か不正な形式の色はタグを落とすで。
	for _, in := range []string{
		`<font color="rgb(999,0,0)">x</font>`,
		`<span style="color:rgb(999,0,0)">x</span>`,
		`<span style="color:#12345">x</span>`,
		`<span style="color:red;">x</span><span style="color:">y</span>`,
	} {
		out := RenderName(in)
		if strings.Contains(out, "rgb(999") || strings.Contains(out, "#12345") || strings.Contains(out, `style="color:"`) {
			t.Errorf("RenderName(%q) = %q, invalid color should not pass", in, out)
		}
	}
}

func TestMergeDelta(t *testing.T) {
	cached := []byte("line1\nline2\n")
	merged, ok := mergeDelta(cached, []byte("\nline3\n"))
	if !ok {
		t.Fatal("mergeDelta should accept a newline-led delta")
	}
	if string(merged) != "line1\nline2\nline3\n" {
		t.Fatalf("merged = %q", merged)
	}

	if _, ok := mergeDelta(cached, []byte("xline3\n")); ok {
		t.Fatal("mergeDelta should reject a delta not starting with newline")
	}
	if _, ok := mergeDelta([]byte("line1\npartial"), []byte("\nmore\n")); ok {
		t.Fatal("mergeDelta should reject a cache that does not end with newline")
	}
	if _, ok := mergeDelta(cached, nil); ok {
		t.Fatal("mergeDelta should reject an empty delta")
	}
}

func openTestCache(t *testing.T) *Cache {
	t.Helper()
	cache, err := OpenCache(filepath.Join(t.TempDir(), "dat_cache.db"))
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	return cache
}

// datTestServer は差し替え可能なハンドラから DAT コンテンツを
// 配信して、最後のリクエストのヘッダを記録するやつや。
func datTestServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *http.Request) {
	t.Helper()
	var lastReq *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastReq = r
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, lastReq
}

func TestFetchFullThenDelta(t *testing.T) {
	cache := openTestCache(t)
	thread := "名無し<>sage<>2026/12/03(木) 20:15:30 ID:aaaa<>first<>タイトル\n"
	extra := "名無し<><>2026/12/03(木) 20:16:30 ID:bbbb<>second<>\n"
	full := toSJIS(t, thread+extra)
	first := toSJIS(t, thread)

	var mode string
	srv, _ := datTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/board/dat/1234567890.dat") {
			http.NotFound(w, r)
			return
		}
		switch mode {
		case "full":
			w.Header().Set("Last-Modified", "Thu, 03 Dec 2026 11:15:30 GMT")
			_, _ = w.Write(first)
		case "delta":
			if !strings.HasPrefix(r.Header.Get("Range"), "bytes=") {
				t.Error("delta fetch should send a Range header")
			}
			w.WriteHeader(http.StatusPartialContent)
			// 差分は最後のキャッシュバイト（改行）から始まるんや。
			_, _ = w.Write(full[len(first)-1:])
		}
	})

	svc := NewService(cache)
	svc.Fetcher.Client = srv.Client()
	threadURL := srv.URL + "/test/read.cgi/board/1234567890/"

	mode = "full"
	result, err := svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	if len(result.Thread.Posts) != 1 || result.Thread.Title != "タイトル" {
		t.Fatalf("first result = %+v", result.Thread)
	}

	mode = "delta"
	result, err = svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if len(result.Thread.Posts) != 2 {
		t.Fatalf("posts after delta = %d, want 2", len(result.Thread.Posts))
	}
	if result.Thread.Posts[1].Body != "second" {
		t.Fatalf("second post body = %q", result.Thread.Posts[1].Body)
	}
}

func TestFetchServesStaleCacheOnServerError(t *testing.T) {
	cache := openTestCache(t)
	thread := "名無し<>sage<>2026/12/03(木) 20:15:30 ID:aaaa<>first<>タイトル\n"
	first := toSJIS(t, thread)

	var fail bool
	srv, _ := datTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/board/dat/1234567890.dat") {
			http.NotFound(w, r)
			return
		}
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Last-Modified", "Thu, 03 Dec 2026 11:15:30 GMT")
		_, _ = w.Write(first)
	})

	svc := NewService(cache)
	svc.Fetcher.Client = srv.Client()
	threadURL := srv.URL + "/test/read.cgi/board/1234567890/"

	if _, err := svc.Fetch(context.Background(), threadURL); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}

	fail = true
	result, err := svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("second Fetch should serve the stale cache, got error: %v", err)
	}
	if !result.Stale || !result.FromCache {
		t.Fatalf("result = %+v, want Stale FromCache", result)
	}
	if len(result.Thread.Posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(result.Thread.Posts))
	}
}

func TestFetchNotModifiedServesCache(t *testing.T) {
	cache := openTestCache(t)
	srv, _ := datTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Modified-Since") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Last-Modified", "Thu, 03 Dec 2026 11:15:30 GMT")
		_, _ = w.Write(toSJIS(t, "名無し<><>2026/12/03(木) 20:15:30 ID:aaaa<>body<>題\n"))
	})

	svc := NewService(cache)
	svc.Fetcher.Client = srv.Client()
	threadURL := srv.URL + "/test/read.cgi/board/1234567890/"

	if _, err := svc.Fetch(context.Background(), threadURL); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	result, err := svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !result.FromCache {
		t.Fatal("second Fetch should be served from cache after a 304")
	}
	if len(result.Thread.Posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(result.Thread.Posts))
	}
}

func TestFetchFallsBackToOyster(t *testing.T) {
	cache := openTestCache(t)
	srv, _ := datTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/oyster/") {
			_, _ = w.Write(toSJIS(t, "名無し<><>2026/12/03(木) 20:15:30 ID:aaaa<>archived<>過去スレ\n"))
			return
		}
		http.NotFound(w, r)
	})

	svc := NewService(cache)
	svc.Fetcher.Client = srv.Client()
	result, err := svc.Fetch(context.Background(), srv.URL+"/test/read.cgi/board/1234567890/")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Source != SourceOyster {
		t.Fatalf("source = %q, want oyster", result.Source)
	}
	if result.Thread.Title != "過去スレ" {
		t.Fatalf("title = %q, want 過去スレ", result.Thread.Title)
	}
}

func TestFetchForbiddenAndNotFound(t *testing.T) {
	cache := openTestCache(t)
	srv, _ := datTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/dat/") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		http.NotFound(w, r)
	})

	svc := NewService(cache)
	svc.Fetcher.Client = srv.Client()
	_, err := svc.Fetch(context.Background(), srv.URL+"/test/read.cgi/board/1234567890/")
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}

	srv2, _ := datTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	svc2 := NewService(cache)
	svc2.Fetcher.Client = srv2.Client()
	_, err = svc2.Fetch(context.Background(), srv2.URL+"/test/read.cgi/board/1234567890/")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestFetchBadDeltaRefetchesFull(t *testing.T) {
	cache := openTestCache(t)
	first := toSJIS(t, "名無し<><>2026/12/03(木) 20:15:30 ID:aaaa<>first<>題\n")
	regenerated := toSJIS(t, "名無し<><>2026/12/03(木) 21:15:30 ID:cccc<>regen<>題2\n")

	var mode string
	srv, _ := datTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "full":
			_, _ = w.Write(first)
		case "bad-delta":
			if r.Header.Get("Range") != "" {
				// 改行で始まらん差分は拒否されなあかんのや；クライアントは
				// ほしたら Range 無しで取り直すで。
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write([]byte("XXXX"))
				return
			}
			_, _ = w.Write(regenerated)
		}
	})

	svc := NewService(cache)
	svc.Fetcher.Client = srv.Client()
	threadURL := srv.URL + "/test/read.cgi/board/1234567890/"

	mode = "full"
	if _, err := svc.Fetch(context.Background(), threadURL); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	mode = "bad-delta"
	result, err := svc.Fetch(context.Background(), threadURL)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if len(result.Thread.Posts) != 1 || result.Thread.Posts[0].Body != "regen" {
		t.Fatalf("result after bad delta = %+v, want the regenerated DAT", result.Thread)
	}
}
