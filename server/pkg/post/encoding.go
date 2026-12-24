package post

import (
	"bytes"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
)

// jisVariantReplacer は macOS/iOS 等で入力されやすい Unicode 互換文字を
// JIS/CP932 で表現できる対応文字へ寄せるんや。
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

// EncodeSJIS は UTF-8 テキストを Shift_JIS（MS932）バイト列へ変換するんやで。
// Shift_JIS で表現できん文字は HTML 数値文字参照 (&#<codepoint>;) へ変換するで。
func EncodeSJIS(value string) ([]byte, error) {
	return encodeWithFallback(japanese.ShiftJIS, value)
}

// EncodeEUCJP は UTF-8 テキストを EUC-JP バイト列へ変換するんやで。
// EUC-JP で表現できん文字は HTML 数値文字参照 (&#<codepoint>;) へ変換するで。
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
	tagPattern        = regexp.MustCompile(`(?s)<[^>]*>`)
	whitespacePattern = regexp.MustCompile(`\s+`)
)

// visibleText は HTML ページをその可視テキストへ落とすんやで。
func visibleText(page string) string {
	text := tagPattern.ReplaceAllString(page, " ")
	text = html.UnescapeString(text)
	return strings.TrimSpace(whitespacePattern.ReplaceAllString(text, " "))
}
