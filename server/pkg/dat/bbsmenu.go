package dat

import (
	"html"
	"net"
	neturl "net/url"
	"regexp"
	"strings"
	"time"
)

// 板移転の解決。
//
// 5ch の板はたまに別のサーバへ引っ越す — さらに
// 5ch.net → 5ch.io の移行では、ドメインごと別の場所へ移った。
// お気に入りは古いサーバを指し続け、そこでは現行 DAT も
// oyster アーカイブも両方 404 を返す。一方でスレ自体は板の新しい
// ホームで生きて伸び続けている；ChMate のような専用ブラウザは
// 何も意識せず読んでいる。このファイルはフェッチャに追従させる
// 仕組みである：DAT とアーカイブの両方が 404 のとき（そのときだけ）、
// 板の現在のホームを1回解決して、そこで取得をやり直す。
// 保存済み URL は絶対に変わらない；解決は取得の性質であって、
// お気に入りの性質ではない。
//
// 権威ある情報源は BBS メニューである — 専用ブラウザが参照する
// https://menu.5ch.io/bbsmenu.html と同じものだ。
// 1つのファイルに全板が載っている。BBSPINK の板も含む（ファイルの
// 最後のセクションである；pink 専用メニューは別にない）。
// 各板に現在の URL が付いているため、保存済み URL がどのドメインを
// 持っていても、板はそのパス名でマッチできる。同じ板名が
// メニュー内の複数のネットワークに存在するときは、保存済み URL
// 自身のネットワークファミリーのエントリが優先される（pickBoardHome を
// 参照）：スレキーはその板の中でだけ一意なため、ネットワークを
// 跨ぐと、たまたまキーを共有する別のスレが返ってくるおそれがある。
// メニューは遅延取得され、プロセス内に1日キャッシュされる。
// 更新が失敗したらキャッシュコピーにフォールバックする。
// メニューで板の場所が分からないときのフォールバックは板自身の
// トップページである：移転はそこを新しいホストへリダイレクトするか、
// そこへリンクする告知ページを残すかのどちらかになる。どちらの方法で
// 解決された板も、プロセスの残りの間ずっと記憶する（同じ TTL で
// 制限される）。そのため移転した板に対する新着チェックの実行は
// スレごとではなく1回だけ解決する。

// DefaultMenuURL は正規の BBS メニュー。この1ファイルで
// 5ch.io の板も bbspink.com の板も両方カバーしている。
const DefaultMenuURL = "https://menu.5ch.io/bbsmenu.html"

// DefaultMenuTTL は取得した BBS メニューおよび板移転記憶の有効期間。
const DefaultMenuTTL = 24 * time.Hour

// MaxMenuURLs は一度に設定できる BBS メニューの場所の数
// （WishList 10） — ChMate が提供するのと同じ5スロット。
const MaxMenuURLs = 5

// ValidMenuURL は raw が使える BBS メニューの場所かどうかを
// 報告する：ホストのある絶対 http/https URL かどうか。
// 設定画面はフリーテキストを保存するため（WishList 04）、全ての
// 利用側は使う前に検証し、それ以外 — 空、相対、別のスキーム、
// ただのゴミ — ではデフォルトにフォールバックする。
func ValidMenuURL(raw string) bool {
	parsed, err := neturl.Parse(strings.TrimSpace(raw))
	if err != nil || !isValidHTTPURL(parsed) {
		return false
	}
	return true
}

// ConfiguredMenuURLs は生の設定値 — bbsmenu_urls 設定、
// スロット順に1行1 URL — を実効メニューリストに落とす：
// エントリはトリムし、使えないもの（ValidMenuURL を参照）は
// 落とし、重複は最初の出現を残して除去し、結果は MaxMenuURLs で
// 切る。空の結果は「使えるメニューが設定されていない」ことを
// 意味する；利用側はその場合、空の単一 URL のときと同じように
// フォールバックする。
func ConfiguredMenuURLs(raw string) []string {
	var urls []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(raw, "\n") {
		entry := strings.TrimSpace(line)
		if !ValidMenuURL(entry) || seen[entry] {
			continue
		}
		seen[entry] = true
		urls = append(urls, entry)
		if len(urls) == MaxMenuURLs {
			break
		}
	}
	return urls
}

// hrefPattern は href 属性値にマッチする。引用符付きでも
// 裸でもマッチする — bbsmenu.html は板リンクを引用符無しで書く
// （<A HREF=https://egg.5ch.io/software/>…</A>）。
var hrefPattern = regexp.MustCompile(`(?i)href\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

func hrefValues(text string) []string {
	var values []string
	for _, match := range hrefPattern.FindAllStringSubmatch(text, -1) {
		for _, group := range match[1:] {
			if group != "" {
				values = append(values, group)
				break
			}
		}
	}
	return values
}

// ParseBBSMenu は bbsmenu.html（Shift_JIS）を板名 → 現在の
// ホームのマッピングにデコードする。板エントリはメニューの
// 板トップへのリンクである：パスが単一セグメントの URL — 板名。
// カテゴリヘッダ、サイトリンク、read.cgi へのリンク、メニュー
// ファイル自身はその形をしていないため無視される。板に対する
// 最初のエントリが勝つ；フェッチャは代わりに候補を全部保持する
// （parseBBSMenuAll）、保存済み URL 自身のネットワークのものを
// 優先できるようにするためである。
func ParseBBSMenu(raw []byte) map[string]Location {
	all := parseBBSMenuAll(raw)
	boards := make(map[string]Location, len(all))
	for board, candidates := range all {
		boards[board] = candidates[0]
	}
	return boards
}

// parseBBSMenuAll は板名ごとにエントリを全部、メニュー順に
// 保持する ParseBBSMenu である：名前は正当に複数のネットワークに
// 現れることがあり（メニューの BBSPINK セクションは 5ch 側も
// 持つ名前を再利用している）、その間の選択はパーサではなく
// リゾルバの責務である。
func parseBBSMenuAll(raw []byte) map[string][]Location {
	boards := make(map[string][]Location)
	for _, href := range hrefValues(DecodeSJIS(raw)) {
		if loc, ok := boardLocationFromHref(href); ok {
			boards[loc.Board] = append(boards[loc.Board], loc)
		}
	}
	return boards
}

// boardLocationFromHref はメニューリンク1件を板トップとして
// 解釈する：パスが単一セグメントの絶対 http/https URL —
// 板名。カテゴリヘッダ、サイトリンク、read.cgi へのリンク、
// メニューファイル自身はその形をしていないため拒否される。
// 板名にドットが含まれることは絶対にない。
func boardLocationFromHref(href string) (Location, bool) {
	parsed, err := neturl.Parse(strings.TrimSpace(href))
	if err != nil || !isValidHTTPURL(parsed) || parsed.RawQuery != "" || parsed.Fragment != "" {
		return Location{}, false
	}
	board := strings.Trim(parsed.Path, "/")
	if !isValidSegment(board) {
		return Location{}, false
	}
	return Location{Scheme: parsed.Scheme, Host: parsed.Host, Board: board}, true
}

// ParseBoardURL は板トップ URL（"{scheme}://{host}/{board}/"）を板 location として解釈する。
func ParseBoardURL(raw string) (Location, bool) {
	return boardLocationFromHref(raw)
}

type MenuBoard struct {
	Name     string
	Location Location
}

// MenuCategory は BBS メニューのカテゴリセクション1つと
// その板。両方ともメニュー順である。板はカテゴリを跨いで
// 繰り返されることがある（メニューの おすすめ セクションは
// 板を本拠カテゴリから再掲している）；一覧はメニューが提示する
// とおりにそれらを保持する。
type MenuCategory struct {
	Name   string
	Boards []MenuBoard
}

var menuTokenPattern = regexp.MustCompile(`(?is)<b>(.*?)</b>|<a\s+[^>]*?href\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))[^>]*>(.*?)</a\s*>`)

func menuPlainText(fragment string) string {
	return strings.TrimSpace(html.UnescapeString(htmlTagPattern.ReplaceAllString(fragment, "")))
}

// ParseBBSMenuCategories は bbsmenu.html（Shift_JIS）を
// メニューブラウザ用のカテゴリ一覧にデコードする。
// ファイル自身の構造がパースを駆動する：<B> ヘッダが
// カテゴリを開き、その後の板の形をしたリンクは全部、次の
// ヘッダまでそのカテゴリに属する。板トップでないリンク
// （サイトリンク、ヘッドラインページ、メニュー自身）は、解決
// パースが使うのと同じ形の規則でスキップされる。板が
// 1つも残らなかったカテゴリは落とされる — ファイルのヘッダ
// 領域には太字の非カテゴリラベルがあり、その「セクション」には
// 板が全く含まれていないためである。
func ParseBBSMenuCategories(raw []byte) []MenuCategory {
	text := DecodeSJIS(raw)
	var categories []MenuCategory
	current := -1
	for _, m := range menuTokenPattern.FindAllStringSubmatch(text, -1) {
		href := m[2]
		if href == "" {
			href = m[3]
		}
		if href == "" {
			href = m[4]
		}
		if href == "" {
			categories = append(categories, MenuCategory{Name: menuPlainText(m[1])})
			current = len(categories) - 1
			continue
		}
		loc, ok := boardLocationFromHref(href)
		if !ok {
			continue
		}
		if current < 0 {
			categories = append(categories, MenuCategory{})
			current = 0
		}
		name := menuPlainText(m[5])
		if name == "" {
			name = loc.Board
		}
		categories[current].Boards = append(categories[current].Boards, MenuBoard{Name: name, Location: loc})
	}
	kept := categories[:0]
	for _, category := range categories {
		if len(category.Boards) > 0 {
			kept = append(kept, category)
		}
	}
	return kept
}

var twoLabelPublicSuffixes = map[string]struct{}{
	"co.jp": {}, "ne.jp": {}, "or.jp": {}, "ac.jp": {}, "go.jp": {},
	"gr.jp": {}, "ed.jp": {}, "ad.jp": {}, "lg.jp": {},
	"co.uk": {}, "org.uk": {}, "ac.uk": {},
	"com.au": {}, "net.au": {}, "org.au": {},
}

// hostFamily はホストが属するネットワークを指す。
// 5ch.net / 5ch.io / 2ch.net は同一ファミリー ("5ch") とみなし、
// それ以外は登録可能ドメイン (eTLD+1) 単位で比較する。
// これにより evil.5ch.xyz が 5ch になりすましたり、evil.co.jp が
// good.co.jp に一致したりするのを防ぐ。
// (publicsuffix への置換は foo.blogspot.com で現行と不一致が出たため保留中)
func hostFamily(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if net.ParseIP(host) != nil {
		return host
	}
	parts := strings.Split(host, ".")
	if len(parts) < 2 {
		return host
	}
	suffix2 := parts[len(parts)-2] + "." + parts[len(parts)-1]
	regDomain := suffix2
	if len(parts) >= 3 {
		if _, ok := twoLabelPublicSuffixes[suffix2]; ok {
			regDomain = parts[len(parts)-3] + "." + suffix2
		}
	}
	switch regDomain {
	case "5ch.net", "5ch.io", "2ch.net":
		return "5ch"
	default:
		return regDomain
	}
}

// Is5chHost は host が 5ch 系ネットワーク（5ch.net / 5ch.io / 2ch.net / bbspink.com）
// に属するかどうかを返す。eTLD+1 単位で判定するため偽装ドメインは弾かれる。
func Is5chHost(host string) bool {
	fam := hostFamily(host)
	return fam == "5ch" || fam == "bbspink.com"
}

// BoardKey はホストと板名から板集合判定用の正規化キーを作る。
func BoardKey(host, board string) string {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return h + "/" + strings.TrimSpace(board)
}
