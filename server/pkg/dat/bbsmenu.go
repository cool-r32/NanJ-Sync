package dat

import (
	"html"
	"net"
	neturl "net/url"
	"regexp"
	"strings"
	"time"
)

// 板移転の解決や。
//
// 5ch の板はたまに別のサーバへ引っ越すんや — ほんで
// 5ch.net → 5ch.io の移行では、ドメインごと別の場所へ行ってもうた。
// お気に入りは古いサーバを指し続けるんや、そこでは現行 DAT も
// oyster アーカイブも両方 404 を返す。一方でスレ自体は板の新しい
// ホームで生きて伸び続けとる；ChMate みたいな専用ブラウザは
// 何も気づかんと読んどる。このファイルはフェッチャに追従させる
// やつや：DAT とアーカイブの両方が 404 のとき（そのときだけや）、
// 板の現在のホームを1回解決して、そこで取得をやり直すんや。
// 保存済み URL は絶対に変わらへん；解決は取得の性質であって、
// お気に入りの性質やあらへん。
//
// 権威ある情報源は BBS メニューや — 専用ブラウザが参照する
// あの https://menu.5ch.io/bbsmenu.html と同じやつやで。
// 1つのファイルに全板が載っとる。BBSPINK の板も含むで（あれは
// ファイルの最後のセクションや；pink 専用メニューは別にあらへん）、
// 各板に現在の URL が付いとるから、保存済み URL がどのドメインを
// 運んどっても、板はそのパス名でマッチできるんや。同じ板名が
// メニュー内の複数のネットワークに存在するときは、保存済み URL
// 自身のネットワークファミリーのエントリが勝つで（pickBoardHome を
// 見てや）：スレキーはその板の中でだけ一意やから、ネットワークを
// 跨ぐと、たまたまキーを共有する別のスレが返ってくるかもしれん。
// メニューは遅延取得されて、プロセス内に1日キャッシュされるんや。
// 更新が失敗したらキャッシュコピーにフォールバックするで。
// メニューで板の場所が分からんときのフォールバックは板自身の
// トップページや：移転はそこを新しいホストへリダイレクトするか、
// そこへリンクする告知ページを残すかのどっちかや。どっちの方法で
// 解決された板も、プロセスの残りの間ずっと覚えとるで（同じ TTL で
// 制限される）、やから移転した板に対する新着チェックの実行は
// スレごとにやのうて1回だけ解決するんや。

// DefaultMenuURL は正規の BBS メニューや。この1ファイルで
// 5ch.io の板も bbspink.com の板も両方カバーしとるで。
const DefaultMenuURL = "https://menu.5ch.io/bbsmenu.html"

// DefaultMenuTTL は取得した BBS メニューおよび板移転記憶の有効期間や。
const DefaultMenuTTL = 24 * time.Hour

// MaxMenuURLs は一度に設定できる BBS メニューの場所の数や
// （WishList 10） — ChMate が提供するのと同じ5スロットやで。
const MaxMenuURLs = 5

// ValidMenuURL は raw が使える BBS メニューの場所かどうかを
// 報告するやつや：ホストのある絶対 http/https URL かどうかや。
// 設定画面はフリーテキストを保存するから（WishList 04）、全ての
// 利用側は使う前に検証して、それ以外 — 空、相対、別のスキーム、
// ただのゴミ — ではデフォルトにフォールバックするんや。
func ValidMenuURL(raw string) bool {
	parsed, err := neturl.Parse(strings.TrimSpace(raw))
	if err != nil || !isValidHTTPURL(parsed) {
		return false
	}
	return true
}

// ConfiguredMenuURLs は生の設定値 — bbsmenu_urls 設定や、
// スロット順に1行1 URL や — を実効メニューリストに落とすやつや：
// エントリはトリムして、使えんやつ（ValidMenuURL を見てや）は
// 落として、重複は最初の出現を残して除去して、結果は MaxMenuURLs で
// 切るんや。空の結果は「使えるメニューが設定されとらん」って
// 意味や；利用側はほしたら、空の単一 URL のときと同じように
// フォールバックするで。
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

// hrefPattern は href 属性値にマッチするやつや。引用符付きでも
// 裸でもやで — bbsmenu.html は板リンクを引用符無しで書くんや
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
// ホームのマッピングにデコードするやつや。板エントリはメニューの
// 板トップへのリンクや：パスが単一セグメントの URL — 板名やな。
// カテゴリヘッダ、サイトリンク、read.cgi へのリンク、メニュー
// ファイル自身はその形をしとらんから無視されるんや。板に対する
// 最初のエントリが勝つで；フェッチャは代わりに候補を全部保持するんや
// （parseBBSMenuAll）、保存済み URL 自身のネットワークのやつを
// 優先できるようにな。
func ParseBBSMenu(raw []byte) map[string]Location {
	all := parseBBSMenuAll(raw)
	boards := make(map[string]Location, len(all))
	for board, candidates := range all {
		boards[board] = candidates[0]
	}
	return boards
}

// parseBBSMenuAll は板名ごとにエントリを全部、メニュー順に
// 保持する ParseBBSMenu や：名前は正当に複数のネットワークに
// 現れることがあるんや（メニューの BBSPINK セクションは 5ch 側も
// 持っとる名前を再利用しとる）、ほんでその間の選択はパーサやのうて
// リゾルバのものやで。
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
// 解釈するやつや：パスが単一セグメントの絶対 http/https URL —
// 板名やな。カテゴリヘッダ、サイトリンク、read.cgi へのリンク、
// メニューファイル自身はその形をしとらんから拒否されるんや。
// 板名にドットが含まれることは絶対にあらへん。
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

// ParseBoardURL は板トップ URL（"{scheme}://{host}/{board}/"）を板 location として解釈するで。
func ParseBoardURL(raw string) (Location, bool) {
	return boardLocationFromHref(raw)
}

type MenuBoard struct {
	Name     string
	Location Location
}

// MenuCategory は BBS メニューのカテゴリセクション1つと
// その板や。両方ともメニュー順やで。板はカテゴリを跨いで
// 繰り返されることがあるんや（メニューの おすすめ セクションは
// 板を本拠カテゴリから再掲しとる）；一覧はメニューが提示する
// とおりにそいつらを保持するんや。
type MenuCategory struct {
	Name   string
	Boards []MenuBoard
}

var menuTokenPattern = regexp.MustCompile(`(?is)<b>(.*?)</b>|<a\s+[^>]*?href\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))[^>]*>(.*?)</a\s*>`)

func menuPlainText(fragment string) string {
	return strings.TrimSpace(html.UnescapeString(htmlTagPattern.ReplaceAllString(fragment, "")))
}

// ParseBBSMenuCategories は bbsmenu.html（Shift_JIS）を
// メニューブラウザ用のカテゴリ一覧にデコードするやつや。
// ファイル自身の構造がパースを駆動するんや：<B> ヘッダが
// カテゴリを開いて、その後の板の形をしたリンクは全部、次の
// ヘッダまでそのカテゴリに属するで。板トップやないリンク
// （サイトリンク、ヘッドラインページ、メニュー自身）は、解決
// パースが使うのと同じ形の規則でスキップされるんや。板が
// 1つも残らんかったカテゴリは落とされるで — ファイルのヘッダ
// 領域には太字の非カテゴリラベルがあって、その「セクション」には
// 板が全く含まれとらんからや。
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

// hostFamily はホストが属するネットワークを指すやつや。
// 5ch.net / 5ch.io / 2ch.net は同一ファミリー ("5ch") とみなし、
// それ以外は登録可能ドメイン (eTLD+1) 単位で比較するで。
// これにより evil.5ch.xyz が 5ch になりすましたり、evil.co.jp が
// good.co.jp に一致したりするのを防ぐんや。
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
// に属するかどうかを返すで。eTLD+1 単位で判定するため偽装ドメインは弾かれるんや。
func Is5chHost(host string) bool {
	fam := hostFamily(host)
	return fam == "5ch" || fam == "bbspink.com"
}

// BoardKey はホストと板名から板集合判定用の正規化キーを作るで。
func BoardKey(host, board string) string {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return h + "/" + strings.TrimSpace(board)
}
