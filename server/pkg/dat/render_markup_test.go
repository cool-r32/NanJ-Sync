package dat

import (
	"strings"
	"testing"
)

func TestRenderBodyAllowedMarkupAndRealWorldFormats(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "5ch slot result",
			in:   `回すで<br><hr>【スロット】 <mark>777</mark> <font color="red"><b>大当たり！</b></font>`,
			want: `回すで<br><hr>【スロット】 <mark class="bbs-mark">777</mark> <font color="red"><b>大当たり！</b></font>`,
		},
		{
			name: "donguri cannon result",
			in:   `撃つで<br><hr size="3" color="black"><font color="#0000FF" size="5" face="MS Gothic">どんぐり大砲</font>`,
			want: `撃つで<br><hr><font color="#0000ff">どんぐり大砲</font>`,
		},
		{
			name: "all simple inline tags strip attributes",
			in:   `<b>b</b><strong>st</strong><i>i</i><em>em</em><u>u</u><s>s</s><del>d</del><small>sm</small><sub>sb</sub><sup>sp</sup>`,
			want: `<b>b</b><strong>st</strong><i>i</i><em>em</em><u>u</u><s>s</s><del>d</del><small>sm</small><sub>sb</sub><sup>sp</sup>`,
		},
		{
			name: "span single color style allowed and normalized",
			in:   `<span style="COLOR: RGB(255, 0, 0);" class="evil">赤</span>`,
			want: `<span style="color:rgb(255,0,0)">赤</span>`,
		},
		{
			name: "anchor and url inside formatting tag",
			in:   `<b>&gt;&gt;12 と https://example.com/a</b>`,
			want: `<b><a href="#res12">&gt;&gt;12</a> と <a href="https://example.com/a" rel="noopener noreferrer" target="_blank">https://example.com/a</a></b>`,
		},
		{
			name: "escaped markup stays literal text",
			in:   `&lt;hr&gt;&lt;mark&gt;そのまま&lt;/mark&gt;`,
			want: `&lt;hr&gt;&lt;mark&gt;そのまま&lt;/mark&gt;`,
		},
		{
			name: "single-quoted and unquoted safe href anchors",
			in:   `<a href='https://example.com/s'>単一</a> <a href=https://example.com/u>無引用</a>`,
			want: `<a href="https://example.com/s" rel="noopener noreferrer" target="_blank">単一</a> <a href="https://example.com/u" rel="noopener noreferrer" target="_blank">無引用</a>`,
		},
		{
			name: "shitaraba rawmode markup",
			in:   `1行目<br><a href="/bbs/read.cgi/computer/44649/1504256668/12">&gt;&gt;12</a> <font color="green">緑</font>`,
			want: `1行目<br><a href="#res12">&gt;&gt;12</a> <font color="green">緑</font>`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RenderBody(tc.in); got != tc.want {
				t.Fatalf("RenderBody(%q) =\n%s\nwant:\n%s", tc.in, got, tc.want)
			}
		})
	}
}

func TestRenderBodyXSSVectors(t *testing.T) {
	vectors := []struct {
		name   string
		in     string
		banned []string
	}{
		{"script closed", `<script>alert(1)</script>`, []string{"<script", "</script"}},
		{"script unclosed", `<script>alert(1)`, []string{"<script"}},
		{"script with url no linkify", `<script>https://example.com >>1</script>`, []string{"<script", "<a "}},
		{"img onerror", `<img src=x onerror=alert(1)>`, []string{"<img"}},
		{"be icon sssp img", `<img src="sssp://img.5ch.io/ico/test.gif"><br>本文`, []string{"<img"}},
		{"svg onload", `<svg onload=alert(1)>`, []string{"<svg"}},
		{"iframe javascript", `<iframe src="javascript:alert(1)"></iframe>`, []string{"<iframe", "<a "}},
		{"anchor javascript", `<a href="javascript:alert(1)">click</a>`, []string{"<a ", "javascript:"}},
		{"anchor entity obfuscated javascript", `<a href="jav&#x61;script:alert(1)">click</a>`, []string{"<a ", "javascript:"}},
		{"anchor vbscript single quote", `<a href='vbscript:msgbox(1)'>click</a>`, []string{"<a ", "vbscript:"}},
		{"anchor title gt breakout", `<a title=">" href="javascript:alert(1)">x</a>`, []string{"<a ", "javascript:"}},
		{"b attrs stripped", `<b onclick="alert(1)" class="evil" id="res1">x</b>`, []string{"onclick", "class=", `id="res1"`}},
		{"mark attrs stripped", `<mark style="background:url(javascript:alert(1))" onmouseover=alert(1)>x</mark>`, []string{"style=", "onmouseover", "javascript:"}},
		{"font color injection", `<font color="red;background:url(javascript:alert(1))">x</font>`, []string{"<font", "javascript:", "background:"}},
		{"font color quote entity breakout", `<font color="&quot;&gt;&lt;script&gt;alert(1)">x</font>`, []string{"<font", "<script"}},
		{"font color entity obfuscation", `<font color="&#114;ed">x</font>`, []string{"<font"}},
		{"font color bypass a_color", `<font a_color=x color="&#114;ed">x</font>`, []string{"<font"}},
		{"font color bypass eq_color", `<font =color=x color="&#114;ed">x</font>`, []string{"<font"}},
		{"font color bypass unquoted quote", `<font title=a"color=x" color="&#114;ed">x</font>`, []string{"<font"}},
		{"span fixed overlay", `<span style="position:fixed;inset:0">x</span>`, []string{"<span", "position:"}},
		{"span expression", `<span style="color:expression(alert(1))">x</span>`, []string{"<span", "expression"}},
		{"span entity obfuscated colon", `<span style="color&#58;red">x</span>`, []string{"<span"}},
		{"span style bypass a_style", `<span a_style=x style="color&#58;red">x</span>`, []string{"<span"}},
		{"span style bypass unquoted quote", `<span title=a"style=x" style="color&#58;red">x</span>`, []string{"<span"}},
		{"span slash separator obfuscation", `<span/style="color&#58;red">x</span>`, []string{"<span"}},
		{"anchor data scheme", `<a href="data:text/html,<script>alert(1)</script>">x</a>`, []string{"<a ", "data:"}},
		{"anchor fake scheme readcgi", `<a href="javascript://comment/test/read.cgi/board/123/1">x</a>`, []string{"<a ", "javascript:", "#res1"}},
		{"self closing script rawtext", `<script/>a &amp; b https://example.com >>1</script>`, []string{"<script", "<a ", "&amp;amp;"}},
		{"self closing iframe rawtext", `<iframe/>https://example.com</iframe>`, []string{"<iframe", "<a "}},
		{"self closing textarea rcdata", `<textarea/>&lt;script&gt;https://example.com</textarea>`, []string{"<textarea", "<script", "<a "}},
		{"style rawtext", `<style>body{display:none} https://example.com</style>`, []string{"<style", "<a "}},
		{"comment smuggling", `<!--><script>alert(1)</script>-->`, []string{"<!--", "<script"}},
		{"layout breakout", `</div></article><script>alert(1)</script>`, []string{"</div", "</article", "<script"}},
		{"textarea rcdata", `<textarea>&lt;script&gt;alert(1)&lt;/script&gt;</textarea>`, []string{"<textarea", "<script"}},
	}
	for _, tc := range vectors {
		t.Run(tc.name, func(t *testing.T) {
			out := RenderBody(tc.in)
			for _, bad := range tc.banned {
				if strings.Contains(strings.ToLower(out), strings.ToLower(bad)) {
					t.Errorf("RenderBody(%q) = %q, must not contain %q", tc.in, out, bad)
				}
			}
		})
	}
	// 許可外タグのエスケープ契約（<script> が可視テキストとして残ること）。
	if got := RenderBody(`<script>alert(1)</script>`); got != `&lt;script&gt;alert(1)&lt;/script&gt;` {
		t.Fatalf("escaped script = %q", got)
	}
	// script 内の実体参照が二重エスケープされないこと。
	if got := RenderBody(`<script>a &amp; b</script>`); strings.Contains(got, "&amp;amp;") {
		t.Fatalf("double-escaped rawtext entity: %q", got)
	}
	// 先行の無引用属性に '&' が含まれていても、正当な color="red" は偽陽性で落ちない。
	if got := RenderBody(`<font title=a"color=&amp;" color="red">ok</font>`); got != `<font color="red">ok</font>` {
		t.Fatalf("false positive on valid font color: %q", got)
	}
}

func TestRenderBodyStackRepairDepthAndNestedAnchor(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"unclosed tag", `<b>未閉鎖`, `<b>未閉鎖</b>`},
		{"misnested tags", `<font color="red"><b>交差</font>続き</b>`, `<font color="red"><b>交差</b></font>続き`},
		{"orphan close tags", `前</b></font></span></a></mark>後`, `前後`},
		{"omitted tag closes inner", `<span class="bad"><b>内側</span>後`, `<b>内側</b>後`},
		{"self closing inline ignored", `<b/><mark/><a href="https://example.com"/>本文`, `本文`},
		{"nested anchor dropped safely", `<a href="https://example.com/1"><a href="https://example.com/2">内</a>外</a>`, `<a href="https://example.com/1" rel="noopener noreferrer" target="_blank">内外</a>`},
		{"unsafe anchor keeps inner linkifiable", `<a href="javascript:alert(1)">https://example.com/ok</a>`, `<a href="https://example.com/ok" rel="noopener noreferrer" target="_blank">https://example.com/ok</a>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RenderBody(tc.in); got != tc.want {
				t.Fatalf("RenderBody(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// ネスト深度 32 超は開きタグを抑制しつつ中身を残し、全閉じタグが釣り合うこと。
	deep := strings.Repeat("<b>", 50) + "深部" + strings.Repeat("</b>", 50)
	gotDeep := RenderBody(deep)
	if strings.Count(gotDeep, "<b>") != maxBodyMarkupDepth || strings.Count(gotDeep, "</b>") != maxBodyMarkupDepth {
		t.Fatalf("deep nesting count: open=%d close=%d, want %d", strings.Count(gotDeep, "<b>"), strings.Count(gotDeep, "</b>"), maxBodyMarkupDepth)
	}
	if !strings.Contains(gotDeep, "深部") {
		t.Fatalf("deep nesting lost inner text: %q", gotDeep)
	}

	// 未閉鎖画像 <a> でもサムネイルは </a> の直後に出る。
	unclosedImg := RenderBodyWithOptions(`<a href="https://example.com/pic.png">画像`, RenderOptions{Thumbs: true, Mosaic: false})
	closeIdx := strings.Index(unclosedImg, "</a>")
	thumbIdx := strings.Index(unclosedImg, `class="thumb-wrap"`)
	if closeIdx < 0 || thumbIdx < 0 || closeIdx > thumbIdx {
		t.Fatalf("unclosed image anchor thumb misplaced: %q", unclosedImg)
	}

	// 大量テキスト + タグ混在（4 KiB 超チャンク境界を跨ぐ場合）でもアンカー・URL が壊れない。
	longPrefix := strings.Repeat("あ", 2000)
	longBody := longPrefix + " https://example.com/boundary " + "&gt;&gt;42"
	gotLong := RenderBody(longBody)
	if !strings.Contains(gotLong, `<a href="https://example.com/boundary"`) || !strings.Contains(gotLong, `<a href="#res42">&gt;&gt;42</a>`) {
		t.Fatalf("long body linkify broken around chunk boundary")
	}
}
