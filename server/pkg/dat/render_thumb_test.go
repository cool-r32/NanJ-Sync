package dat

import (
	"strings"
	"testing"
)

func TestIsImageURL(t *testing.T) {
	yes := []string{
		"https://example.com/a.jpg",
		"https://example.com/a.JPG",
		"http://example.com/a.jpeg?x=1&y=2",
		"https://example.com/path/a.png#frag",
		"https://example.com/a.gif",
		"https://example.com/a.webp",
	}
	for _, raw := range yes {
		if !IsImageURL(raw) {
			t.Errorf("IsImageURL(%q) = false, want true", raw)
		}
	}
	no := []string{
		"https://example.com/a.svg",
		"https://example.com/a.html",
		"https://example.com/image",
		"https://example.com/a.jpg.html",
		"ftp://example.com/a.jpg",
		"javascript:alert(1)",
		"/a.jpg",
		"https://example.com/a.jpg/extra",
	}
	for _, raw := range no {
		if IsImageURL(raw) {
			t.Errorf("IsImageURL(%q) = true, want false", raw)
		}
	}
}

func TestRenderBodyThumbs(t *testing.T) {
	body := "見て https://example.com/a.jpg?w=100&h=50 これと ttps://example.com/b.png と https://example.com/page.html"
	out := RenderBodyWithOptions(body, RenderOptions{Thumbs: true, Mosaic: true})
	if strings.Count(out, `class="thumb-wrap"`) != 2 {
		t.Fatalf("thumb count wrong: %s", out)
	}
	if !strings.Contains(out, `src="/thumb?url=https%3A%2F%2Fexample.com%2Fa.jpg%3Fw%3D100%26h%3D50"`) {
		t.Errorf("thumb src not escaped proxy URL: %s", out)
	}
	if !strings.Contains(out, `data-full="https://example.com/a.jpg?w=100&amp;h=50"`) {
		t.Errorf("data-full missing: %s", out)
	}
	if !strings.Contains(out, `class="thumb blurred"`) {
		t.Errorf("mosaic class missing: %s", out)
	}
	if !strings.Contains(out, `loading="lazy"`) {
		t.Errorf("lazy loading missing: %s", out)
	}
	// 頭無し URL は https に復元されてサムネイル対象になるんや。
	if !strings.Contains(out, `data-full="https://example.com/b.png"`) {
		t.Errorf("headless thumb missing: %s", out)
	}
	// 表示テキストは書かれたままや (WishList 09 の規則は不変や)。
	if !strings.Contains(out, ">ttps://example.com/b.png</a>") {
		t.Errorf("headless display changed: %s", out)
	}
}

func TestRenderBodyThumbsOffAndMosaicOff(t *testing.T) {
	body := "https://example.com/a.jpg"
	if out := RenderBody(body); strings.Contains(out, "thumb-wrap") {
		t.Errorf("RenderBody emitted thumb: %s", out)
	}
	if out := RenderBodyWithOptions(body, RenderOptions{Thumbs: false, Mosaic: true}); strings.Contains(out, "thumb-wrap") {
		t.Errorf("thumbs off emitted thumb: %s", out)
	}
	out := RenderBodyWithOptions(body, RenderOptions{Thumbs: true, Mosaic: false})
	if !strings.Contains(out, `class="thumb"`) || strings.Contains(out, "blurred") {
		t.Errorf("mosaic off wrong: %s", out)
	}
}

func TestRenderBodyThumbAnchor(t *testing.T) {
	// BBS 生成アンカーの画像リンクも対象や。内側が URL そのもの
	// でもサムネイルはリンクの外に1つだけ出るんや。
	body := `<a href="https://example.com/a.png">https://example.com/a.png</a>`
	out := RenderBodyWithOptions(body, RenderOptions{Thumbs: true, Mosaic: true})
	if strings.Count(out, `class="thumb-wrap"`) != 1 {
		t.Fatalf("thumb count wrong: %s", out)
	}
	if strings.Index(out, "</a>") > strings.Index(out, "thumb-wrap") {
		t.Errorf("thumb inside anchor: %s", out)
	}
	// 画像やないアンカーには付かへんのや。
	body = `<a href="https://example.com/page">ページ</a>`
	out = RenderBodyWithOptions(body, RenderOptions{Thumbs: true, Mosaic: true})
	if strings.Contains(out, "thumb-wrap") {
		t.Errorf("non-image anchor got thumb: %s", out)
	}
}

func TestRenderBodyThumbEscapesURL(t *testing.T) {
	// クエリに引用符が混ざっても属性を破れへんのや。
	body := `https://example.com/a.jpg?x="onerror="alert(1)`
	out := RenderBodyWithOptions(body, RenderOptions{Thumbs: true, Mosaic: false})
	if strings.Contains(out, `"onerror="`) {
		t.Errorf("attribute breakout: %s", out)
	}
}
