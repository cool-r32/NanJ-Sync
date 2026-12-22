package dat

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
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

// DefaultMenuTTL は、取得した BBS メニュー — ほんで覚えた
// 板移転 — が再確認されるまで信頼される期間や。
const DefaultMenuTTL = 24 * time.Hour

// menuRetryInterval は同じ URL での失敗後のメニュー取得リトライを
// レート制限するやつや：これが無かったら、メニューに届かへん日に
// 見られる死んだスレ全部がメニューリクエスト1件ずつ食ってまうで。
const menuRetryInterval = 10 * time.Minute

const (
	// maxMenuSize は bbsmenu.html ダウンロードの上限や。
	maxMenuSize = 8 << 20
	// menuFetchTimeout はメニュー / 板移転ページ 1 回の取得上限や。
	menuFetchTimeout = 10 * time.Second
	// maxCachedMenus はプロセス内に保持する BBS メニュー URL 数の上限や。
	maxCachedMenus = 32
)

type menuInflightCall struct {
	done  chan struct{}
	entry menuCacheEntry
}

// resolvedMove は覚えた板移転1件分や：マップキーの場所に
// 前おった板は、今は loc におるんや。
type resolvedMove struct {
	loc Location
	at  time.Time
}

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

// MaxMenuURLs は一度に設定できる BBS メニューの場所の数や
// （WishList 10） — ChMate が提供するのと同じ5スロットやで。
const MaxMenuURLs = 5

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

// menuURLs は configuredRaw (ユーザーの bbsmenu_urls 設定値) に対する
// BBS メニューの場所の実効リストや、設定順やで：使える URL が
// 1つでもあったらそれ、次に静的な MenuURL 上書きを1要素リスト
// として、次に組み込みデフォルトや。どのレベルの使えん値も
// スキップされるで、使われることはあらへん。何も設定されとらん
// かったら単一のデフォルトメニューやで。
func (f *Fetcher) menuURLs(configuredRaw string) []string {
	if urls := ConfiguredMenuURLs(configuredRaw); len(urls) > 0 {
		return urls
	}
	return f.relocationMenuURLs()
}

// relocationMenuURLs は板移転の解決が参照するメニューの実効
// リストや (WishList 06): 解決は内部処理で誰の設定でもないから、
// 静的な MenuURL 上書きか組み込みデフォルト固定やで。
func (f *Fetcher) relocationMenuURLs() []string {
	if ValidMenuURL(f.MenuURL) {
		return []string{strings.TrimSpace(f.MenuURL)}
	}
	return []string{DefaultMenuURL}
}

func (f *Fetcher) menuTTL() time.Duration {
	if f.MenuTTL > 0 {
		return f.MenuTTL
	}
	return DefaultMenuTTL
}

// moveKey は保存済み URL が指す場所で板を特定するやつや：
// スキーム、ホスト、板名や。スレキーはその一部やあらへん —
// 移転は板の性質やからな。
func moveKey(loc Location) string {
	return loc.Scheme + "://" + loc.Host + "/" + loc.Board
}

// rememberedLocation は、このプロセスの前の取得がその板の移転を
// 解決済みで、記憶がまだ新鮮なときに、loc の板の現在のホームを
// 返すやつや。変わるのはスキームとホストだけや；板とスレキーは
// loc 自身のやつやで。
func (f *Fetcher) rememberedLocation(loc Location) (Location, bool) {
	f.moveMu.Lock()
	defer f.moveMu.Unlock()
	move, ok := f.resolved[moveKey(loc)]
	if !ok || time.Since(move.at) > f.menuTTL() {
		return Location{}, false
	}
	moved := move.loc
	moved.Key = loc.Key
	return moved, true
}

// forgetLocation は覚えた移転を捨てるやつや（効かんように
// なったんや — 板はおそらくまた移転したんやろ）。
func (f *Fetcher) forgetLocation(loc Location) {
	f.moveMu.Lock()
	defer f.moveMu.Unlock()
	delete(f.resolved, moveKey(loc))
}

func (f *Fetcher) rememberLocation(from, to Location) {
	f.moveMu.Lock()
	defer f.moveMu.Unlock()
	now := time.Now()
	ttl := f.menuTTL()
	if f.resolved == nil {
		f.resolved = make(map[string]resolvedMove)
	} else {
		for k, v := range f.resolved {
			if now.Sub(v.at) > ttl {
				delete(f.resolved, k)
			}
		}
	}
	f.resolved[moveKey(from)] = resolvedMove{loc: to, at: now}
}

// resolveBoardFrom は loc が指す板の現在のホームを見つけるやつや。
// 移転を確立できんかったら ok は false やで。返される location は
// loc の板とキーを保持するんや；変わるのはスキームとホストだけや。
// 解決は順番に試すで：このプロセスが前に解決した記憶、BBS メニュー、
// ほんで板トップページ自身のリダイレクト/告知や。成功した解決は
// 覚えられるんや。
//
// excludeHost は、現在の呼び出しでこの板についてちょうど失敗した
// ホストを指すやつや（効かんようになった覚えた移転やな）。
// メニューも追跡も、そいつを二度と答えたらあかんのや — メニューは
// 新しい2回目の移転に最大で TTL 分遅れることがあるし、死んだ
// ホストを覚え直したら後の取得全部が同じ失敗をループしてまうで。
// "" は何も除外せん。
func (f *Fetcher) resolveBoardFrom(ctx context.Context, loc Location, excludeHost string) (Location, bool) {
	if moved, ok := f.rememberedLocation(loc); ok && moved.Host != excludeHost {
		return moved, true
	}

	// (1) BBS メニューや。板パス名がキーやで：移転前ドメインの
	// 保存済み URL は、その板に対するメニューの現在の URL に
	// 解決されるんや。設定済みメニュー全部の候補はまずスロット順に
	// 集めるで。ネットワークファミリーの選択はマージしたリスト全体に
	// 対して1回だけやるんや：メニューごとに選んだら、前のメニューの
	// 唯一のエントリ — 別のネットワークにある同名の板かもしれん — が、
	// 後のメニューにある保存済み URL 自身のネットワークを覆い隠して
	// まうからや。スロット順は同ファミリー候補の同点判定では
	// それでも効くで。
	var candidates []Location
	for _, menu := range f.boardMenus(ctx) {
		candidates = append(candidates, menu[loc.Board]...)
	}
	// メニューが現行ホスト (loc.Host) 自身にその板がまだ存在すると示しとる場合、
	// メニュー由来の他ネットワーク同名板への誤誘導（pickBoardHome）は避けるで。
	// ただし 24h キャッシュが古くて実際に移転済みの場合もあるから、
	// 同一ネットワークファミリー限定の trackBoardMove にはフォールスルーするんや。
	locInMenu := false
	for _, c := range candidates {
		if c.Host == loc.Host && c.Host != excludeHost {
			locInMenu = true
			break
		}
	}
	if !locInMenu {
		if current, ok := pickBoardHome(candidates, loc, excludeHost); ok {
			moved := Location{Scheme: current.Scheme, Host: current.Host, Board: loc.Board, Key: loc.Key}
			return moved, true
		}
	}

	// (2) 板トップページ自身や：別のホストへのリダイレクトか、
	// 板の新しいホームへリンクする告知ページやで。
	if moved, ok := f.trackBoardMove(ctx, loc, excludeHost); ok {
		return moved, true
	}
	return Location{}, false
}

// menuCacheEntry はメニュー URL 1件のキャッシュ状態や：最後に
// 成功した取得の内容（利用側が使う両方の形式で）と、取得が
// 最後に成功した時刻と最後に失敗した時刻や。boards が nil の
// エントリは、成功した取得が一度もあらへんやつやで。
type menuCacheEntry struct {
	boards     map[string][]Location // 板名 → 候補ホームや
	categories []MenuCategory        // 同じメニューの閲覧形式や（WishList 05）
	fetchedAt  time.Time             // 最後に成功した取得や
	failAt     time.Time             // 最後に失敗した取得や（リトライをレート制限するで）
	lastUsedAt time.Time             // LRU 追い出し用の最終利用時刻や
}

// getOrRefreshMenu は moveMu をネットワーク I/O 中に保持せんよう、
// URL 単位の in-flight チャネルで並行取得を束ねつつキャッシュを返すで。
func (f *Fetcher) getOrRefreshMenu(ctx context.Context, url string) menuCacheEntry {
	now := time.Now()
	ttl := f.menuTTL()

	f.moveMu.Lock()
	if f.menus == nil {
		f.menus = make(map[string]*menuCacheEntry)
	}
	entry := f.menus[url]
	if entry != nil {
		entry.lastUsedAt = now
		if entry.boards != nil && now.Sub(entry.fetchedAt) <= ttl {
			snap := *entry
			f.moveMu.Unlock()
			return snap
		}
		if !entry.failAt.IsZero() && now.Sub(entry.failAt) < menuRetryInterval {
			snap := *entry
			f.moveMu.Unlock()
			return snap
		}
	}
	if f.menuInflight == nil {
		f.menuInflight = make(map[string]*menuInflightCall)
	}
	if inflight, ok := f.menuInflight[url]; ok {
		f.moveMu.Unlock()
		select {
		case <-inflight.done:
			return inflight.entry
		case <-ctx.Done():
			f.moveMu.Lock()
			var snap menuCacheEntry
			if cur := f.menus[url]; cur != nil {
				snap = *cur
			}
			f.moveMu.Unlock()
			return snap
		}
	}

	call := &menuInflightCall{done: make(chan struct{})}
	f.menuInflight[url] = call
	relocationPrimary := f.relocationMenuURLs()[0]
	f.moveMu.Unlock()

	go func() {
		bgCtx := context.WithoutCancel(ctx)
		completed := false
		defer func() {
			if !completed {
				f.moveMu.Lock()
				delete(f.menuInflight, url)
				close(call.done)
				f.moveMu.Unlock()
			}
		}()

		boards, categories, err := f.fetchMenu(bgCtx, url)
		doneAt := time.Now()

		f.moveMu.Lock()
		delete(f.menuInflight, url)
		entry := f.menus[url]
		if err != nil {
			// 未登録エントリのキャンセルで空エントリを作って有効キャッシュを追い出さへんで。
			if entry == nil && errors.Is(err, context.Canceled) {
				close(call.done)
				completed = true
				f.moveMu.Unlock()
				return
			}
			if entry == nil {
				if len(f.menus) >= maxCachedMenus {
					f.evictOldestMenuLocked()
				}
				entry = &menuCacheEntry{}
				f.menus[url] = entry
			}
			entry.lastUsedAt = doneAt
			if !errors.Is(err, context.Canceled) {
				entry.failAt = doneAt
			}
		} else {
			if entry == nil {
				if len(f.menus) >= maxCachedMenus {
					f.evictOldestMenuLocked()
				}
				entry = &menuCacheEntry{}
				f.menus[url] = entry
			}
			entry.lastUsedAt = doneAt
			entry.boards = boards
			entry.categories = categories
			entry.fetchedAt = doneAt
			entry.failAt = time.Time{}
			if url == relocationPrimary {
				f.lastRelocationBoards = boards
			}
		}
		call.entry = *entry
		close(call.done)
		completed = true
		f.moveMu.Unlock()
	}()

	select {
	case <-call.done:
		return call.entry
	case <-ctx.Done():
		f.moveMu.Lock()
		var snap menuCacheEntry
		if cur := f.menus[url]; cur != nil {
			snap = *cur
		}
		f.moveMu.Unlock()
		return snap
	}
}

func (f *Fetcher) evictOldestMenuLocked() {
	var oldestKey string
	var oldestTime time.Time
	for k, v := range f.menus {
		if oldestKey == "" || v.lastUsedAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.lastUsedAt
		}
	}
	if oldestKey != "" {
		delete(f.menus, oldestKey)
	}
}

func (f *Fetcher) boardMenus(ctx context.Context) []map[string][]Location {
	urls := f.relocationMenuURLs()
	var menus []map[string][]Location
	for _, url := range urls {
		if entry := f.getOrRefreshMenu(ctx, url); entry.boards != nil {
			menus = append(menus, entry.boards)
		}
	}
	if len(menus) == 0 {
		f.moveMu.Lock()
		if f.lastRelocationBoards != nil {
			menus = append(menus, f.lastRelocationBoards)
		}
		f.moveMu.Unlock()
	}
	return menus
}

func (f *Fetcher) fetchMenu(ctx context.Context, url string) (map[string][]Location, []MenuCategory, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, menuFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("build menu request: %w", err)
	}
	req.Header.Set("User-Agent", f.userAgent())
	resp, err := f.httpClient().Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("fetch menu: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("fetch menu: unexpected status %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMenuSize+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read menu body: %w", err)
	}
	if len(body) > maxMenuSize {
		return nil, nil, fmt.Errorf("menu body exceeds %d bytes", maxMenuSize)
	}
	boards := parseBBSMenuAll(body)
	if len(boards) == 0 {
		return nil, nil, fmt.Errorf("menu at %s lists no boards", url)
	}
	return boards, ParseBBSMenuCategories(body), nil
}

type MenuSource struct {
	URL        string
	Categories []MenuCategory
	Failed     bool
}

func (f *Fetcher) fetchMenus(ctx context.Context, configuredRaw string) []MenuSource {
	urls := f.menuURLs(configuredRaw)
	sections := make([]MenuSource, 0, len(urls))
	for _, url := range urls {
		entry := f.getOrRefreshMenu(ctx, url)
		section := MenuSource{URL: url, Categories: entry.categories}
		if entry.boards == nil {
			section.Failed = true
			section.Categories = nil
		}
		sections = append(sections, section)
	}
	return sections
}

// menuBoardSet は設定済み BBS メニューに含まれる全板を BoardKey の集合として返すで。
// 既存の getOrRefreshMenu キャッシュ（TTL あり）に乗るため、スレ表示のたびに
// ネットワーク取得が走ることはあらへん。
func (f *Fetcher) menuBoardSet(ctx context.Context, configuredRaw string) map[string]bool {
	urls := f.menuURLs(configuredRaw)
	set := make(map[string]bool)
	for _, u := range urls {
		entry := f.getOrRefreshMenu(ctx, u)
		for _, locs := range entry.boards {
			for _, loc := range locs {
				set[BoardKey(loc.Host, loc.Board)] = true
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

// hrefPattern は href 属性値にマッチするやつや。引用符付きでも
// 裸でもやで — bbsmenu.html は板リンクを引用符無しで書くんや
// （<A HREF=https://egg.5ch.io/software/>…</A>）。
var hrefPattern = regexp.MustCompile(`(?i)href\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

// hrefValues は HTML テキストから href 属性値を全部取り出すやつや。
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

// ParseBoardURL は板トップ URL — BBS メニューが板にリンクする
// 形式や、"{scheme}://{host}/{board}/" — を板 location として
// 解釈するやつや。それ以外では ok は false やで。メニューブラウザ
// （WishList 05）は板をこの方法でアドレスするんや：メニュー
// エントリは板トップ URL で、板ページはそれを subject 取得に
// 要る location へ解決し直すんや。
func ParseBoardURL(raw string) (Location, bool) {
	return boardLocationFromHref(raw)
}

// MenuBoard は閲覧形式の BBS メニューの板エントリ1件や
// （WishList 05）：メニューが板に与える表示名と、そいつが
// おる場所やで。
type MenuBoard struct {
	Name     string // メニューのリンクテキストからの表示名や
	Location Location
}

// MenuCategory は BBS メニューのカテゴリセクション1つと
// その板や。両方ともメニュー順やで。板はカテゴリを跨いで
// 繰り返されることがあるんや（メニューの おすすめ セクションは
// 板を本拠カテゴリから再掲しとる）；一覧はメニューが提示する
// とおりにそいつらを保持するんや。
type MenuCategory struct {
	Name   string // 最初のヘッダより前に載った板では "" や
	Boards []MenuBoard
}

// menuTokenPattern はカテゴリパースのために bbsmenu.html を
// トークン化するやつや：<B>…</B> カテゴリヘッダか
// <A href=…>…</A> リンクか、先に来た方やで。グループ：1 = ヘッダ
// テキスト、2–4 = href（二重引用符、単一引用符、裸）、5 = リンク
// テキストや。
var menuTokenPattern = regexp.MustCompile(`(?is)<b>(.*?)</b>|<a\s+[^>]*?href\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))[^>]*>(.*?)</a\s*>`)

var menuTagPattern = regexp.MustCompile(`<[^>]*>`)

// menuPlainText はメニューの断片（ヘッダかリンクテキスト）を
// そのプレーンテキストに落とすやつや：内側のタグは落として、
// エンティティはアンエスケープして、空白はトリムするで。
func menuPlainText(fragment string) string {
	return strings.TrimSpace(html.UnescapeString(menuTagPattern.ReplaceAllString(fragment, "")))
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
	current := -1 // 開いとるカテゴリのインデックスや；-1 = まだ無いんや
	for _, m := range menuTokenPattern.FindAllStringSubmatch(text, -1) {
		href := m[2]
		if href == "" {
			href = m[3]
		}
		if href == "" {
			href = m[4]
		}
		if href == "" {
			// <B> ヘッダや：新しいカテゴリを開くで。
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

// pickBoardHome は、その板名に対するメニューの候補ホームから、
// loc の板が今どこにおるかを選ぶやつや。保存済みホスト自身の
// 上にある候補（移転無し）か excludeHost の上にある候補
// （ちょうど失敗した）は対象外や。残りの中では、保存済み URL
// 自身のネットワークファミリーのエントリがメニューの最初の
// エントリに勝つで：板名はネットワークを跨いで一意やあらへんし、
// スレキーは別のネットワークの同名の板では別のスレを意味する
// からや。同ファミリー候補が無かったら、残った最初のエントリを
// 使うんや。最初勝ちのパースがやったのとまったく同じやで。
func pickBoardHome(candidates []Location, loc Location, excludeHost string) (Location, bool) {
	var first Location
	haveFirst := false
	family := hostFamily(loc.Host)
	for _, candidate := range candidates {
		if candidate.Host == loc.Host || candidate.Host == excludeHost {
			continue
		}
		if hostFamily(candidate.Host) == family {
			return candidate, true
		}
		if !haveFirst {
			first, haveFirst = candidate, true
		}
	}
	return first, haveFirst
}

// trackBoardMove は板自身のトップページに板がどこへ行ったかを
// 聞くやつや：リクエストが最終的に別のホストへリダイレクトされるか、
// 旧ホストで配信されるページが新しいホームの板トップへリンク
// しとるか（移転告知やな）のどっちかや。どっちも起きんかったら
// ok は false やで。リクエストはちょうど1回だけや — クロールは
// せん。excludeHost は、空やないとき、この板についてちょうど
// 失敗したホストで、二度と答えたらあかんやつや
// （resolveBoardFrom を見てや）。
func (f *Fetcher) trackBoardMove(ctx context.Context, loc Location, excludeHost string) (Location, bool) {
	fetchCtx, cancel := context.WithTimeout(ctx, menuFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, loc.BoardURL(), nil)
	if err != nil {
		return Location{}, false
	}
	req.Header.Set("User-Agent", f.userAgent())
	resp, err := f.httpClient().Do(req)
	if err != nil {
		return Location{}, false
	}
	defer resp.Body.Close()

	origFamily := hostFamily(loc.Host)
	moved := func(u *neturl.URL) (Location, bool) {
		if !isValidHTTPURL(u) || u.Host == loc.Host || u.Host == excludeHost {
			return Location{}, false
		}
		// 任意外部ホストへの板移転乗っ取りを防ぐため、同一ネットワークファミリーに限定するで。
		if hostFamily(u.Host) != origFamily {
			return Location{}, false
		}
		return Location{Scheme: u.Scheme, Host: u.Host, Board: loc.Board, Key: loc.Key}, true
	}

	// クライアントが追わんかったリダイレクトや（カスタム
	// クライアントは拒否することがあるんや）：Location ヘッダが
	// 移転告知やで。
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		target, err := neturl.Parse(resp.Header.Get("Location"))
		if err != nil {
			return Location{}, false
		}
		if target.Host == "" && resp.Request != nil && resp.Request.URL != nil {
			target = resp.Request.URL.ResolveReference(target)
		}
		return moved(target)
	}
	// クライアントが追ったリダイレクトや：最終 URL が板が
	// 今おる場所やで。
	if resp.Request != nil {
		if newLoc, ok := moved(resp.Request.URL); ok {
			return newLoc, true
		}
	}
	if resp.StatusCode != http.StatusOK {
		return Location{}, false
	}
	// 旧ホスト上の告知ページや：そのリンクをスキャンして、別の
	// ホストにあるこの板のトップを探すで。他の板へのリンクは
	// マッチせん — パスはまさにこの板の名前でなあかんのや。
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMenuSize+1))
	if err != nil || len(body) > maxMenuSize {
		return Location{}, false
	}
	for _, href := range hrefValues(DecodeSJIS(body)) {
		parsed, err := neturl.Parse(strings.TrimSpace(href))
		if err != nil || parsed.Host == "" || parsed.Host == loc.Host {
			continue
		}
		if strings.Trim(parsed.Path, "/") == loc.Board {
			if newLoc, ok := moved(parsed); ok {
				return newLoc, true
			}
		}
	}
	return Location{}, false
}
