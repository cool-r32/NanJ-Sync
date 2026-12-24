package dat

import (
	"html"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// RenderBody は生の DAT 本文を安全な HTML 断片に変換するやつや。
//
// DAT 本文は本物のマークアップがユーザーテキストに混ざって
// 届くんや：<br> 改行と、BBS が生成した <a href="...">…</a>
// アンカーや。ここの規則はホワイトリストのみやで：
//
//   - <br> は改行として通るで。
//   - <a> は href が安全なときだけ通るんや：read.cgi リンク
//     （スレ内 #resN ジャンプに変換される）か http/https URL
//     （外部リンク）や。それ以外の href はタグを落として
//     テキストを保持するで。
//   - それ以外は全部 HTML エスケープされるんや。投稿者が
//     打った他のタグも含むで。
//   - プレーンテキストでは、http/https URL はリンク化されて、
//     >>N アンカーはスレ内ジャンプリンクになるんや。先頭の
//     "h" 無しで打たれた URL（ttp://、ttps://、tp:// — リンクに
//     せんとリンクを投稿する昔からの慣習や）もリンク化されるで、
//     書かれたまま正確に表示して、"h" は href の中だけで
//     復元するんや（WishList 09）。
func RenderBody(body string) string {
	return RenderBodyWithOptions(body, RenderOptions{})
}

// RenderOptions は RenderBodyWithOptions の表示オプションや
// (WishList 13)。ゼロ値が従来の RenderBody と同じ振る舞いやで。
type RenderOptions struct {
	// Thumbs は画像 URL のリンクの下にサムネイル要素を出す
	// かどうかや。画像はサーバーの /thumb プロキシ経由で
	// 中継されるから、閲覧者ブラウザが画像ホストへ直接
	// 接続することはあらへんで。
	Thumbs bool
	// Mosaic はサムネイルにぼかしクラスを付けるかどうかや
	// (ChMate のセーフモード相当)。クリックでの鮮明化は
	// viewer 側の JS がやるで。
	Mosaic           bool
	InternalLinks    bool
	CurrentThread    Location
	CurrentShitaraba ShitarabaLocation
	AllowedBoards    map[string]bool
	// SignThreadLink は内部スレリンク（/thread?url=...）に付与する署名トークン（sig）
	// を生成するコールバックや。nil のときは sig クエリを付けへん。
	SignThreadLink func(threadURL string) string
}

// RenderBodyWithOptions は RenderBody に表示オプションを足したやつや。
func RenderBodyWithOptions(body string, opts RenderOptions) string {
	var out strings.Builder
	rest := body
	for len(rest) > 0 {
		loc := markupPattern.FindStringSubmatchIndex(rest)
		if loc == nil {
			out.WriteString(renderText(rest, opts))
			break
		}
		if loc[0] > 0 {
			out.WriteString(renderText(rest[:loc[0]], opts))
		}
		match := rest[loc[0]:loc[1]]
		if strings.HasPrefix(strings.ToLower(match), "<br") {
			out.WriteString("<br>")
		} else {
			href := ""
			if loc[2] >= 0 {
				href = rest[loc[2]:loc[3]]
			}
			inner := ""
			if loc[4] >= 0 {
				inner = rest[loc[4]:loc[5]]
			}
			out.WriteString(renderAnchor(href, inner, opts))
		}
		rest = rest[loc[1]:]
	}
	return out.String()
}

var (
	brTagPattern   = regexp.MustCompile(`(?i)<br\s*/?>`)
	htmlTagPattern = regexp.MustCompile(`<[^>]*>`)
	markupPattern  = regexp.MustCompile(`(?i)<br\s*/?>|<a\s+[^>]*?href="([^"]*)"[^>]*>(.*?)</a\s*>`)
	anchorPattern  = regexp.MustCompile(`&gt;&gt;(\d+)`)
	// urlPattern は投稿者テキストの中の URL にマッチするやつや。
	// 頭無し形式（ttp://、ttps://、tp://）も含むで、投稿者が
	// リンクをリンクにせんために打つやつやな。完全な http(s) URL は
	// 自身の最初の文字でマッチするんや — その中にある "tp://" が
	// 別のマッチになることは絶対にあらへん。頭無し形式はトークンを
	// 開始せなあかん：その前にあるルーン（かテキストの先頭）は
	// マッチの一部で、リンクの外に再出力されるんや、やから別の
	// スキーム（ftp://、smtp://、…）の中にある "tp://" がそこから
	// 切り出されて http に引っ越しさせられることはあらへん。
	urlPattern = regexp.MustCompile(`https?://[^\s<]+|(^|[^a-zA-Z0-9])(ttps?://|tp://)[^\s<]+`)
)

// PlainBodyText は生の DAT 本文をプレーンテキストに戻すやつや
// (WishList 14 の引用返信で使う): <br> は改行に、アンカー等の
// タグは内側テキストだけを残して落として、実体参照はほどくで。
// 投稿者が打った "<" は DAT では "&lt;" になっとるから、タグと
// 間違えて落とされることはあらへんで。末尾の空行は落とす
// (引用の後に読み手が書く分のためや)。
func PlainBodyText(body string) string {
	text := brTagPattern.ReplaceAllString(body, "\n")
	text = htmlTagPattern.ReplaceAllString(text, "")
	return strings.TrimRight(html.UnescapeString(text), "\n")
}

// imageExtensions はサムネイル対象として扱う画像拡張子や
// (WishList 13)。SVG はスクリプトを含みうるから入れへんし、
// 拡張子の無い CDN URL は判定できへんから対象外や —
// 完全な判定は不可能やから、拡張子で分かるもんから始めるんやで。
var imageExtensions = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".gif":  true,
	".webp": true,
}

// IsImageURL は URL がサムネイル対象の画像 URL かどうかを返す
// んや: http/https で、パスの拡張子が画像系 (大文字小文字は
// 区別せん、クエリ付き可) のときだけ true や。プロキシ側
// (/thumb) も同じ判定で入口を絞るで。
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

// thumbHTML は画像 URL 1件分のサムネイル要素や (WishList 13)。
// 固定枠 (.thumb-wrap) の中に原寸中継の画像を CSS で縮小して
// 入れる形で、読み込みでレイアウトがずれてツリー表示の既読
// 追跡やジャンプ位置が狂わへんようにしとる。data-full は
// 鮮明化後のクリックで原寸を開くための元の URL や。どっちの
// URL もエスケープ済みやから属性を破ることはあらへんで。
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

// renderText はプレーンテキストセグメントを表示するやつや：
// セグメントのエスケープを正規化して、それから URL と >>N
// アンカーをリンク化するんや。
//
// DAT 本文は投稿者テキストを BBS が既に HTML エスケープした
// 状態で保存しとる（投稿者の ">" は "&gt;" として、"&" は
// "&amp;" として届くんや）、やからセグメントは投稿者の生
// テキストを復元するために1回アンエスケープされて、それから
// 表示用にエスケープされるで。アンエスケープが無かったら、
// 保存されたエンティティは全部2回目エスケープされて、ページは
// ">>123" の代わりに "&gt;&gt;123" をそのまま出してまうんや。
// アンエスケープが出力にマークアップを密輸することはできん：
// この関数が返すもんは全部もう一度エスケープされるし、タグ分割
// （RenderBody）は保存形式に対して前に走っとるから、投稿者が
// 打った "&lt;a …&gt;" はここではテキストセグメントのままで、
// 打たれたとおりに表示されるんや。エスケープ後の2つの置換は
// 既知の安全なタグだけを挿入するで。URL パターンは '<' で
// 止まるから、アンカーパスが挿入したアンカータグを跨ぐことは
// できんのや。
func renderText(segment string, opts RenderOptions) string {
	escaped := html.EscapeString(html.UnescapeString(segment))
	escaped = anchorPattern.ReplaceAllString(escaped, `<a href="#res$1">&gt;&gt;$1</a>`)
	escaped = urlPattern.ReplaceAllStringFunc(escaped, func(match string) string {
		// 頭無しマッチはその境界ルーン（スキームの前にある1ルーン、
		// テキストの先頭では空や）を URL 本体の前に運ぶんや；そいつは
		// 周りの文に属しとって、リンクの前に再出力されるで。完全な
		// http(s) マッチと、テキストのまさに先頭にある頭無しマッチは、
		// 境界ルーンを運ばへん。
		prefix, rawURL := "", match
		if !strings.HasPrefix(match, "http") &&
			!strings.HasPrefix(match, "ttp") && !strings.HasPrefix(match, "tp://") {
			_, size := utf8.DecodeRuneInString(match)
			prefix, rawURL = match[:size], match[size:]
		}
		// テキストは既にエスケープ済みやから、URL はそのまま href に
		// 置いても安全や（クエリの "&" は既に "&amp;" や）。URL の
		// 直後に打たれた文の句読点は URL の一部やあらへんから、
		// リンクの外に残るんや。
		trimmed := strings.TrimRight(rawURL, "。、）」』】")
		suffix := rawURL[len(trimmed):]
		// 頭無し URL（ttp:// とその仲間）は投稿者が書いたとおり
		// 正確に表示されるんや；"h" を取り戻すのは href だけや、
		// やからリンクは投稿者が意図した場所へ行くで。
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
		// 画像 URL はリンクの下にサムネイルを出すんや
		// (WishList 13)。href はエスケープ済みテキスト由来やから、
		// プロキシへ渡す元の URL はアンエスケープして戻すで
		// (クエリの "&amp;" は "&" が正や)。
		if opts.Thumbs && IsImageURL(rawHref) {
			link += thumbHTML(rawHref, opts.Mosaic)
		}
		return link + suffix
	})
	return escaped
}
