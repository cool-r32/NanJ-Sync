package dat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
	"time"
)

// menuRetryInterval は同じ URL での失敗後のメニュー取得リトライを
// レート制限する：これが無ければ、メニューに届かない日に
// 見られる死んだスレ全部がメニューリクエスト1件ずつ消費してしまう。
const menuRetryInterval = 10 * time.Minute

const (
	maxMenuSize      = 8 << 20
	menuFetchTimeout = 10 * time.Second
	maxCachedMenus   = 32
)

type menuInflightCall struct {
	done  chan struct{}
	entry menuCacheEntry
}

type resolvedMove struct {
	loc Location
	at  time.Time
}

type menuCacheEntry struct {
	boards     map[string][]Location
	categories []MenuCategory
	fetchedAt  time.Time
	failAt     time.Time
	lastUsedAt time.Time
}

// menuURLs は configuredRaw (ユーザーの bbsmenu_urls 設定値) に対する
// BBS メニューの場所の実効リスト（設定順）：使える URL が
// 1つでもあればそれ、次に静的な MenuURL 上書きを1要素リスト
// として、次に組み込みデフォルト。どのレベルの使えない値も
// スキップされ、使われることはない。何も設定されていなければ
// 単一のデフォルトメニューとなる。
func (f *Fetcher) menuURLs(configuredRaw string) []string {
	if urls := ConfiguredMenuURLs(configuredRaw); len(urls) > 0 {
		return urls
	}
	return f.relocationMenuURLs()
}

// relocationMenuURLs は板移転の解決が参照するメニューの実効
// リスト (WishList 06): 解決は内部処理で誰の設定でもないため、
// 静的な MenuURL 上書きか組み込みデフォルト固定。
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

// moveKey は保存済み URL が指す場所で板を特定する：
// スキーム、ホスト、板名。スレキーはその一部ではない —
// 移転は板の性質だからである。
func moveKey(loc Location) string {
	return loc.Scheme + "://" + loc.Host + "/" + loc.Board
}

// rememberedLocation は、このプロセスの前の取得がその板の移転を
// 解決済みで、記憶がまだ新鮮なときに、loc の板の現在のホームを
// 返す。変わるのはスキームとホストだけ；板とスレキーは
// loc 自身のもの。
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

// withBoardRelocation は記憶済み移転先で attempt を実行し、ErrNotFound 時に
// 移転解決（スキーム・ホスト変更をともに許可）して1回だけ再試行する共通ヘルパー。
func (f *Fetcher) withBoardRelocation(
	ctx context.Context,
	origLoc Location,
	resolveTimeout time.Duration,
	attempt func(loc Location, isRetry bool) error,
) error {
	loc := origLoc
	usedMemory := false
	if f != nil {
		if moved, ok := f.rememberedLocation(origLoc); ok {
			loc = moved
			usedMemory = true
		}
	}
	err := attempt(loc, false)
	if err != nil && errors.Is(err, ErrNotFound) && f != nil {
		excludeHost := ""
		if usedMemory {
			f.forgetLocation(origLoc)
			excludeHost = loc.Host
		}
		rctx := ctx
		var cancel context.CancelFunc
		if resolveTimeout > 0 {
			rctx, cancel = context.WithTimeout(ctx, resolveTimeout)
		}
		newLoc, moved := f.resolveBoardFrom(rctx, origLoc, excludeHost)
		if cancel != nil {
			cancel()
		}
		if moved && (newLoc.Host != loc.Host || newLoc.Scheme != loc.Scheme) {
			rerr := attempt(newLoc, true)
			if rerr == nil {
				f.rememberLocation(origLoc, newLoc)
				return nil
			}
			if errors.Is(rerr, ErrForbidden) {
				return rerr
			}
		}
	}
	return err
}

// resolveBoardFrom は loc が指す板の現在のホームを見つける。
// 移転を確立できなければ ok は false。返される location は
// loc の板とキーを保持する；変わるのはスキームとホストだけ。
// 解決は順番に試す：このプロセスが前に解決した記憶、BBS メニュー、
// そして板トップページ自身のリダイレクト/告知。成功した解決は
// 記憶される。
//
// excludeHost は、現在の呼び出しでこの板についてちょうど失敗した
// ホストを指す（効かなくなった記憶済み移転）。
// メニューも追跡も、それを二度と返してはならない — メニューは
// 新しい2回目の移転に最大で TTL 分遅れることがあり、死んだ
// ホストを記憶し直すと後の取得全部が同じ失敗をループしてしまう。
// "" は何も除外しない。
func (f *Fetcher) resolveBoardFrom(ctx context.Context, loc Location, excludeHost string) (Location, bool) {
	if moved, ok := f.rememberedLocation(loc); ok && moved.Host != excludeHost {
		return moved, true
	}

	// (1) BBS メニュー。板パス名がキー：移転前ドメインの
	// 保存済み URL は、その板に対するメニューの現在の URL に
	// 解決される。設定済みメニュー全部の候補はまずスロット順に
	// 集める。ネットワークファミリーの選択はマージしたリスト全体に
	// 対して1回だけ行う：メニューごとに選ぶと、前のメニューの
	// 唯一のエントリ — 別のネットワークにある同名の板かもしれない — が、
	// 後のメニューにある保存済み URL 自身のネットワークを覆い隠して
	// しまうためである。スロット順は同ファミリー候補の同点判定では
	// それでも効く。
	var candidates []Location
	for _, menu := range f.boardMenus(ctx) {
		candidates = append(candidates, menu[loc.Board]...)
	}
	locInMenu := false
	for _, c := range candidates {
		if c.Host == loc.Host && c.Host != excludeHost {
			locInMenu = true
			break
		}
	}
	// メニューが現行ホスト (loc.Host) 自身にその板がまだ存在すると示している場合、
	// メニュー由来の他ネットワーク同名板への誤誘導（pickBoardHome）は避ける。
	// ただし 24h キャッシュが古くて実際に移転済みの場合もあるため、
	// 同一ネットワークファミリー限定の trackBoardMove にはフォールスルーする。
	if !locInMenu {
		if current, ok := pickBoardHome(candidates, loc, excludeHost); ok {
			return Location{Scheme: current.Scheme, Host: current.Host, Board: loc.Board, Key: loc.Key}, true
		}
	}
	if moved, ok := f.trackBoardMove(ctx, loc, excludeHost); ok {
		return moved, true
	}
	return Location{}, false
}

func (f *Fetcher) snapshotMenuCache(url string) menuCacheEntry {
	f.moveMu.Lock()
	defer f.moveMu.Unlock()
	if cur := f.menus[url]; cur != nil {
		return *cur
	}
	return menuCacheEntry{}
}

func (f *Fetcher) ensureMenuEntryLocked(url string) *menuCacheEntry {
	entry := f.menus[url]
	if entry == nil {
		if len(f.menus) >= maxCachedMenus {
			f.evictOldestMenuLocked()
		}
		entry = &menuCacheEntry{}
		f.menus[url] = entry
	}
	return entry
}

// getOrRefreshMenu は moveMu をネットワーク I/O 中に保持しないよう、
// URL 単位の in-flight チャネルで並行取得を束ねつつキャッシュを返す。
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
			return f.snapshotMenuCache(url)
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
			// 未登録エントリのキャンセルで空エントリを作って有効キャッシュを追い出さない。
			if entry == nil && errors.Is(err, context.Canceled) {
				close(call.done)
				completed = true
				f.moveMu.Unlock()
				return
			}
			entry = f.ensureMenuEntryLocked(url)
			entry.lastUsedAt = doneAt
			if !errors.Is(err, context.Canceled) {
				entry.failAt = doneAt
			}
		} else {
			entry = f.ensureMenuEntryLocked(url)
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
		return f.snapshotMenuCache(url)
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
	body, err := readLimited(resp.Body, maxMenuSize, "menu body")
	if err != nil {
		return nil, nil, err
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

// cachedMenuBoardSet は f.menus の既存キャッシュのみを参照して板キー集合を返す。
// 外部 HTTP 通信および lastUsedAt の更新は行わない。
func (f *Fetcher) cachedMenuBoardSet(configuredRaw string) map[string]bool {
	urls := f.menuURLs(configuredRaw)
	f.moveMu.Lock()
	defer f.moveMu.Unlock()
	if len(f.menus) == 0 {
		return nil
	}
	set := make(map[string]bool)
	for _, u := range urls {
		entry := f.menus[u]
		if entry == nil || entry.boards == nil {
			continue
		}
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

// pickBoardHome は、その板名に対するメニューの候補ホームから、
// loc の板が今どこにあるかを選ぶ。保存済みホスト自身の
// 上にある候補（移転無し）か excludeHost の上にある候補
// （ちょうど失敗した）は対象外。残りの中では、保存済み URL
// 自身のネットワークファミリーのエントリがメニューの最初の
// エントリに勝つ：板名はネットワークを跨いで一意ではなく、
// スレキーは別のネットワークの同名の板では別のスレを意味する
// ためである。同ファミリー候補が無ければ、残った最初のエントリを
// 使う。最初勝ちのパースが行ったのとまったく同じである。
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
// 問い合わせる：リクエストが最終的に別のホストへリダイレクトされるか、
// 旧ホストで配信されるページが新しいホームの板トップへリンク
// しているか（移転告知）のどちらか。どちらも起きなければ
// ok は false。リクエストはちょうど1回だけ — クロールは
// しない。excludeHost は、空でないとき、この板についてちょうど
// 失敗したホストで、二度と返してはならない
// （resolveBoardFrom を参照）。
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
		// 任意外部ホストへの板移転乗っ取りを防ぐため、同一ネットワークファミリーに限定する。
		if hostFamily(u.Host) != origFamily {
			return Location{}, false
		}
		return Location{Scheme: u.Scheme, Host: u.Host, Board: loc.Board, Key: loc.Key}, true
	}

	// クライアントが追わなかったリダイレクト（カスタム
	// クライアントは拒否することがある）：Location ヘッダが
	// 移転告知。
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
	// クライアントが追ったリダイレクト：最終 URL が板が
	// 今ある場所である。
	if resp.Request != nil {
		if newLoc, ok := moved(resp.Request.URL); ok {
			return newLoc, true
		}
	}
	if resp.StatusCode != http.StatusOK {
		return Location{}, false
	}
	// 旧ホスト上の告知ページ：そのリンクをスキャンして、別の
	// ホストにあるこの板のトップを探す。他の板へのリンクは
	// マッチしない — パスはまさにこの板の名前でなければならない。
	body, err := readLimited(resp.Body, maxMenuSize, "board page")
	if err != nil {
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
