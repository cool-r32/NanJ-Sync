package dat

import "testing"

// PlainBodyText は引用返信 (WishList 14) 用に、生の DAT 本文を
// プレーンテキストに戻す：<br> は改行に、アンカーは
// 内側テキストだけに、実体参照はほどかれる。
func TestPlainBodyText(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"一行目<br>二行目", "一行目\n二行目"},
		{"一行目<br/>二行目<br />三行目", "一行目\n二行目\n三行目"},
		{"前<hr>後", "前\n後"},
		{"前<hr/>中<HR />後", "前\n中\n後"},
		{"前<hr size=\"3\" color=\"black\">後", "前\n後"},
		{"前<hrm>中</hrm>後", "前中後"},
		{"末尾の区切り<hr>", "末尾の区切り"},
		{"&gt;&gt;1 への返信 &amp; ほげ", ">>1 への返信 & ほげ"},
		{`<a href="https://example.com">リンク文字</a>の後`, "リンク文字の後"},
		{"&lt;script&gt;alert(1)&lt;/script&gt;", "<script>alert(1)</script>"},
		{"末尾の改行<br>", "末尾の改行"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := PlainBodyText(tc.in); got != tc.want {
			t.Errorf("PlainBodyText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
