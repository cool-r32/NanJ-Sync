package dat

import (
	"html"
	"net/url"
	"path"
	"regexp"
	"strconv"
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
	Mosaic bool
	// InternalLinks は 5ch 系および設定済み BBS MENU の板・スレ URL を
	// NanJ-Sync の内部ルート（/thread・/board）へ変換するかどうかや。
	InternalLinks bool
	// CurrentThread は表示中スレの Location（5ch 系）。
	// 自スレ宛の read.cgi リンク判定に使うで。
	CurrentThread Location
	// CurrentShitaraba は表示中スレが したらば の場合の Location や。
	CurrentShitaraba ShitarabaLocation
	// AllowedBoards は設定済み BBS MENU に含まれる板の集合（キーは BoardKey）。
	AllowedBoards map[string]bool
	// SignThreadLink は内部スレリンク（/thread?url=...）に付与する署名トークン（sig）
	// を生成するコールバックや。nil のときは sig クエリを付けへん。
	SignThreadLink func(threadURL string) string
}

// RenderBodyWithOptions は RenderBody に表示オプションを足した
// やつや。ホワイトリスト規則は RenderBody とまったく同じで、
// Thumbs が有効なときだけ、画像 URL (IsImageURL) のリンクの
// 直後にサムネイル要素が付くんや。サムネイルの src は
// /thumb?url=<元の URL> で、元の URL はクエリエスケープして
// 埋めるから、投稿者テキストが属性を破ることはあらへんで。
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

var brTagPattern = regexp.MustCompile(`(?i)<br\s*/?>`)
var htmlTagPattern = regexp.MustCompile(`<[^>]*>`)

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

// markupPattern は通すことが許された唯一の2タグにマッチする
// やつや：<br> と <a href="...">...</a> や。グループ1が href、
// グループ2が内側テキストやで。
var markupPattern = regexp.MustCompile(`(?i)<br\s*/?>|<a\s+[^>]*?href="([^"]*)"[^>]*>(.*?)</a\s*>`)

// readcgiPostNumber は read.cgi リンクが特定のレス番号を指しとるときだけ
// そのレス番号を返すんや。スレッド自体を指す URL (read.cgi/board/key/) の
// スレキーをレス番号と誤認せんよう、board/key の後ろのセグメントだけを見るで。
func readcgiPostNumber(href string) (string, int, bool) {
	if !strings.Contains(href, "read.cgi") {
		return "", 0, false
	}
	path := href
	if u, err := url.Parse(href); err == nil {
		path = u.Path
	}
	segments, idx, ok := readcgiSegments(path)
	if !ok {
		return "", 0, false
	}
	postIdx := idx + 3
	if idx >= 1 && segments[idx-1] == "bbs" {
		// したらば: /bbs/read.cgi/<category>/<board>/<key>/<postNum>
		postIdx = idx + 4
	}
	if postIdx >= len(segments) {
		return "", 0, false
	}
	rawNum := segments[postIdx]
	if !isAllDigits(rawNum) {
		return "", 0, false
	}
	n, err := strconv.Atoi(rawNum)
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return rawNum, n, true
}

func isAllowedInternalBoard(host, board string, opts RenderOptions) bool {
	if Is5chHost(host) {
		return true
	}
	if len(opts.AllowedBoards) > 0 && opts.AllowedBoards[BoardKey(host, board)] {
		return true
	}
	return false
}

func isSameThreadLocation(target, current Location) bool {
	if current.Key == "" || target.Board != current.Board || target.Key != current.Key {
		return false
	}
	if strings.EqualFold(target.Host, current.Host) {
		return true
	}
	return Is5chHost(target.Host) && Is5chHost(current.Host)
}

func isSameShitarabaLocation(target, current ShitarabaLocation) bool {
	return current.Key != "" &&
		strings.EqualFold(target.Host, current.Host) &&
		target.Category == current.Category &&
		target.Board == current.Board &&
		target.Key == current.Key
}

// resolveInternalAbsoluteURL は絶対 http/https URL を NanJ-Sync 内部リンクへ
// 変換できる場合にその href と true を返すで。対象外は ("", false) や。
func resolveInternalAbsoluteURL(rawHref string, opts RenderOptions) (string, bool) {
	if !opts.InternalLinks {
		return "", false
	}
	// したらばは板 URL の形式が異なるため内部リンク化の対象外や。
	// ただし自スレの特定レスを指す read.cgi リンクだけはスレ内ジャンプにするで。
	if IsShitarabaHost(rawHref) {
		if sloc, ok := ParseShitarabaURL(rawHref); ok && isSameShitarabaLocation(sloc, opts.CurrentShitaraba) {
			if numStr, _, hasNum := readcgiPostNumber(rawHref); hasNum {
				return "#res" + numStr, true
			}
		}
		return "", false
	}
	// 5ch 系および設定済み BBS MENU の板に属する read.cgi スレ URL。
	if loc, ok := ParseThreadURL(rawHref); ok {
		if !isAllowedInternalBoard(loc.Host, loc.Board, opts) {
			return "", false
		}
		numStr, _, hasNum := readcgiPostNumber(rawHref)
		canonURL, okCanon := ThreadURL(rawHref, loc.Key)
		if !okCanon {
			canonURL = loc.ThreadURL(loc.Key)
		}
		if isSameThreadLocation(loc, opts.CurrentThread) {
			if hasNum {
				return "#res" + numStr, true
			}
			// 自スレ宛（レス番号なし）は自スレ先頭への内部リンクにするで。
			return buildInternalThreadHref(canonURL, "", opts) + "#top", true
		}
		return buildInternalThreadHref(canonURL, numStr, opts), true
	}
	// 5ch 系および設定済み BBS MENU に含まれる板トップ URL。
	if loc, ok := ParseBoardURL(rawHref); ok {
		if !isAllowedInternalBoard(loc.Host, loc.Board, opts) {
			return "", false
		}
		return "/board?boardurl=" + url.QueryEscape(loc.BoardURL()), true
	}
	return "", false
}

// resolveRelativeReadcgi は相対パスの read.cgi リンクを解決するで。
// 自スレ宛のレス番号リンクは #resN、他スレ宛は自スレのホストで解決して
// 内部リンクにする（対象外なら ("", false)）。
func resolveRelativeReadcgi(href string, opts RenderOptions) (string, bool) {
	numStr, _, hasNum := readcgiPostNumber(href)
	if !hasNum {
		return "", false
	}
	if !opts.InternalLinks {
		return "#res" + numStr, true
	}
	pathStr := href
	if u, err := url.Parse(href); err == nil {
		pathStr = u.Path
	}
	segments, idx, ok := readcgiSegments(pathStr)
	if !ok {
		return "", false
	}
	// したらば相対形式: ../bbs/read.cgi/<cat>/<board>/<key>/<num>
	if idx >= 1 && segments[idx-1] == "bbs" && idx+3 < len(segments) {
		cat, board, key := segments[idx+1], segments[idx+2], segments[idx+3]
		// 5ch スレ表示中にしたらば相対形式が混入した場合は自スレ扱いせえへん。
		if opts.CurrentThread.Key != "" {
			return "", false
		}
		if opts.CurrentShitaraba.Key == "" ||
			(opts.CurrentShitaraba.Category == cat && opts.CurrentShitaraba.Board == board && opts.CurrentShitaraba.Key == key) {
			return "#res" + numStr, true
		}
		return "", false
	}
	board, key := segments[idx+1], segments[idx+2]
	if !isValidSegment(board) || !isValidSegment(key) {
		return "", false
	}
	if opts.CurrentThread.Key == "" {
		return "#res" + numStr, true
	}
	if opts.CurrentThread.Board == board && opts.CurrentThread.Key == key {
		return "#res" + numStr, true
	}
	if opts.CurrentThread.Scheme != "" && opts.CurrentThread.Host != "" &&
		isAllowedInternalBoard(opts.CurrentThread.Host, board, opts) {
		other := Location{
			Scheme: opts.CurrentThread.Scheme,
			Host:   opts.CurrentThread.Host,
			Board:  board,
			Key:    key,
		}
		return buildInternalThreadHref(other.ThreadURL(key), numStr, opts), true
	}
	return "", false
}

func buildInternalThreadHref(canonURL, postNum string, opts RenderOptions) string {
	target := "/thread?url=" + url.QueryEscape(canonURL)
	if opts.SignThreadLink != nil {
		if sig := strings.TrimSpace(opts.SignThreadLink(canonURL)); sig != "" {
			target += "&sig=" + url.QueryEscape(sig)
		}
	}
	if postNum != "" {
		target += "#res" + postNum
	}
	return target
}

func renderAnchor(href, inner string, opts RenderOptions) string {
	href = html.UnescapeString(strings.TrimSpace(href))
	if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
		if opts.InternalLinks {
			if internalHref, ok := resolveInternalAbsoluteURL(href, opts); ok {
				return `<a href="` + html.EscapeString(internalHref) + `">` + html.EscapeString(html.UnescapeString(inner)) + `</a>`
			}
		} else if numStr, _, ok := readcgiPostNumber(href); ok {
			// ゼロ値オプション（従来互換）では read.cgi＋レス番号を #resN 化するで。
			return `<a href="#res` + numStr + `">` + html.EscapeString(html.UnescapeString(inner)) + `</a>`
		}
		// 入れ子 <a> を防ぐため内側テキストはプレーンエスケープにし、
		// サムネイルは外側リンクの直後に1つだけ出すで (WishList 13)。
		link := `<a href="` + html.EscapeString(href) + `" rel="noopener noreferrer" target="_blank">` + html.EscapeString(html.UnescapeString(inner)) + `</a>`
		if opts.Thumbs && IsImageURL(href) {
			link += thumbHTML(href, opts.Mosaic)
		}
		return link
	}
	// 相対パスの read.cgi リンク（BBS が生成するレスアンカー）。
	if internalHref, ok := resolveRelativeReadcgi(href, opts); ok {
		return `<a href="` + html.EscapeString(internalHref) + `">` + html.EscapeString(html.UnescapeString(inner)) + `</a>`
	}
	// javascript:、data:、sssp:、レス番号なしの相対 read.cgi 等：リンクやあらへん。
	return renderText(inner, opts)
}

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
		loc := nameTagPattern.FindStringIndex(rest)
		if loc == nil {
			out.WriteString(renderNameText(rest))
			break
		}
		if loc[0] > 0 {
			out.WriteString(renderNameText(rest[:loc[0]]))
		}
		candidate := rest[loc[0]:loc[1]]
		switch {
		case nameBoldOpenPattern.MatchString(candidate):
			out.WriteString("<b>")
			stack = append(stack, "b")
		case nameBoldClosePattern.MatchString(candidate):
			closeNameTag(&out, &stack, "b")
		case nameSmallOpenPattern.MatchString(candidate):
			out.WriteString("<small>")
			stack = append(stack, "small")
		case nameSmallClosePattern.MatchString(candidate):
			closeNameTag(&out, &stack, "small")
		case nameItalicOpenPattern.MatchString(candidate):
			out.WriteString("<i>")
			stack = append(stack, "i")
		case nameItalicClosePattern.MatchString(candidate):
			closeNameTag(&out, &stack, "i")
		case nameUnderlineOpenPattern.MatchString(candidate):
			out.WriteString("<u>")
			stack = append(stack, "u")
		case nameUnderlineClosePattern.MatchString(candidate):
			closeNameTag(&out, &stack, "u")
		case nameStrikeOpenPattern.MatchString(candidate):
			out.WriteString("<s>")
			stack = append(stack, "s")
		case nameStrikeClosePattern.MatchString(candidate):
			closeNameTag(&out, &stack, "s")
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
				// 有効な色 style が無いんや：タグを落として、テキストを保持するで。
			} else if m := nameFontOpenPattern.FindStringSubmatch(candidate); m != nil {
				if color, ok := normalizeNameColor(nameAttrValue(m[1], "color")); ok {
					out.WriteString(`<font color="` + color + `">`)
					stack = append(stack, "font")
				}
				// 有効な色が無いんや：タグを落として、テキストを保持するで。
			} else {
				// ホワイトリスト入りのタグやあらへん：テキストとして出すで。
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

// nameTagPattern は名前フィールドの中の候補タグを見つけるやつや。
// 全候補は、通る前にホワイトリストに対して検証されるんや；
// それ以外はテキストとして表示されるで。
var nameTagPattern = regexp.MustCompile(`<[^>]*>`)

var (
	nameBoldOpenPattern       = regexp.MustCompile(`(?i)^<b\s*>$`)
	nameBoldClosePattern      = regexp.MustCompile(`(?i)^</b\s*>$`)
	nameSmallOpenPattern      = regexp.MustCompile(`(?i)^<small\s*>$`)
	nameSmallClosePattern     = regexp.MustCompile(`(?i)^</small\s*>$`)
	nameItalicOpenPattern     = regexp.MustCompile(`(?i)^<i\s*>$`)
	nameItalicClosePattern    = regexp.MustCompile(`(?i)^</i\s*>$`)
	nameUnderlineOpenPattern  = regexp.MustCompile(`(?i)^<u\s*>$`)
	nameUnderlineClosePattern = regexp.MustCompile(`(?i)^</u\s*>$`)
	nameStrikeOpenPattern     = regexp.MustCompile(`(?i)^<s\s*>$`)
	nameStrikeClosePattern    = regexp.MustCompile(`(?i)^</s\s*>$`)
	nameSpanOpenPattern       = regexp.MustCompile(`(?i)^<span(\s[^>]*)?>$`)
	nameSpanClosePattern      = regexp.MustCompile(`(?i)^</span\s*>$`)
	nameFontOpenPattern       = regexp.MustCompile(`(?i)^<font(\s[^>]*)?>$`)
	nameFontClosePattern      = regexp.MustCompile(`(?i)^</font\s*>$`)
	nameAttrPattern           = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>\x60]+))`)
)

// closeNameTag は tag の閉じを出すやつや。その内側で開かれた
// もんを先に全部閉じるから、出力はきちんと入れ子のままやで。
// 開きタグがスタックに無い閉じタグは迷子やから落とされるんや。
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

// nameAttrValue はタグの属性文字列の中で want という名前の
// 最初の属性の値を返すやつや（大文字小文字は区別せん）。無かったら "" や。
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

var (
	anchorPattern = regexp.MustCompile(`&gt;&gt;(\d+)`)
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
