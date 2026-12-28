package dat

import (
	"html"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// RenderBody は生の DAT 本文を安全な HTML 断片に変換する。
//
// DAT 本文は本物のマークアップがユーザーテキストに混ざって
// 届く：<br> 改行と、BBS が生成した <a href="...">…</a>
// アンカーである。ここでの規則はホワイトリストのみ：
//
//   - <br> は改行として通る。
//   - <a> は href が安全なときだけ通る：read.cgi リンク
//     （スレ内 #resN ジャンプに変換される）か http/https URL
//     （外部リンク）。それ以外の href はタグを落として
//     テキストを保持する。
//   - それ以外はすべて HTML エスケープされる。投稿者が
//     打った他のタグも含む。
//   - プレーンテキストでは、http/https URL はリンク化されて、
//     >>N アンカーはスレ内ジャンプリンクになる。先頭の
//     "h" 無しで打たれた URL（ttp://、ttps://、tp:// — リンクに
//     せずリンクを投稿する昔からの慣習）もリンク化される。
//     書かれたまま正確に表示し、"h" は href の中だけで
//     復元する（WishList 09）。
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

// RenderBodyWithOptions は RenderBody に表示オプションを追加した関数である。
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
// (WishList 14 の引用返信で使う): <br> は改行に、アンカー等の
// タグは内側テキストだけを残して落とし、実体参照はデコードする。
// 投稿者が打った "<" は DAT では "&lt;" になっているため、タグと
// 間違えて落とされることはない。末尾の空行は落とす
// (引用の後に読み手が書く分のため)。
func PlainBodyText(body string) string {
	text := brTagPattern.ReplaceAllString(body, "\n")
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
	escaped := html.EscapeString(html.UnescapeString(segment))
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
