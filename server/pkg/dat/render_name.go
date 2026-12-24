package dat

import (
	"html"
	"regexp"
	"strconv"
	"strings"
)

// RenderName は生の DAT 名前フィールドを安全な HTML 断片に
// 変換するやつや。名前フィールドは投稿者テキスト（本文テキストと
// 同じく BBS に HTML エスケープされとる）と、BBS 自身が生成した
// 装飾マークアップが混ざっとるんや：<b> 強調と色付き
// <span>/<font> バッジ（ログインレベル、ワッチョイとか）や。
// read.cgi はそのマークアップを表示するから、ビューアもそうするんや —
// RenderBody のと少なくとも同じ厳しさのホワイトリストの下でやで：
//
//   - <b> は通るで（属性無しや）。
//   - <small>、<i>、<u>、<s> は同じ方法で通るんや（属性無しや）；
//     BBS は一部の名前に空の <small></small> を CSS バッジの
//     プレースホルダとして追加するで。
//   - <span> は、単一の色宣言である style 属性があるときだけ
//     通るんや；正規化された形式で、その色以外何も運ばんと
//     再出力されるで。他の属性は全部（イベントハンドラも含む）、
//     style が検証に通らんかったらタグごと落とされるんや。
//   - <font> は有効な color 属性があるときだけ通るで、同じ
//     方法で正規化されて再出力されるんや。
//   - それ以外は全部テキストとしてエスケープされるで。本文
//     テキストとまったく同じや。
//
// 不正な入力がページを壊すことはできん：対応する開きタグの無い
// 閉じタグは落とされるし、入れ子がおかしい閉じは開きタグの
// バランスを取り直すし、最後にまだ開いとるタグは閉じられるんや、
// やから名前が書式（やマークアップ）をページの残りに漏らすことは
// 絶対にあらへん。
func RenderName(name string) string {
	var out strings.Builder
	var stack []string
	rest := name
	for len(rest) > 0 {
		loc := htmlTagPattern.FindStringIndex(rest)
		if loc == nil {
			out.WriteString(renderNameText(rest))
			break
		}
		if loc[0] > 0 {
			out.WriteString(renderNameText(rest[:loc[0]]))
		}
		candidate := rest[loc[0]:loc[1]]
		if handleSimpleNameTag(&out, &stack, candidate) {
			rest = rest[loc[1]:]
			continue
		}
		switch {
		case nameSpanClosePattern.MatchString(candidate):
			closeNameTag(&out, &stack, "span")
		case nameFontClosePattern.MatchString(candidate):
			closeNameTag(&out, &stack, "font")
		default:
			if m := nameSpanOpenPattern.FindStringSubmatch(candidate); m != nil {
				if color, ok := nameStyleColor(nameAttrValue(m[1], "style")); ok {
					out.WriteString(`<span style="color:` + color + `">`)
					stack = append(stack, "span")
				}
			} else if m := nameFontOpenPattern.FindStringSubmatch(candidate); m != nil {
				if color, ok := normalizeNameColor(nameAttrValue(m[1], "color")); ok {
					out.WriteString(`<font color="` + color + `">`)
					stack = append(stack, "font")
				}
			} else {
				out.WriteString(renderNameText(candidate))
			}
		}
		rest = rest[loc[1]:]
	}
	for i := len(stack) - 1; i >= 0; i-- {
		out.WriteString("</" + stack[i] + ">")
	}
	return out.String()
}

var (
	nameSimpleTagPattern = regexp.MustCompile(`(?i)^<(/?)(b|small|i|u|s)\s*>$`)
	nameSpanOpenPattern  = regexp.MustCompile(`(?i)^<span(\s[^>]*)?>$`)
	nameSpanClosePattern = regexp.MustCompile(`(?i)^</span\s*>$`)
	nameFontOpenPattern  = regexp.MustCompile(`(?i)^<font(\s[^>]*)?>$`)
	nameFontClosePattern = regexp.MustCompile(`(?i)^</font\s*>$`)
	nameAttrPattern      = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>\x60]+))`)
)

func handleSimpleNameTag(out *strings.Builder, stack *[]string, candidate string) bool {
	m := nameSimpleTagPattern.FindStringSubmatch(candidate)
	if m == nil {
		return false
	}
	tag := strings.ToLower(m[2])
	if m[1] == "/" {
		closeNameTag(out, stack, tag)
		return true
	}
	out.WriteString("<" + tag + ">")
	*stack = append(*stack, tag)
	return true
}

func closeNameTag(out *strings.Builder, stack *[]string, tag string) {
	s := *stack
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == tag {
			for j := len(s) - 1; j >= i; j-- {
				out.WriteString("</" + s[j] + ">")
			}
			*stack = s[:i]
			return
		}
	}
}

func nameAttrValue(attrs, want string) string {
	for _, m := range nameAttrPattern.FindAllStringSubmatch(attrs, -1) {
		if strings.EqualFold(m[1], want) {
			for _, group := range m[2:] {
				if group != "" {
					return group
				}
			}
			return ""
		}
	}
	return ""
}

// nameStyleColor は style 属性値を単一の色宣言として検証して
// （"color: <color>"、末尾セミコロンは任意で1つまで）、正規化
// された色を返すやつや。それ以外 — 余分なプロパティ、url()、
// expression() — は拒否されるで。
func nameStyleColor(style string) (string, bool) {
	s := strings.TrimSpace(style)
	s = strings.TrimSpace(strings.TrimSuffix(s, ";"))
	prop, value, found := strings.Cut(s, ":")
	if !found || !strings.EqualFold(strings.TrimSpace(prop), "color") {
		return "", false
	}
	return normalizeNameColor(value)
}

var (
	nameHexColorPattern   = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	nameNamedColorPattern = regexp.MustCompile(`^[a-zA-Z]{1,24}$`)
	nameRGBColorPattern   = regexp.MustCompile(`(?i)^rgb\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})\s*\)$`)
	nameRGBAColorPattern  = regexp.MustCompile(`(?i)^rgba\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(0|1|0?\.\d+)\s*\)$`)
)

// normalizeNameColor は CSS の色を検証して、安全な文字だけで
// 組み立てた正規形式で返すやつや（16進数字、英字、数字、ほんで
// rgb()/rgba() の句読点や）、やから結果は属性値に埋め込んでも
// 常に安全やで。
func normalizeNameColor(value string) (string, bool) {
	v := strings.TrimSpace(value)
	switch {
	case nameHexColorPattern.MatchString(v):
		return strings.ToLower(v), true
	case nameNamedColorPattern.MatchString(v):
		return strings.ToLower(v), true
	}
	if m := nameRGBColorPattern.FindStringSubmatch(v); m != nil {
		r, g, b, ok := rgbComponents(m[1], m[2], m[3])
		if !ok {
			return "", false
		}
		return "rgb(" + r + "," + g + "," + b + ")", true
	}
	if m := nameRGBAColorPattern.FindStringSubmatch(v); m != nil {
		r, g, b, ok := rgbComponents(m[1], m[2], m[3])
		if !ok {
			return "", false
		}
		return "rgba(" + r + "," + g + "," + b + "," + m[4] + ")", true
	}
	return "", false
}

func rgbComponents(rs, gs, bs string) (string, string, string, bool) {
	parts := make([]string, 3)
	for i, raw := range []string{rs, gs, bs} {
		n, err := strconv.Atoi(raw)
		if err != nil || n > 255 {
			return "", "", "", false
		}
		parts[i] = strconv.Itoa(n)
	}
	return parts[0], parts[1], parts[2], true
}

// renderNameText は名前フィールドのプレーンテキストセグメントを
// 表示するやつや。本文テキストと同じエスケープ正規化でな
// （投稿者の生テキストを復元するために1回アンエスケープして、
// それから表示用にエスケープする）、ただしリンク化は無しや：
// read.cgi は名前をリンクにせんからな。
func renderNameText(segment string) string {
	return html.EscapeString(html.UnescapeString(segment))
}
