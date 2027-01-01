package dat

import (
	"html"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
)

// RenderBody は生の DAT 本文を安全な HTML 断片に変換する。
//
// DAT 本文は BBS が生成した装飾タグと、既に HTML エスケープされた
// 投稿者テキストが混在して届く。HTML5 トークナイザ (golang.org/x/net/html)
// と明示タグスタックによる許可リスト方式で再シリアライズする:
//
//   - <br>, <hr> は空要素として属性無しで通す。
//   - <mark> は固定クラス <mark class="bbs-mark"> として通し、
//     b/strong/i/em/u/s/del/small/sub/sup は属性無しで通す。
//   - <font> は検証済み color 属性のみ、<span> は単一 color 宣言の
//     style 属性のみ正規化して通す。無効な場合はタグを落として中身を残す。
//   - <a> は安全な href (http/https または read.cgi 相対リンク) のみ通し、
//     入れ子 <a> を禁止し、画像サムネイルは </a> の直後に出す。
//   - 上記以外の許可外タグは生文字列をエスケープして可視テキストとして残し、
//     HTML コメントと DOCTYPE は破棄する。
//   - <a> 外および rawtext 要素外のプレーンテキストでは、>>N アンカーと
//     http/https URL および頭無し URL (ttp/ttps/tp) をリンク化する。
func RenderBody(body string) string {
	return RenderBodyWithOptions(body, RenderOptions{})
}

// RenderOptions は RenderBodyWithOptions の表示オプション
// (WishList 13)。ゼロ値が従来の RenderBody と同じ振る舞いになる。
type RenderOptions struct {
	// Thumbs は画像 URL のリンクの下にサムネイル要素を出す
	// かどうか。画像はサーバーの /thumb プロキシ経由で
	// 中継されるため、閲覧者ブラウザが画像ホストへ直接
	// 接続することはない。
	Thumbs bool
	// Mosaic はサムネイルにぼかしクラスを付けるかどうか
	// (ChMate のセーフモード相当)。クリックでの鮮明化は
	// viewer 側の JS が行う。
	Mosaic           bool
	InternalLinks    bool
	CurrentThread    Location
	CurrentShitaraba ShitarabaLocation
	AllowedBoards    map[string]bool
	// SignThreadLink は内部スレリンク（/thread?url=...）に付与する署名トークン（sig）
	// を生成するコールバック。nil のときは sig クエリを付けない。
	SignThreadLink func(threadURL string) string
}

const (
	maxBodyMarkupDepth = 32
	maxBodyStackFrames = 256
)

var (
	allowedBodySimpleTags = map[string]bool{
		"b": true, "strong": true, "i": true, "em": true,
		"u": true, "s": true, "del": true, "small": true,
		"sub": true, "sup": true,
	}
	knownBodyStackTags = map[string]bool{
		"b": true, "strong": true, "i": true, "em": true,
		"u": true, "s": true, "del": true, "small": true,
		"sub": true, "sup": true, "mark": true,
		"font": true, "span": true, "a": true,
	}
	// HTML5 トークナイザを rawtext モード（実体参照未展開）へ遷移させる許可外要素。
	tokenizerRawTextTags = map[string]bool{
		"script": true, "style": true, "xmp": true, "iframe": true,
		"noembed": true, "noframes": true, "noscript": true, "plaintext": true,
	}
	// HTML5 トークナイザを RCDATA モード（実体参照展開済み）へ遷移させる許可外要素。
	tokenizerRCDATATags = map[string]bool{
		"textarea": true, "title": true,
	}
)

type openBodyTag struct {
	tag        string
	omitted    bool
	isAnchor   bool
	thumbAfter string
}

// rawAttrContainsAmp は HTML5 開始タグの生文字列から実際の属性名・生属性値ペアを走査し、
// 最初に出現する want 属性（HTML5 の先勝ち規則）の値に '&'（実体参照難読化）が含まれるか返す。
func rawAttrContainsAmp(rawTag, want string) bool {
	n := len(rawTag)
	i := 0
	if i < n && rawTag[i] == '<' {
		i++
	}
	for i < n && !isHTMLSpace(rawTag[i]) && rawTag[i] != '/' && rawTag[i] != '>' {
		i++
	}
	wantLower := strings.ToLower(want)
	seen := make(map[string]bool)
	for i < n {
		for i < n && (isHTMLSpace(rawTag[i]) || rawTag[i] == '/') {
			i++
		}
		if i >= n || rawTag[i] == '>' {
			return false
		}
		nameStart := i
		// HTML5 13.2.5.32: 先頭の '=' は属性名の一部として扱う。
		if rawTag[i] == '=' {
			i++
		}
		for i < n && !isHTMLSpace(rawTag[i]) && rawTag[i] != '/' && rawTag[i] != '>' && rawTag[i] != '=' {
			i++
		}
		name := strings.ToLower(rawTag[nameStart:i])
		for i < n && isHTMLSpace(rawTag[i]) {
			i++
		}
		hasVal := false
		val := ""
		if i < n && rawTag[i] == '=' {
			hasVal = true
			i++
			for i < n && isHTMLSpace(rawTag[i]) {
				i++
			}
			if i >= n || rawTag[i] == '>' {
				return false
			}
			switch rawTag[i] {
			case '"', '\'':
				q := rawTag[i]
				i++
				valStart := i
				for i < n && rawTag[i] != q {
					i++
				}
				val = rawTag[valStart:i]
				if i < n {
					i++
				}
			default:
				valStart := i
				for i < n && !isHTMLSpace(rawTag[i]) && rawTag[i] != '>' {
					i++
				}
				val = rawTag[valStart:i]
			}
		}
		if !seen[name] {
			seen[name] = true
			if name == wantLower && hasVal {
				return strings.ContainsRune(val, '&')
			}
		}
	}
	return false
}

func isHTMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r'
}

func tokenAttrValue(tok xhtml.Token, want string) (string, bool) {
	for _, a := range tok.Attr {
		if strings.EqualFold(a.Key, want) {
			return a.Val, true
		}
	}
	return "", false
}

// RenderBodyWithOptions は RenderBody に表示オプションを追加した関数である。
func RenderBodyWithOptions(body string, opts RenderOptions) string {
	z := xhtml.NewTokenizer(strings.NewReader(body))
	var out strings.Builder
	var textBuf strings.Builder
	var stack []openBodyTag
	activeDepth := 0
	inAnchor := 0
	rawModeTag := ""
	rawModeUnescape := false

	closeFrom := func(idx int) {
		for j := len(stack) - 1; j >= idx; j-- {
			f := stack[j]
			if !f.omitted {
				out.WriteString("</" + f.tag + ">")
				activeDepth--
				if f.isAnchor {
					inAnchor--
					out.WriteString(f.thumbAfter)
				}
			}
		}
		stack = stack[:idx]
	}

	flushText := func() {
		if textBuf.Len() == 0 {
			return
		}
		seg := textBuf.String()
		textBuf.Reset()
		if rawModeTag != "" || inAnchor > 0 {
			out.WriteString(html.EscapeString(seg))
			return
		}
		out.WriteString(renderPlainText(seg, opts))
	}

	pushOmitted := func(tag string) {
		if len(stack) < maxBodyStackFrames {
			stack = append(stack, openBodyTag{tag: tag, omitted: true})
		}
	}

	pushActive := func(tag, openHTML string, isAnchor bool, thumbAfter string) {
		if activeDepth >= maxBodyMarkupDepth || len(stack) >= maxBodyStackFrames {
			pushOmitted(tag)
			return
		}
		out.WriteString(openHTML)
		stack = append(stack, openBodyTag{tag: tag, isAnchor: isAnchor, thumbAfter: thumbAfter})
		activeDepth++
		if isAnchor {
			inAnchor++
		}
	}

	for {
		tt := z.Next()
		raw := string(z.Raw())
		switch tt {
		case xhtml.ErrorToken:
			flushText()
			closeFrom(0)
			return out.String()

		case xhtml.TextToken:
			if rawModeTag != "" {
				if rawModeUnescape {
					textBuf.WriteString(html.UnescapeString(raw))
				} else {
					textBuf.WriteString(z.Token().Data)
				}
				continue
			}
			textBuf.WriteString(z.Token().Data)

		case xhtml.CommentToken, xhtml.DoctypeToken:
			flushText()
			// HTML コメント・DOCTYPE は破棄し、コメント密輸による mXSS を防ぐ。

		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			flushText()
			tok := z.Token()
			tag := strings.ToLower(tok.Data)

			if rawModeTag != "" {
				out.WriteString(html.EscapeString(raw))
				continue
			}

			switch tag {
			case "br":
				out.WriteString("<br>")
			case "hr":
				out.WriteString("<hr>")
			case "mark":
				if tt == xhtml.StartTagToken {
					pushActive("mark", `<mark class="bbs-mark">`, false, "")
				}
			case "font":
				if tt == xhtml.SelfClosingTagToken {
					continue
				}
				if rawAttrContainsAmp(raw, "color") {
					pushOmitted("font")
					continue
				}
				if colorVal, ok := tokenAttrValue(tok, "color"); ok {
					if color, okColor := normalizeSafeColor(colorVal); okColor {
						pushActive("font", `<font color="`+color+`">`, false, "")
						continue
					}
				}
				pushOmitted("font")
			case "span":
				if tt == xhtml.SelfClosingTagToken {
					continue
				}
				if rawAttrContainsAmp(raw, "style") {
					pushOmitted("span")
					continue
				}
				if styleVal, ok := tokenAttrValue(tok, "style"); ok {
					if color, okColor := extractSafeStyleColor(styleVal); okColor {
						pushActive("span", `<span style="color:`+color+`">`, false, "")
						continue
					}
				}
				pushOmitted("span")
			case "a":
				if tt == xhtml.SelfClosingTagToken {
					continue
				}
				if inAnchor > 0 {
					pushOmitted("a")
					continue
				}
				href, _ := tokenAttrValue(tok, "href")
				if openTag, thumbAfter, ok := resolveAnchorOpenTag(href, opts); ok {
					pushActive("a", openTag, true, thumbAfter)
				} else {
					pushOmitted("a")
				}
			default:
				if allowedBodySimpleTags[tag] {
					if tt == xhtml.StartTagToken {
						pushActive(tag, "<"+tag+">", false, "")
					}
					continue
				}
				// 許可外タグは生文字列をエスケープして可視テキストとして残す。
				// x/net/html は SelfClosingTagToken (<script/> 等) でも rawtext/RCDATA へ遷移する。
				out.WriteString(html.EscapeString(raw))
				if tokenizerRawTextTags[tag] {
					rawModeTag = tag
					rawModeUnescape = true
				} else if tokenizerRCDATATags[tag] {
					rawModeTag = tag
					rawModeUnescape = false
				}
			}

		case xhtml.EndTagToken:
			flushText()
			tok := z.Token()
			tag := strings.ToLower(tok.Data)

			if rawModeTag != "" {
				if tag == rawModeTag {
					rawModeTag = ""
					rawModeUnescape = false
				}
				out.WriteString(html.EscapeString(raw))
				continue
			}

			if tag == "br" || tag == "hr" {
				continue
			}
			if knownBodyStackTags[tag] {
				for i := len(stack) - 1; i >= 0; i-- {
					if stack[i].tag == tag {
						closeFrom(i)
						break
					}
				}
				// 孤立閉じタグ（スタックに無いもの）は破棄する。
				continue
			}
			out.WriteString(html.EscapeString(raw))
		}
	}
}

var (
	brTagPattern     = regexp.MustCompile(`(?i)<br\s*/?>`)
	brOrHRTagPattern = regexp.MustCompile(`(?i)<(?:br|hr)(?:\s[^>]*)?/?>`)
	htmlTagPattern   = regexp.MustCompile(`<[^>]*>`)
	markupPattern    = regexp.MustCompile(`(?i)<br\s*/?>|<a\s+[^>]*?href="([^"]*)"[^>]*>(.*?)</a\s*>`)
	anchorPattern    = regexp.MustCompile(`&gt;&gt;(\d+)`)
	// urlPattern は投稿者テキスト内の URL にマッチする。
	// 頭無し形式（ttp://、ttps://、tp://）も含む。これは投稿者が
	// URL をリンクにしないために打つ形式である。完全な http(s) URL は
	// 自身の最初の文字でマッチする — その中にある "tp://" が
	// 別のマッチになることは絶対にない。頭無し形式はトークンを
	// 開始しなければならない：その前にあるルーン（またはテキストの先頭）は
	// マッチの一部で、リンクの外に再出力される。そのため別の
	// スキーム（ftp://、smtp://、…）の中にある "tp://" がそこから
	// 切り出されて http に変換されることはない。
	urlPattern = regexp.MustCompile(`https?://[^\s<]+|(^|[^a-zA-Z0-9])(ttps?://|tp://)[^\s<]+`)
)

// PlainBodyText は生の DAT 本文をプレーンテキストに戻す
// (引用返信・検索抜粋・NG ワード判定用): <br> と <hr> は改行に、
// アンカー等のタグは内側テキストだけを残して落とし、実体参照はデコードする。
// 投稿者が打った "<" は DAT では "&lt;" になっているため、タグと
// 間違えて落とされることはない。末尾の空行は落とす。
func PlainBodyText(body string) string {
	text := brOrHRTagPattern.ReplaceAllString(body, "\n")
	text = htmlTagPattern.ReplaceAllString(text, "")
	return strings.TrimRight(html.UnescapeString(text), "\n")
}

// imageExtensions はサムネイル対象として扱う画像拡張子である
// (WishList 13)。SVG はスクリプトを含みうるため含めないし、
// 拡張子の無い CDN URL は判定できないため対象外である —
// 完全な判定は不可能なため、拡張子で判別できるものから対応する。
var imageExtensions = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".gif":  true,
	".webp": true,
}

// IsImageURL は URL がサムネイル対象の画像 URL かどうかを返す：
// http/https で、パスの拡張子が画像系 (大文字小文字は
// 区別しない、クエリ付き可) のときだけ true。プロキシ側
// (/thumb) も同じ判定で入口を絞る。
func IsImageURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Host == "" {
		return false
	}
	return imageExtensions[strings.ToLower(path.Ext(u.Path))]
}

// thumbHTML は画像 URL 1件分のサムネイル要素を生成する (WishList 13)。
// 固定枠 (.thumb-wrap) の中に原寸中継の画像を CSS で縮小して
// 入れる形で、読み込みでレイアウトがずれてツリー表示の既読
// 追跡やジャンプ位置が狂わないようにしている。data-full は
// 鮮明化後のクリックで原寸を開くための元の URL。どちらの
// URL もエスケープ済みのため属性を壊すことはない。
func thumbHTML(imageURL string, mosaic bool) string {
	class := "thumb"
	if mosaic {
		class = "thumb blurred"
	}
	return `<span class="thumb-wrap"><img class="` + class +
		`" src="/thumb?url=` + html.EscapeString(url.QueryEscape(imageURL)) +
		`" data-full="` + html.EscapeString(imageURL) +
		`" loading="lazy" alt="" referrerpolicy="no-referrer"></span>`
}

// renderText はプレーンテキストセグメントを表示する：
// セグメントのエスケープを正規化し、それから URL と >>N
// アンカーをリンク化する。
//
// DAT 本文は投稿者テキストを BBS が既に HTML エスケープした
// 状態で保存している（投稿者の ">" は "&gt;" として、"&" は
// "&amp;" として届く）。そのためセグメントは投稿者の生
// テキストを復元するために1回アンエスケープされ、それから
// 表示用にエスケープされる。アンエスケープが無ければ、
// 保存されたエンティティはすべて2回エスケープされて、ページは
// ">>123" の代わりに "&gt;&gt;123" をそのまま出してしまう。
// アンエスケープが出力にマークアップを混入させることはできない：
// この関数が返すものはすべて再度エスケープされるし、タグ分割
// （RenderBody）は保存形式に対して先に走っているため、投稿者が
// 打った "&lt;a …&gt;" はここではテキストセグメントのままで、
// 打たれたとおりに表示される。エスケープ後の2つの置換は
// 既知の安全なタグだけを挿入する。URL パターンは '<' で
// 止まるため、アンカーパスが挿入したアンカータグを跨ぐことは
// できない。
func renderText(segment string, opts RenderOptions) string {
	return renderPlainText(html.UnescapeString(segment), opts)
}

func renderPlainText(plain string, opts RenderOptions) string {
	escaped := html.EscapeString(plain)
	escaped = anchorPattern.ReplaceAllString(escaped, `<a href="#res$1">&gt;&gt;$1</a>`)
	escaped = urlPattern.ReplaceAllStringFunc(escaped, func(match string) string {
		// 頭無しマッチはその境界ルーン（スキームの前にある1ルーン、
		// テキストの先頭では空）を URL 本体の前に運ぶ。それは
		// 周りの文に属しており、リンクの前に再出力される。完全な
		// http(s) マッチと、テキストのまさに先頭にある頭無しマッチは、
		// 境界ルーンを運ばない。
		prefix, rawURL := "", match
		if !strings.HasPrefix(match, "http") &&
			!strings.HasPrefix(match, "ttp") && !strings.HasPrefix(match, "tp://") {
			_, size := utf8.DecodeRuneInString(match)
			prefix, rawURL = match[:size], match[size:]
		}
		// テキストは既にエスケープ済みのため、URL はそのまま href に
		// 置いても安全である（クエリの "&" は既に "&amp;"）。URL の
		// 直後に打たれた文の句読点は URL の一部ではないため、
		// リンクの外に残る。
		trimmed := strings.TrimRight(rawURL, "。、）」』】")
		suffix := rawURL[len(trimmed):]
		// 頭無し URL（ttp:// とその仲間）は投稿者が書いたとおり
		// 正確に表示される；"h" を取り戻すのは href だけであり、
		// リンクは投稿者が意図した場所へ行く。
		href := trimmed
		switch {
		case strings.HasPrefix(trimmed, "ttps://"):
			href = "https://" + strings.TrimPrefix(trimmed, "ttps://")
		case strings.HasPrefix(trimmed, "ttp://"):
			href = "http://" + strings.TrimPrefix(trimmed, "ttp://")
		case strings.HasPrefix(trimmed, "tp://"):
			href = "http://" + strings.TrimPrefix(trimmed, "tp://")
		}
		rawHref := html.UnescapeString(href)
		if internalHref, ok := resolveInternalAbsoluteURL(rawHref, opts); ok {
			return prefix + `<a href="` + html.EscapeString(internalHref) + `">` + trimmed + `</a>` + suffix
		}
		link := prefix + `<a href="` + href + `" rel="noopener noreferrer" target="_blank">` + trimmed + `</a>`
		// 画像 URL はリンクの下にサムネイルを出す
		// (WishList 13)。href はエスケープ済みテキスト由来のため、
		// プロキシへ渡す元の URL はアンエスケープして戻す
		// (クエリの "&amp;" は "&" が正)。
		if opts.Thumbs && IsImageURL(rawHref) {
			link += thumbHTML(rawHref, opts.Mosaic)
		}
		return link + suffix
	})
	return escaped
}
