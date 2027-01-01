package post

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
)

// jisVariantReplacer は macOS/iOS 等で入力されやすい Unicode 互換文字を
// JIS/CP932 で表現できる対応文字へ寄せる。
var jisVariantReplacer = strings.NewReplacer(
	"\u301c", "\uff5e", // 波ダッシュ 〜 -> 全角チルダ ～
	"\u2014", "\u2015", // EM DASH — -> HORIZONTAL BAR ―
	"\u2212", "\uff0d", // MINUS SIGN − -> FULLWIDTH HYPHEN-MINUS －
	"\u2016", "\u2225", // DOUBLE VERTICAL LINE ‖ -> PARALLEL TO ∥
)

func encodeWithFallback(enc encoding.Encoding, value string) ([]byte, error) {
	value = jisVariantReplacer.Replace(value)
	encoded, _, err := transform.String(enc.NewEncoder(), value)
	if err == nil {
		return []byte(encoded), nil
	}
	var buf bytes.Buffer
	for _, r := range value {
		encodedRune, _, err := transform.String(enc.NewEncoder(), string(r))
		if err != nil {
			fmt.Fprintf(&buf, "&#%d;", r)
			continue
		}
		buf.WriteString(encodedRune)
	}
	return buf.Bytes(), nil
}

func encodeFormWith(fields []formField, encode func(string) ([]byte, error)) ([]byte, error) {
	var buf bytes.Buffer
	for i, field := range fields {
		if i > 0 {
			buf.WriteByte('&')
		}
		nameBytes, err := encode(field.Name)
		if err != nil {
			return nil, err
		}
		valBytes, err := encode(field.Value)
		if err != nil {
			return nil, err
		}
		buf.WriteString(url.QueryEscape(string(nameBytes)))
		buf.WriteByte('=')
		buf.WriteString(url.QueryEscape(string(valBytes)))
	}
	return buf.Bytes(), nil
}

// EncodeSJIS は UTF-8 テキストを Shift_JIS（MS932）バイト列へ変換する。
// Shift_JIS で表現できない文字は HTML 数値文字参照 (&#<codepoint>;) へ変換する。
func EncodeSJIS(value string) ([]byte, error) {
	return encodeWithFallback(japanese.ShiftJIS, value)
}

// EncodeEUCJP は UTF-8 テキストを EUC-JP バイト列へ変換する。
// EUC-JP で表現できない文字は HTML 数値文字参照 (&#<codepoint>;) へ変換する。
func EncodeEUCJP(value string) ([]byte, error) {
	return encodeWithFallback(japanese.EUCJP, value)
}

func encodeForm(fields []formField) ([]byte, error) {
	return encodeFormWith(fields, EncodeSJIS)
}

func encodeFormEUC(fields []formField) ([]byte, error) {
	return encodeFormWith(fields, EncodeEUCJP)
}

func excerptText(page string) string {
	return excerptRunes(visibleText(page), 300)
}

func excerptRunes(text string, max int) string {
	if max <= 0 {
		return ""
	}
	count := 0
	for i := range text {
		if count == max {
			return text[:i] + "…"
		}
		count++
	}
	return text
}

var (
	scriptBlockPattern = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>`)
	styleBlockPattern  = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style\s*>`)
	commentPattern     = regexp.MustCompile(`(?s)<!--.*?-->`)
	tagPattern         = regexp.MustCompile(`(?s)<[^>]*>`)
	whitespacePattern  = regexp.MustCompile(`\s+`)
)

func normalizeWhitespace(text string) string {
	return strings.TrimSpace(whitespacePattern.ReplaceAllString(text, " "))
}

func shouldSkipVisibleElement(tag string) bool {
	switch strings.ToLower(tag) {
	case "script", "style", "noscript", "noembed", "noframes":
		return true
	default:
		return false
	}
}

func appendVisibleNodes(b *strings.Builder, n *html.Node) {
	if n == nil {
		return
	}
	switch n.Type {
	case html.ElementNode:
		if shouldSkipVisibleElement(n.Data) {
			return
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			appendVisibleNodes(b, c)
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
	case html.TextNode:
		b.WriteString(n.Data)
	case html.DocumentNode:
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			appendVisibleNodes(b, c)
		}
	case html.CommentNode, html.DoctypeNode, html.ErrorNode:
		// 可視テキストには含めない。
	}
}

func fallbackVisibleText(page string) string {
	text := scriptBlockPattern.ReplaceAllString(page, " ")
	text = styleBlockPattern.ReplaceAllString(text, " ")
	text = commentPattern.ReplaceAllString(text, " ")
	text = tagPattern.ReplaceAllString(text, " ")
	text = stdhtml.UnescapeString(text)
	return normalizeWhitespace(text)
}

// extractVisibleTexts は HTML ページから script / style / コメントを除いた
// 全体テキストと body 内テキストを 1 回のパースで返す。
func extractVisibleTexts(page string) (full, body string) {
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		fb := fallbackVisibleText(page)
		return fb, fb
	}
	var fullBuf strings.Builder
	appendVisibleNodes(&fullBuf, doc)
	full = normalizeWhitespace(fullBuf.String())

	if bodyNode := findFirstElement(doc, "body"); bodyNode != nil {
		var bodyBuf strings.Builder
		appendVisibleNodes(&bodyBuf, bodyNode)
		body = normalizeWhitespace(bodyBuf.String())
	}
	return full, body
}

// visibleText は HTML ページから script / style / コメントを中身ごと除いた可視テキストを返す。
func visibleText(page string) string {
	full, _ := extractVisibleTexts(page)
	return full
}
