package app

import (
	"context"
	_ "embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	neturl "net/url"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
)

// menuBoardSetProvider は Fetcher の既存 BBS MENU キャッシュから板集合を
// 取得するためのオプショナルインターフェース（テストスタブ互換のため分離）。
type menuBoardSetProvider interface {
	MenuBoardSet(ctx context.Context, configuredRaw string) map[string]bool
}

type viewerPost struct {
	Number   int
	NameHTML template.HTML
	// NameLink はこのレスの名前（トリップを除く）の投稿者抽出
	// URL (WishList 03 / 11)。名前に使えるテキストが無い
	// ときは ""。あるときは名前の span がそれで包まれる
	NameLink string
	// TripHTML はトリップ部分（◆…）を描画したもの
	// (WishList 11)。トリップが無いレスでは空。名前とは
	// 別項目で、TripLink はトリップ単体の抽出 URL
	TripHTML template.HTML
	TripLink string
	Mail     string
	// DateHTML はレスの日付/ID 欄をヘッダ行用に描いたもので、
	// ID / ワッちょい のトークンが抽出リンクになっている
	// (WishList 03)。renderDateHeader が作るもので、生のレス
	// データから直接は絶対に作らない
	DateHTML template.HTML
	// NGName / NGID / NGWatchoi は返信ポップアップからの NG 設定
	// (WishList 25) 用の値：判定と同じ正規化 (NameKey、
	// SplitHeader の ID / ワッチョイ) で、無いときは ""
	NGName    string
	NGID      string
	NGWatchoi string
	BodyHTML  template.HTML
	// IsNew はこの表示の前の既読位置より後に投稿されたレス
	IsNew       bool
	IsMine      bool // 自分の確定済みレス
	IsReplyToMe bool // 自分の確定済みレスへの返信レス（NG・文脈コピーは除外）
	Depth       int  // ツリー表示のインデント深さ; ツリー表示以外では 0
	// Context はツリー表示で新しいレスの隣に出る、グレー表示の
	// アンカー先コピーを示す (ChMate の配置)。コピーは
	// ページ上の本物のレスではない: id="resN" を持たず (本物が
	// ページで唯一のそれを保持するため、ジャンプは相変わらず
	// そこに着く)、ツリー表示の表示済みレス追跡はその id で
	// article を選ぶため、コピーを表示済みに数えることは
	// 絶対ない
	Context bool
	// Aboon は NG で内容を隠したレス (WishList 22)。番号と
	// 「あぼーんやで」だけを見せて、内容は hidden の div に入れて
	// タップで表示できる。id="resN" は保つため、ジャンプと
	// 表示済み追跡はそのまま動く
	Aboon bool
}

type viewerNavLink struct {
	URL   string
	Title string
}

type viewerPageData struct {
	Title  string
	URL    string
	Posts  []viewerPost
	Total  int
	JumpTo int // 読み込み時にジャンプするレス番号; 0 = ジャンプなし
	// JumpFragment は "#res<JumpTo>" (JumpTo が 0 のときは空)。
	// 表示モード切替リンクがそれを持っているため、切り替えても
	// 位置が生き残る: 通常表示を開くと既読位置が末尾まで書き
	// 戻されるため、その後に要求されたツリー表示は store から
	// 未読の先頭を導けなくなる — 代わりにブラウザ自身の
	// フラグメントジャンプがそのレスに着く。全既読スレでは
	// JumpTo は最後のレスで、フラグメントはその着地も切り替え
	// 越しに保つ。template.URL 型なのは "#" がクエリ文字列へ
	// エスケープされないようにするため; 値はジャンプ先の
	// レス番号だけから作られる
	JumpFragment template.URL
	Stale        bool
	Archived     bool
	// Full は 1000件いったスレ: もう書き込めないため DAT落ち
	// 扱いだが、現行 DAT から取れたものなので過去ログ倉庫の
	// お知らせとは別に出す
	Full bool
	// PrevUnread / NextUnread は管理リスト順で未読レスのある
	// 一番近いお気に入りへのリンク; その側に無いときは nil
	PrevUnread *viewerNavLink
	NextUnread *viewerNavLink
	AutoNext   *viewerNavLink
	// Tree はツリー表示 (レスが返信構造順で、Depth でインデント)
	// のとき true。既定の時系列表示とは異なる
	Tree bool
	// CanPost は書き込みリンクを出すかどうか (このサーバーで
	// 書き込みモジュールが有効なとき)
	CanPost bool
	// BoardURL / CanNextThread は次スレ (WishList 17) 用: 板の
	// トップ URL と、次スレ立てリンクを出すかどうか (5ch の板
	// だけ。したらばはスレ立てに対応していない)。
	BoardURL      string
	CanNextThread bool
	// Filter は有効な投稿者抽出 (WishList 03)。ページがスレ
	// 全体を出しているときは nil
	Filter *viewerFilterInfo
	// FilterKind / FilterValue は抽出条件を維持したまま単一スレ新着チェックを行うためにフォームへ埋め込む。
	FilterKind  string
	FilterValue string
	// CanCheckFresh はスレ単位の新着チェックボタンを出すかどうかを示す（お気に入り登録済みかつ DAT 取得有効）。
	CanCheckFresh bool
	// NG はあぼーんした件数 (WishList 22)。あぼーんが無いときは nil
	NG *viewerNGInfo
	// Message はスレ画面の上の注意バナー。返信ポップアップからの
	// NG 追加が失敗したとき (WishList 25)、リダイレクト先の URL に
	// message として付けて戻ってきて、ここで見せる。無いときは空
	Message string
	// CSRFToken は返信ポップアップからの NG 追加フォーム
	// (WishList 25) 用のトークン
	CSRFToken string
	// IsFavorite はお気に入り登録済みスレのとき true。
	// レス内リンク経由で開いた未登録スレでは false になり、既読追跡・
	// 書き込み・AI 要約等の登録済み専用導線を出さない。
	IsFavorite bool
	// LinkSig は未登録スレの表示モード切替リンクへ引き継ぐ署名トークン本体。
	// お気に入り登録済みスレでは空。
	LinkSig string
	// CanSummarizeUnread / CanSummarizeAll / SummarizeStart は AI 要約の導線制御。
	// 未読分のボタンは未読あり・抽出なし・LLM 設定済み・お気に入りのときだけ出す。
	// 全体のボタンは全既読や抽出表示でも（LLM 設定済み・お気に入り・レスありなら）出す。
	CanSummarizeUnread bool
	CanSummarizeAll    bool
	SummarizeStart     int
	// FontStyle は全体のフォントサイズの断片 (WishList 02)
	AppHeader template.HTML
	FontStyle template.HTML
	Theme     string
}

// viewerFilterInfo はバナー用に有効な投稿者抽出を説明する:
// 何を抽出しているか、何件マッチしたか、スレ全体への戻り方
type viewerFilterInfo struct {
	Label    string // "ID: xxx" / "ﾜｯﾁｮｲ xxx" / "名前: xxx" (板データ由来のラベル)
	Count    int
	ClearURL string
}

// viewerNGInfo はバナー用に NG であぼーんした件数 (WishList 22)。
// あぼーんが1件も無いときは nil。
type viewerNGInfo struct {
	Count int
}

//go:embed templates/viewer.html
var rawViewerPageTmpl string

//go:embed assets/viewer.css
var rawViewerCSS string

//go:embed assets/viewer.js
var rawViewerJS string

//go:embed templates/viewer_error.html
var rawViewerErrorTmpl string

var (
	viewerCSS       = normalizeLF(rawViewerCSS)
	viewerJS        = normalizeLF(rawViewerJS)
	viewerPageTmpl  = template.Must(template.New("thread-view").Parse(buildViewerPageTemplate()))
	viewerErrorTmpl = template.Must(template.New("thread-view-error").Parse(buildViewerErrorTemplate()))
)

func replaceOnceOrPanic(src, placeholder, value string) string {
	if n := strings.Count(src, placeholder); n != 1 {
		panic("expected exactly 1 occurrence of " + placeholder + ", got " + strconv.Itoa(n))
	}
	return strings.Replace(src, placeholder, value, 1)
}

func parseNamedSections(src string) map[string]string {
	sections := make(map[string]string)
	const prefix = "// --- section:"
	const suffix = " ---"
	lines := strings.SplitAfter(src, "\n")
	var current string
	var buf strings.Builder
	flush := func() {
		if current == "" {
			return
		}
		if _, dup := sections[current]; dup {
			panic("duplicate section: " + current)
		}
		sections[current] = buf.String()
		buf.Reset()
	}
	for _, line := range lines {
		trimmed := strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(trimmed, prefix) && strings.HasSuffix(trimmed, suffix) {
			name := strings.TrimSuffix(strings.TrimPrefix(trimmed, prefix), suffix)
			if name == "" {
				panic("empty section name")
			}
			flush()
			current = name
			continue
		}
		if current == "" {
			if strings.TrimSpace(line) != "" {
				panic("content before first section header")
			}
			continue
		}
		buf.WriteString(line)
	}
	flush()
	return sections
}

func buildViewerPageTemplate() string {
	tmpl := normalizeLF(rawViewerPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__VIEWER_CSS__*/", viewerCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__VIEWER_NOTICE_JS__*/", autoDismissNoticeJS("thread-message"))
	sections := parseNamedSections(viewerJS)
	for _, name := range []string{"toolbar", "thumb", "aboon", "search", "floatbar", "tree-seen", "anchor-popup", "bfcache"} {
		body, ok := sections[name]
		if !ok {
			panic("missing viewer JS section: " + name)
		}
		tmpl = replaceOnceOrPanic(tmpl, "/*__VIEWER_JS_"+name+"__*/", body)
	}
	return tmpl
}

func buildViewerErrorTemplate() string {
	tmpl := normalizeLF(rawViewerErrorTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	return replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
}

// handleThreadView はお気に入りスレ1件をブラウザに描いて、取得が
// 成功したら既読位置を store に書き戻す。通常表示はスレを
// 末尾まで既読にする (v1); ツリー表示は構造を覗くもの — 新しい
// レスは読み通すために並んでいるのではなく返信ツリーのあちこちに
// 散らばっている — そのためその書き戻しは Count を更新するだけで、
// 既読位置はあった場所のまま。その代わりツリーページは、実際に
// 表示されたレスを追跡して一番大きいものを /threads/viewed に報告
// するスクリプトを持っており、それが表示された分ちょうどだけ
// 位置を進める (handleThreadViewed を参照)
type threadViewState struct {
	s                   *Server
	w                   http.ResponseWriter
	r                   *http.Request
	username            string
	threadURL           string
	linkSig             string
	record              store.ThreadRecord
	isFavorite          bool
	oldRead             int64
	allowedBoards       map[string]bool
	allowedBoardsLoaded bool
	prevUnread          *store.ThreadRecord
	nextUnread          *store.ThreadRecord
	result              *dat.Result
	total               int
	jumpTo              int
	filterKind          string
	filterValue         string
	filterActive        bool
	treeMode            bool
}

func (st *threadViewState) loadAllowedBoards() map[string]bool {
	if st.allowedBoardsLoaded {
		return st.allowedBoards
	}
	st.allowedBoardsLoaded = true
	if provider, ok := st.s.menu.(menuBoardSetProvider); ok {
		bbsMenuRaw, berr := st.s.store.BBSMenuURLs(st.r.Context(), st.username)
		if berr != nil {
			log.Printf("viewer: bbsmenu 設定取れんかったわ: %v", berr)
		}
		menuCtx, cancel := context.WithTimeout(st.r.Context(), 1*time.Second)
		st.allowedBoards = provider.MenuBoardSet(menuCtx, bbsMenuRaw)
		cancel()
	}
	return st.allowedBoards
}

func (st *threadViewState) resolveTarget() bool {
	record, isFavorite, err := st.s.store.GetThread(st.r.Context(), st.username, st.threadURL)
	if err != nil {
		http.Error(st.w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("viewer: スレ取れんかったわ: %v", err)
		return false
	}
	st.record = record
	st.isFavorite = isFavorite

	// 保存済みお気に入り、またはレス本文リンク経由の未登録スレを表示する。
	// 未登録スレはオープンプロキシ化と直打ち閲覧を防ぐため、
	// (1) 認証済み、(2) サーバーがレス本文の内部リンク生成時に発行した HMAC 署名 (sig) 一致、
	// (3) 同一オリジン遷移（Sec-Fetch-Site があれば same-origin のみ・none/cross-site 拒否、先読み拒否）、
	// (4) 5ch 系ホストまたは設定済み BBS MENU に含まれる板の read.cgi URL（したらば対象外）
	// のすべてを満たす場合のみ許可し、お気に入りへの自動追加はしない。
	if !isFavorite {
		if !isStrictSameOriginNavigation(st.r) || isPrefetchRequest(st.r) || dat.IsShitarabaHost(st.threadURL) {
			http.NotFound(st.w, st.r)
			return false
		}
		loc, ok := dat.ParseThreadURL(st.threadURL)
		if !ok {
			http.NotFound(st.w, st.r)
			return false
		}
		if !dat.Is5chHost(loc.Host) {
			boards := st.loadAllowedBoards()
			if !boards[dat.BoardKey(loc.Host, loc.Board)] {
				http.NotFound(st.w, st.r)
				return false
			}
		}
		sig := strings.TrimSpace(st.r.URL.Query().Get("sig"))
		if !st.s.verifyThreadLinkSig(st.username, st.threadURL, sig) {
			http.NotFound(st.w, st.r)
			return false
		}
		st.linkSig = sig
	}
	// 隣の未読スレは、この表示の書き戻しの「前」に保存リストから
	// 選ぶ。そうでなければ隣の集合が、ユーザーがお気に入りリストで
	// 見た未読状態と合わなくなる。findUnreadNeighbors はその
	// リストをリストページの表示順 (星ランク、次にタイトル) で
	// 歩く
	if isFavorite {
		st.oldRead = record.Read
		if threads, lerr := st.s.store.ListThreads(st.r.Context(), st.username); lerr == nil {
			showArchived, serr := st.s.store.ShowArchivedThreads(st.r.Context(), st.username)
			if serr != nil {
				showArchived = true
			}
			st.prevUnread, st.nextUnread = findUnreadNeighborsFiltered(threads, st.threadURL, showArchived)
		} else {
			log.Printf("viewer: 隣接スレ用の一覧取れんかったわ: %v", lerr)
		}
	}
	return true
}

func (st *threadViewState) loadThread() bool {
	if st.s.dat == nil {
		st.s.renderViewerError(st.w, st.r, http.StatusServiceUnavailable, st.threadURL, "スレ閲覧はこのサーバーでは使えんのや")
		return false
	}
	checkFresh, cerr := st.s.store.CheckFreshOnOpen(st.r.Context(), st.username)
	if cerr != nil {
		log.Printf("viewer: 開いたときの新着チェック設定取れんかったわ: %v", cerr)
	}
	var result *dat.Result
	var err error
	// 開いたときの新着チェック (既定 OFF): OFF だと保存している
	// dat だけ表示して、ネットワークには触らない。キャッシュに
	// 無ければ普通の Fetch に落とす (何も表示できないため)。
	// ON だと今まで通り、開くときに差分だけ取りに行く。
	// 例外が1つある (ズレ検出時の取得、§10.12): 同期は Count
	// だけを進めて DAT キャッシュには触らないため、「サーバーは
	// Count まで知っているのに、キャッシュはそこまで無い」状態が
	// 生まれる。そのままキャッシュだけ出すと、新着は表示されず・
	// 強調されず・既読もキャッシュの末尾までしか進まない (調査
	// 報告書 nanjsync-viewer-stale-investigation.md 参照)。そのため
	// Count がキャッシュの最終レス番号を追い越したときだけ、
	// キャッシュミスのときと同じ普通の Fetch に落とす。取得に
	// 失敗したら Fetch 自身がキャッシュ + Stale で代用するため、
	// 表示は今より悪くならない。ただし、取得しても揃わないと
	// 分かっているスレは対象外 — 開くたびに無駄な取得を繰り返
	// さないため:
	//   - IsDead なスレ (DAT落ちの記録があるか、Count が 1000
	//     に届いている。store の死んだスレの定義そのまま)
	//   - キャッシュ自体が過去ログ倉庫 (oyster) 由来のスレ:
	//     現行 DAT はもう無いと取得時に分かっている。プリフィル
	//     経由でキャッシュだけ入って記録がまだ無い場合も、
	//     こちらで拾える
	if !checkFresh {
		if cached, found, ferr := st.s.dat.FetchCached(st.r.Context(), st.threadURL); ferr == nil && found {
			result = cached
			if st.isFavorite &&
				st.record.Count > int64(cached.Thread.LastPostNumber()) &&
				!st.record.IsDead() &&
				cached.Source != dat.SourceOyster {
				result = nil
			}
		}
	}
	if result == nil {
		result, err = st.s.dat.Fetch(st.r.Context(), st.threadURL)
	}
	if err != nil {
		message := "DAT 取れんかったわ…"
		if errors.Is(err, dat.ErrForbidden) {
			message = forbiddenHostPrefix(st.threadURL, "") + "取得を拒否されたわ（403）。このスレはスマホで読んでや"
		} else if errors.Is(err, dat.ErrNotFound) {
			message = "DAT があらへんかったわ（DAT落ち先にも無いわ）"
		}
		log.Printf("viewer: %s 取れんかったわ: %v", st.threadURL, err)
		st.s.renderViewerError(st.w, st.r, http.StatusBadGateway, st.threadURL, message)
		return false
	}
	st.result = result
	// 合計はレス番号単位 (最後のレスの番号) で、保存された
	// Read/Now/Count の単位。5ch の DAT ではそれはレス数と
	// 等しい; 生の形が削除されたレスの行を落とす板 (したらば)
	// では、生き残ったレスの数はそれを過小評価して、ChMate の
	// カウンタと単位が混ざってしまう
	st.total = result.Thread.LastPostNumber()
	return true
}

func (st *threadViewState) resolveJumpAndFilter() {
	// ジャンプ先は、この表示の書き戻しの「前」の既読位置から
	// 決める; 書き戻しの後はスレは末尾まで既読で、ジャンプする
	// 先は無くなる。3ケース:
	//   - 未読レスが残っている (前の位置があって合計に届いていない):
	//     最初の未読レスに着く。
	//   - 全既読 (前の位置がもう合計をカバーしている): 最後の
	//     レスに着く。専用ブラウザが読み通したスレを開く
	//     やり方。
	//   - 初回オープン (前の位置が無い): ジャンプなし — スレは
	//     先頭から読む。初回オープンは「全既読」ではない。まだ
	//     何も既読にマークされていなくても同じ
	switch {
	case st.oldRead >= 1 && st.oldRead < int64(st.total):
		// 最初の未読レスに着く: 既読位置より先の最小のレス
		// 番号。(素の数字としての oldRead+1 ではない: 番号に
		// 隙間のある板では、その番号は着く要素の無い削除済み
		// レスかもしれない。隙間の無いスレでは両者は同じ)
		for _, p := range st.result.Thread.Posts {
			if int64(p.Number) > st.oldRead {
				st.jumpTo = p.Number
				break
			}
		}
	case st.total > 0 && st.oldRead >= int64(st.total):
		st.jumpTo = st.total
	}

	// 投稿者抽出 (WishList 03 / 11): ?filter=<kind>&fv=<value>
	// でページが1人の投稿者のレスに絞られる — 各レスの名前、
	// トリップ、ID、ワッちょいのリンクがこの URL を作る。
	// 項目は個別抽出：名前は名前のみ、トリップはトリップ
	// のみで絞る。未知の kind や空の値は抽出ではなく、
	// ページは前とまったく同じに全体を描く
	st.filterKind = strings.TrimSpace(st.r.URL.Query().Get("filter"))
	st.filterValue = st.r.URL.Query().Get("fv")
	st.filterActive = st.filterValue != "" &&
		(st.filterKind == "id" || st.filterKind == "watchoi" || st.filterKind == "name" || st.filterKind == "trip")
	if st.filterActive {
		// 抽出中は意味のある着地レスは無い: 最初の未読
		// レスが出ていない可能性があるため
		st.jumpTo = 0
	}
	// 「新着」の分離 (H2): 書き戻し前の既読位置より後のレスは
	// 新着で、makeViewerPost がレスごとにマークする (ツリー
	// 表示では buildTreeViewPosts が独自のブロックに集める)。
	// 初めて開かれるスレ (oldRead == 0) は全レスが新着:
	// 未読一覧が「未読 N 件」と出しているのに開いたら何も
	// 新着でない、は整合しないため (2026-12-11 運用者判断)。
	// 着地ジャンプだけは初読では行わない (先頭から読む)。
	// この分離は以前は
	// ページ上部のジャンプリンクナビにも供給していた; その
	// ナビはもう無い (自動ジャンプが最初の新着レスに
	// 着くため)、そのため境界値はもうテンプレートに渡されない。
	// 書き戻し自体は変わっていない
}

func (st *threadViewState) applySideEffects() {
	// ツリー表示はレスを返信構造順に並べる。モードはここで
	// 決める。書き戻しの範囲も決めるため。表示モードは
	// ちょうど1つだけあり、全体の既定表示設定に保持される:
	// このページの明示的な ?view= 切替はその設定を書き換える
	// (設定フォームも同じ値を編集する)、そのため全スレが同じ
	// 開き方をして、スレごとのモード記憶はない。明示的な
	// 切替が無ければ、保存された設定が適用される。切替
	// リンクが出す正確な値 ("tree" / "normal") だけが切替として
	// 数えられる: それ以外の ?view= 値は切替ではないため、この
	// 表示を切り替えず、全体モードも書き換えない
	// (設定はユーザー別、WishList 06)
	// GET の副作用 (表示モード保存・既読進行) は同一オリジン
	// からの遷移でのみ行う (決定事項15)。他サイトの <img>
	// やリンクで既読を潰されないようにするため。表示自体は
	// cross-site でもそのまま出す (読むだけは無害)。
	sideEffects := sameOriginRequest(st.r)
	if st.isFavorite && sideEffects {
		if err := st.s.store.SetThreadArchived(st.r.Context(), st.username, st.threadURL, st.result.Source == dat.SourceOyster || st.total >= 1000); err != nil {
			log.Printf("viewer: %s DAT落ちの印付けられんかったわ: %v", st.threadURL, err)
		}
	}
	switch viewParam := st.r.URL.Query().Get("view"); viewParam {
	case "tree", "normal":
		st.treeMode = viewParam == "tree"
		if sideEffects {
			if err := st.s.store.SetDefaultViewTree(st.r.Context(), st.username, st.treeMode); err != nil {
				// このページは切り替えたモードで描かれるまま;
				// 遅れるのは保存されたモードだけ
				log.Printf("viewer: 表示モード保存できんかったわ: %v", err)
			}
		}
	default:
		if defaultTree, derr := st.s.store.DefaultViewTree(st.r.Context(), st.username); derr != nil {
			log.Printf("viewer: 既定の表示設定取れんかったわ: %v", derr)
		} else {
			st.treeMode = defaultTree
		}
	}

	if st.isFavorite && st.total > 0 && sideEffects {
		// 書き戻しはレス番号 (位置) で定義され、表示順では
		// 絶対ない。通常表示はスレを末尾まで既読にする;
		// ツリー表示はしてはならない — レスが並び替わっているため、
		// 開くことは新しいレスを読んだことにはならない。保存
		// された Read/Now をそのまま返し (max-merge はそれらに
		// 触らない)、Count だけを取得した合計に更新する。
		// 新着チェックがやるのと同じ
		readPos, nowPos := int64(st.total), int64(st.total)
		if st.treeMode || st.filterActive {
			// ツリー表示はレスを並び替え、抽出は1人の
			// 投稿者の分だけ出すため、どちらを開いてもスレを
			// 読み通したことにはならない: 両方とも既読位置は
			// そのままにして、Count だけ更新する
			readPos, nowPos = st.oldRead, st.record.Now
		}
		if _, err := st.s.store.UpdateThreadProgress(st.r.Context(), st.username, st.threadURL, readPos, nowPos, int64(st.total)); err != nil {
			// ページ自体は問題ない; 遅れるのは共有の既読
			// 位置だけ。ログして続ける
			log.Printf("viewer: %s への書き戻しできんかったわ: %v", st.threadURL, err)
		}
		// 読み込み履歴 (WishList 18): この表示を履歴に残す。
		// 書き戻しと同じ条件 — 同一オリジンの通常表示だけ。
		// ツリー表示でも開いたこと自体は残す。
		// 失敗してもページは壊さない (ログだけ)
		if err := st.s.store.RecordRead(st.r.Context(), st.username, st.threadURL, st.record.Title); err != nil {
			log.Printf("viewer: 読み込み履歴残せんかったわ %s: %v", st.threadURL, err)
		}
	}
}

func (st *threadViewState) buildPageData() viewerPageData {
	title := st.result.Thread.Title
	if title == "" {
		title = st.record.Title
	}
	renderOpts := dat.RenderOptions{
		InternalLinks: true,
		AllowedBoards: st.loadAllowedBoards(),
		SignThreadLink: func(targetURL string) string {
			return st.s.signThreadLink(st.username, targetURL)
		},
	}
	if sloc, ok := dat.ParseShitarabaURL(st.threadURL); ok {
		renderOpts.CurrentShitaraba = sloc
	} else if loc, ok := dat.ParseThreadURL(st.threadURL); ok {
		renderOpts.CurrentThread = loc
	}
	if st.s.thumbs != nil {
		if enabled, terr := st.s.store.ThumbEnabled(st.r.Context(), st.username); terr != nil {
			log.Printf("viewer: サムネイル設定取れんかったわ: %v", terr)
		} else {
			renderOpts.Thumbs = enabled
		}
		if renderOpts.Thumbs {
			if mosaic, terr := st.s.store.ThumbMosaic(st.r.Context(), st.username); terr != nil {
				log.Printf("viewer: モザイク設定取れんかったわ: %v", terr)
				renderOpts.Mosaic = true
			} else {
				renderOpts.Mosaic = mosaic
			}
		}
	}

	idCounts := computeThreadIDCounts(st.result.Thread.Posts)

	var posts []viewerPost
	switch {
	case st.filterActive:
		for _, p := range st.result.Thread.Posts {
			if postMatchesFilter(p, st.filterKind, st.filterValue) {
				posts = append(posts, makeViewerPostWithIDCount(p, st.oldRead, st.isFavorite, st.threadURL, st.linkSig, renderOpts, idCounts.forPost(p.Number)))
			}
		}
	case st.treeMode:
		// ツリー表示は同じレスを時系列ではなく返信構造順に出す。新着の
		// 分離、ジャンプ先、#resN の id は通常表示と共有のため、
		// アンカーは両方で効き続ける; 違うのは順序と書き戻しの
		// 範囲 (上記) だけ
		posts = buildTreeViewPosts(st.result.Thread.Posts, st.oldRead, st.isFavorite, st.threadURL, st.linkSig, renderOpts, idCounts)
	default:
		posts = make([]viewerPost, 0, len(st.result.Thread.Posts))
		for _, p := range st.result.Thread.Posts {
			posts = append(posts, makeViewerPostWithIDCount(p, st.oldRead, st.isFavorite, st.threadURL, st.linkSig, renderOpts, idCounts.forPost(p.Number)))
		}
	}

	// NG (WishList 22) と ID 回数による自動あぼーん:
	// ルールと閾値をそれぞれ独立に読み込み、片方が取れなくてもページは壊さない。
	// 抽出フィルタのあとに、スレ全体集計 (idCounts) を使ってあぼーんを適用する。
	var ngInfo *viewerNGInfo
	var hidden map[int]bool
	rules, rerr := st.s.store.ListNGRules(st.r.Context(), st.username)
	if rerr != nil {
		log.Printf("viewer: NGルール取れんかったわ: %v", rerr)
	}
	idThreshold, terr := st.s.store.NGIDCountThreshold(st.r.Context(), st.username)
	if terr != nil {
		log.Printf("viewer: ID回数あぼーん閾値取れんかったわ: %v", terr)
		idThreshold = 0
	}
	chain := false
	if len(rules) > 0 || idThreshold >= ngIDCountMinActiveThreshold {
		var cerr error
		chain, cerr = st.s.store.NGChainAboon(st.r.Context(), st.username)
		if cerr != nil {
			log.Printf("viewer: 連鎖あぼーん設定取れんかったわ: %v", cerr)
		}
		hidden = computeAboonSetWithIDThreshold(st.result.Thread.Posts, rules, chain, idCounts, idThreshold)
		var ngCount int
		posts, ngCount = applyAboon(posts, hidden)
		if ngCount > 0 {
			ngInfo = &viewerNGInfo{Count: ngCount}
		}
	}

	// お気に入りスレのみ自分の確定済みレス・返信レスを判定して目印を付与する。
	if st.isFavorite {
		ownNums, oerr := st.s.store.ListUserThreadPostNumbers(st.r.Context(), st.username, st.threadURL)
		if oerr != nil {
			log.Printf("viewer: 自分のレス番号取得失敗 %s: %v", st.threadURL, oerr)
		}
		ownSet, replySet, replyNums := computeThreadReplies(st.threadURL, st.result.Thread.Posts, ownNums, hidden)
		if sameOriginRequest(st.r) {
			if serr := st.s.store.SetThreadReplies(st.r.Context(), st.username, st.threadURL, replyNums); serr != nil {
				log.Printf("viewer: 返信検出結果保存失敗 %s: %v", st.threadURL, serr)
			}
		}
		if len(ownSet) > 0 {
			for i := range posts {
				posts[i].IsMine = ownSet[posts[i].Number]
				if !posts[i].Context && !posts[i].Aboon {
					posts[i].IsReplyToMe = replySet[posts[i].Number]
				}
			}
		}
	}

	var filterInfo *viewerFilterInfo
	if st.filterActive {
		clearURL := "/thread?url=" + neturl.QueryEscape(st.threadURL)
		if st.linkSig != "" {
			clearURL += "&sig=" + neturl.QueryEscape(st.linkSig)
		}
		filterInfo = &viewerFilterInfo{
			Label:    filterLabel(st.filterKind, st.filterValue),
			Count:    len(posts),
			ClearURL: clearURL,
		}
	}

	var jumpFragment template.URL
	if st.jumpTo > 0 {
		jumpFragment = template.URL("#res" + strconv.Itoa(st.jumpTo))
	}

	// AI 要約の開始レス番号は、この表示時点の既読位置（oldRead）から決める。
	// 通常表示は上で既読位置が末尾まで書き戻されるため、クライアントから
	// この開始番号を POST に含めて渡す。未読分は未読あり・抽出なし・
	// LLM 設定済み・お気に入りのときだけ出し、全体要約は全既読や抽出表示
	// でも（LLM 設定済み・お気に入り・レスありなら）出す。
	summarizeStart := 0
	if st.isFavorite && st.total > 0 && st.oldRead < int64(st.total) {
		for _, p := range st.result.Thread.Posts {
			if int64(p.Number) > st.oldRead {
				summarizeStart = p.Number
				break
			}
		}
	}

	_, canPostUser, _, err := st.s.postAccess(st.r.Context(), st.username)
	if err != nil {
		log.Printf("書き込み権限判定でエラーや: %v", err)
		canPostUser = false
	}
	data := viewerPageData{
		Title:              title,
		URL:                st.threadURL,
		Posts:              posts,
		Total:              st.total,
		JumpTo:             st.jumpTo,
		JumpFragment:       jumpFragment,
		Stale:              st.result.Stale,
		Archived:           st.result.Source == dat.SourceOyster,
		Full:               st.total >= 1000,
		Tree:               st.treeMode && !st.filterActive,
		IsFavorite:         st.isFavorite,
		LinkSig:            st.linkSig,
		CanPost:            st.isFavorite && canPostUser && post.PostableThreadURL(st.threadURL),
		CanCheckFresh:      st.isFavorite && st.s.dat != nil,
		Filter:             filterInfo,
		NG:                 ngInfo,
		Message:            st.r.URL.Query().Get("message"),
		CSRFToken:          csrfTokenFromContext(st.r),
		CanSummarizeUnread: st.isFavorite && st.s.llm != nil && summarizeStart > 0 && !st.filterActive,
		CanSummarizeAll:    st.isFavorite && st.s.llm != nil && st.total > 0,
		SummarizeStart:     summarizeStart,
		AppHeader:          st.s.appHeader(st.r),
		FontStyle:          st.s.fontStyle(st.r.Context()),
		Theme:              st.s.themeName(st.r.Context()),
	}
	if st.filterActive {
		data.FilterKind = st.filterKind
		data.FilterValue = st.filterValue
	}
	// 次スレは 5ch の板だけ (したらばはスレ立てに対応していない)。
	// スレキーの長さは関係ない (新しく立てるスレのため)。
	if st.isFavorite {
		if loc, ok := dat.ParseThreadURL(st.threadURL); ok && !dat.IsShitarabaURL(st.threadURL) {
			data.BoardURL = loc.BoardURL()
			data.CanNextThread = canPostUser
		}
	}
	if st.prevUnread != nil {
		data.PrevUnread = &viewerNavLink{URL: st.prevUnread.URL, Title: st.prevUnread.Title}
	}
	if st.nextUnread != nil {
		data.NextUnread = &viewerNavLink{URL: st.nextUnread.URL, Title: st.nextUnread.Title}
	}
	if st.isFavorite && st.record.NextThreadURL != "" {
		data.AutoNext = st.s.findLinkedNextThread(st.r.Context(), st.username, st.record.NextThreadURL)
	}
	return data
}

func (s *Server) handleThreadView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	threadURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if threadURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	st := &threadViewState{s: s, w: w, r: r, username: username, threadURL: threadURL}
	if !st.resolveTarget() || !st.loadThread() {
		return
	}
	st.resolveJumpAndFilter()
	st.applySideEffects()
	data := st.buildPageData()
	renderHTML(w, http.StatusOK, false, viewerPageTmpl, data, "スレ画面描けんかったわ")
}

// handleThreadViewed はツリー表示の「実際に表示されたレス」の
// 報告を受け取って、スレの既読位置を読み手の画面が出した最大の
// レス番号まで進める。ツリー表示自体はページを開いても
// 位置を絶対に進めない (レスが並び替わっているため、開くことは
// 読むことではない); 代わりにそのスクリプトが、どのレスが
// ビューポートに入ったかを追跡して最大値をここに報告する。
// ChMate が表示されたレスを覚えてちょうどその分を既読にする
// やり方。位置は1つの数字のため、古い位置と報告された最大値
// の間のレスは、ツリー順が画面に置かなかったとしてもそれで
// カバーされる — ChMate が行うのと同じ数値位置のトレード
// オフ。マージは store の通常の max-merge (巻き戻しなし) で、
// 報告は保存された Count にクランプされ、Now は既読位置に
// 従う。WebUI 専用: ここでは何も同期 API に触らない
func (s *Server) handleThreadViewed(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	// sendBeacon は値をフォーム符号化で post する (ボディか
	// クエリ文字列で); FormValue は両方をカバーする
	threadURL := strings.TrimSpace(r.FormValue("url"))
	seen, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("seen")), 10, 64)
	if threadURL == "" || err != nil || seen < 0 {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	// 報告できるのは保存済みお気に入りだけ。viewer 自身と
	// 同じ: このエンドポイントが読み手自身のリストの外の
	// スレを作ったり触ったりしてはならない
	record, found, err := s.store.GetThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("viewed: スレ取れんかったわ: %v", err)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}

	// 保存された Count にクランプする: クライアントが見られた
	// のはサーバーが知っているレスだけであり、末尾を越えた報告が
	// max-merge 経由で Count を膨らませてはならない
	if seen > record.Count {
		seen = record.Count
	}
	if seen > record.Read {
		if _, err := s.store.UpdateThreadProgress(r.Context(), username, threadURL, seen, seen, record.Count); err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			log.Printf("viewed: %s への書き戻しできんかったわ: %v", threadURL, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

type viewerErrorData struct {
	URL       string
	Message   string
	AppHeader template.HTML
	FontStyle template.HTML
	Theme     string
}

func (s *Server) renderViewerError(w http.ResponseWriter, r *http.Request, status int, threadURL, message string) {
	renderHTML(w, status, false, viewerErrorTmpl, viewerErrorData{URL: threadURL, Message: message, AppHeader: s.appHeader(r), FontStyle: s.fontStyle(r.Context()), Theme: s.themeName(r.Context())}, "スレのエラー画面描けんかったわ")
}
