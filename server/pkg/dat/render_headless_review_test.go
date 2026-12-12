package dat

import (
	"strings"
	"testing"
)

// render_headless_review_test.go は頭無し URL リンク化
// （WishList 09）に対する二周目レビューのプローブを保持しとるで。
// 最初の実装のパターンは頭無し形式にどこでもマッチしたんや、
// 別のスキームの中も含めてな："ftp://host/file" は "f" と、
// http://host/file を指す "tp://host/file" というラベルの
// リンクとして出てきたんや — 投稿者が書いたことの無いリンクで、
// 意図したことの無いスキームへのやつや。頭無し形式は今は
// トークンを開始せなあかんのや。

func TestReviewHeadlessURLInsideAnotherSchemeStaysText(t *testing.T) {
	for _, body := range []string{
		"ftp://example.com/file を見て",
		"smtp://mail.example.com まで",
		"see ftp://example.com/file end",
		// 英字や数字にくっついとっても、頭無し形式はそれ自身の
		// トークンやあらへん。
		"xttp://example.com",
		"1ttp://example.com",
	} {
		if out := RenderBody(body); strings.Contains(out, "<a ") {
			t.Errorf("RenderBody(%q) = %q, want no link at all", body, out)
		}
	}
}

func TestReviewHeadlessURLTokenBoundaries(t *testing.T) {
	cases := []struct {
		body string
		want string
	}{
		// 日本語文字にくっついとるのは一般的な本物の形で、
		// それでもリンク化されるんや。
		{"あttp://example.com",
			`あ<a href="http://example.com" rel="noopener noreferrer" target="_blank">ttp://example.com</a>`},
		// 文末の 。 が直前にある場合は、境界ルーンとしてリンクの
		// 外に残るで。
		{"見て。ttp://example.com/page",
			`見て。<a href="http://example.com/page" rel="noopener noreferrer" target="_blank">ttp://example.com/page</a>`},
		// >>N ジャンプリンクの直後にある頭無し URL や：アンカーの
		// 閉じる ">" が境界ルーンで、再出力されるから、ジャンプ
		// リンクは無事に生き残るんや。
		{"&gt;&gt;12ttp://example.com/a",
			`<a href="#res12">&gt;&gt;12</a><a href="http://example.com/a" rel="noopener noreferrer" target="_blank">ttp://example.com/a</a>`},
	}
	for _, tc := range cases {
		if out := RenderBody(tc.body); out != tc.want {
			t.Errorf("RenderBody(%q) = %q, want %q", tc.body, out, tc.want)
		}
	}
}
