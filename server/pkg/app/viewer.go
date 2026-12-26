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
// 取得するためのオプショナルインターフェースや（テストスタブ互換のため分離）。
type menuBoardSetProvider interface {
	MenuBoardSet(ctx context.Context, configuredRaw string) map[string]bool
}

type viewerPost struct {
	Number   int
	NameHTML template.HTML
	// NameLink はこのレスの名前（トリップを除く）の投稿者抽出
	// URL や (WishList 03 / 11)。名前に使えるテキストが無い
	// ときは "" や。あるときは名前の span がそれで包まれるで
	NameLink string
	// TripHTML はトリップ部分（◆…）を描いたやつや
	// (WishList 11)。トリップが無いレスでは空や。名前とは
	// 別項目で、TripLink はトリップ単体の抽出 URL や
	TripHTML template.HTML
	TripLink string
	Mail     string
	// DateHTML はレスの日付/ID 欄をヘッダ行用に描いたやつで、
	// ID / ワッちょい のトークンが抽出リンクになっとる
	// (WishList 03)。renderDateHeader が作るもんで、生のレス
	// データから直接は絶対作らへんで
	DateHTML template.HTML
	// NGName / NGID / NGWatchoi は返信ポップアップからの NG 設定
	// (WishList 25) 用の値や：判定と同じ正規化 (NameKey、
	// SplitHeader の ID / ワッチョイ) で、無いときは "" や
	NGName    string
	NGID      string
	NGWatchoi string
	BodyHTML  template.HTML
	IsNew     bool // この表示の前の既読位置より後に投稿されたレスや
	Depth     int  // ツリー表示のインデント深さや; ツリー表示以外では 0 や
	// Context はツリー表示で新しいレスの隣に出る、グレー表示の
	// アンカー先コピーを示すやつや (ChMate の配置や)。コピーは
	// ページ上の本物のレスやない: id="resN" を持たへん (本物が
	// ページで唯一のそれを保持するから、ジャンプは相変わらず
	// そこに着く) し、ツリー表示の表示済みレス追跡はその id で
	// article を選ぶから、コピーを表示済みに数えることは
	// 絶対あらへんで
	Context bool
	// Aboon は NG で内容を隠したレスや (WishList 22)。番号と
	// 「あぼーんやで」だけを見せて、内容は hidden の div に入れて
	// タップで表示できるで。id="resN" は保つから、ジャンプと
	// 表示済み追跡はそのまま動くで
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
	JumpTo int // 読み込み時にジャンプするレス番号や; 0 = ジャンプなしや
	// JumpFragment は "#res<JumpTo>" や (JumpTo が 0 のときは空)。
	// 表示モード切替リンクがそれを持っとるから、切り替えても
	// 位置が生き残る: 通常表示を開くと既読位置が末尾まで書き
	// 戻されるから、その後に要求されたツリー表示は store から
	// 未読の先頭を導けんくなる — 代わりにブラウザ自身の
	// フラグメントジャンプがそのレスに着くんや。全既読スレでは
	// JumpTo は最後のレスで、フラグメントはその着地も切り替え
	// 越しに保つ。template.URL 型なのは "#" がクエリ文字列へ
	// エスケープされんようにするためや; 値はジャンプ先の
	// レス番号だけから作られるで
	JumpFragment template.URL
	Stale        bool
	Archived     bool
	// Full は 1000件いったスレや: もう書き込めへんから DAT落ち
	// 扱いやけど、現行 DAT から取れたもんやから過去ログ倉庫の
	// お知らせとは別に出すで
	Full bool
	// PrevUnread / NextUnread は管理リスト順で未読レスのある
	// 一番近いお気に入りへのリンクや; その側に無いときは nil や
	PrevUnread *viewerNavLink
	NextUnread *viewerNavLink
	// Tree はツリー表示 (レスが返信構造順で、Depth でインデント)
	// のとき true や。既定の時系列表示とはちゃうで
	Tree bool
	// CanPost は書き込みやリンクを出すかどうかや (このサーバーで
	// 書き込みモジュールが有効なとき)
	CanPost bool
	// BoardURL / CanNextThread は次スレ (WishList 17) 用や: 板の
	// トップ URL と、次スレ立てリンクを出すかどうか (5ch の板
	// だけ。したらばはスレ立てに対応しとらん)。
	BoardURL      string
	CanNextThread bool
	// Filter は有効な投稿者抽出や (WishList 03)。ページがスレ
	// 全体を出しとるときは nil や
	Filter *viewerFilterInfo
	// NG はあぼーんした件数や (WishList 22)。あぼーんが無いときは nil や
	NG *viewerNGInfo
	// Message はスレ画面の上の注意バナーや。返信ポップアップからの
	// NG 追加が失敗したとき (WishList 25)、リダイレクト先の URL に
	// message として付けて戻ってきて、ここで見せるで。無いときは空や
	Message string
	// CSRFToken は返信ポップアップからの NG 追加フォーム
	// (WishList 25) 用のトークンや
	CSRFToken string
	// IsFavorite はお気に入り登録済みスレのとき true や。
	// レス内リンク経由で開いた未登録スレでは false になり、既読追跡・
	// 書き込み・AI 要約等の登録済み専用導線を出さへんで。
	IsFavorite bool
	// LinkSig は未登録スレの表示モード切替リンクへ引き継ぐ署名トークン本体や。
	// お気に入り登録済みスレでは空やで。
	LinkSig string
	// CanSummarizeUnread / CanSummarizeAll / SummarizeStart は AI 要約の導線制御や。
	// 未読分のボタンは未読あり・抽出なし・LLM 設定済み・お気に入りのときだけ出す。
	// 全体のボタンは全既読や抽出表示でも（LLM 設定済み・お気に入り・レスありなら）出すで。
	CanSummarizeUnread bool
	CanSummarizeAll    bool
	SummarizeStart     int
	// FontStyle は全体のフォントサイズの断片や (WishList 02)
	AppHeader template.HTML
	FontStyle template.HTML
	Theme     string
}

// viewerFilterInfo はバナー用に有効な投稿者抽出を説明するやつや:
// 何を抽出しとるか、何件マッチしたか、スレ全体への戻り方やで
type viewerFilterInfo struct {
	Label    string // "ID: xxx" / "ﾜｯﾁｮｲ xxx" / "名前: xxx" (板データ由来のラベルや)
	Count    int
	ClearURL string
}

// viewerNGInfo はバナー用に NG であぼーんした件数や (WishList 22)。
// あぼーんが1件も無いときは nil や。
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
// 成功したら既読位置を store に書き戻すやつや。通常表示はスレを
// 末尾まで既読にする (v1); ツリー表示は構造を覗くもんや — 新しい
// レスは読み通すために並んどるんやなく返信ツリーのあちこちに
// 散らばっとる — せやからその書き戻しは Count を更新するだけで、
// 既読位置はあった場所のままや。その代わりツリーページは、実際に
// 表示されたレスを追跡して一番大きいのを /threads/viewed に報告
// するスクリプトを持っとって、それが表示された分ちょうどだけ
// 位置を進めるんや (handleThreadViewed を見てや)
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

	// 保存済みお気に入り、またはレス本文リンク経由の未登録スレを表示するで。
	// 未登録スレはオープンプロキシ化と直打ち閲覧を防ぐため、
	// (1) 認証済み、(2) サーバーがレス本文の内部リンク生成時に発行した HMAC 署名 (sig) 一致、
	// (3) 同一オリジン遷移（Sec-Fetch-Site があれば same-origin のみ・none/cross-site 拒否、先読み拒否）、
	// (4) 5ch 系ホストまたは設定済み BBS MENU に含まれる板の read.cgi URL（したらば対象外）
	// のすべてを満たす場合のみ許可し、お気に入りへの自動追加はせえへん。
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
	// 選ぶ。せやないと隣の集合が、ユーザーがお気に入りリストで
	// 見た未読状態と合わんくなる。findUnreadNeighbors はその
	// リストをリストページの表示順 (星ランク、次にタイトル) で
	// 歩くで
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
	// 開いたときの新着チェック (既定 OFF): OFF やと保存しとる
	// dat だけ表示して、ネットワークには触らへん。キャッシュに
	// 無かったら普通の Fetch に落とすで (何も表示できへんからな)。
	// ON やと今まで通り、開くときに差分だけ取りに行くで。
	// 例外が1つある (ズレ検出時の取得、§10.12): 同期は Count
	// だけを進めて DAT キャッシュには触らへんから、「サーバーは
	// Count まで知っとるのに、キャッシュはそこまで無い」状態が
	// 生まれる。そのままキャッシュだけ出すと、新着は表示されず・
	// 強調されず・既読もキャッシュの末尾までしか進まん (調査
	// 報告書 nanjsync-viewer-stale-investigation.md 参照)。せやから
	// Count がキャッシュの最終レス番号を追い越したときだけ、
	// キャッシュミスのときと同じ普通の Fetch に落とす。取得に
	// 失敗したら Fetch 自身がキャッシュ + Stale で代用するから、
	// 表示は今より悪くならへん。ただし、取得しても揃わんと
	// 分かっとるスレは対象外や — 開くたびに無駄な取得を繰り返
	// さへんためや:
	//   - IsDead なスレ (DAT落ちの記録があるか、Count が 1000
	//     に届いとる。store の死んだスレの定義そのまま)
	//   - キャッシュ自体が過去ログ倉庫 (oyster) 由来のスレ:
	//     現行 DAT はもう無いと取得時に分かっとる。プリフィル
	//     経由でキャッシュだけ入って記録がまだ無い場合も、
	//     こっちで拾えるで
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
			message = "5ch 側に取得を拒否されたわ（403）。このスレはスマホで読んでや"
		} else if errors.Is(err, dat.ErrNotFound) {
			message = "DAT があらへんかったわ（DAT落ち先にも無いわ）"
		}
		log.Printf("viewer: %s 取れんかったわ: %v", st.threadURL, err)
		st.s.renderViewerError(st.w, st.r, http.StatusBadGateway, st.threadURL, message)
		return false
	}
	st.result = result
	// 合計はレス番号単位 (最後のレスの番号) で、保存された
	// Read/Now/Count の単位や。5ch の DAT ではそれはレス数と
	// 等しい; 生の形が削除されたレスの行を落とす板 (したらば)
	// では、生き残ったレスの数はそれを過小評価して、ChMate の
	// カウンタと単位が混ざってしまうで
	st.total = result.Thread.LastPostNumber()
	return true
}

func (st *threadViewState) resolveJumpAndFilter() {
	// ジャンプ先は、この表示の書き戻しの「前」の既読位置から
	// 決める; 書き戻しの後はスレは末尾まで既読で、ジャンプする
	// 先はあらへんくなる。3ケースや:
	//   - 未読レスが残っとる (前の位置があって合計に届いてへん):
	//     最初の未読レスに着く。
	//   - 全既読 (前の位置がもう合計をカバーしとる): 最後の
	//     レスに着く。専用ブラウザが読み通したスレを開く
	//     やり方や。
	//   - 初回オープン (前の位置が無い): ジャンプなし — スレは
	//     先頭から読む。初回オープンは「全既読」やない。まだ
	//     何も既読にマークされとらんくてもな
	switch {
	case st.oldRead >= 1 && st.oldRead < int64(st.total):
		// 最初の未読レスに着く: 既読位置より先の最小のレス
		// 番号や。(素の数字としての oldRead+1 やない: 番号に
		// 隙間のある板では、その番号は着く要素の無い削除済み
		// レスかもしれん。隙間の無いスレでは両者は同じや)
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
	// 項目は個別抽出や：名前は名前のみ、トリップはトリップ
	// のみで絞るで。未知の kind や空の値は抽出では一切
	// あらへんし、ページは前とまったく同じに全体を描くで
	st.filterKind = strings.TrimSpace(st.r.URL.Query().Get("filter"))
	st.filterValue = st.r.URL.Query().Get("fv")
	st.filterActive = st.filterValue != "" &&
		(st.filterKind == "id" || st.filterKind == "watchoi" || st.filterKind == "name" || st.filterKind == "trip")
	if st.filterActive {
		// 抽出中は意味のある着地レスはあらへん: 最初の未読
		// レスが出とらんかもしれんからな
		st.jumpTo = 0
	}
	// 「新着」の分離 (H2): 書き戻し前の既読位置より後のレスは
	// 新着で、makeViewerPost がレスごとにマークする (ツリー
	// 表示では buildTreeViewPosts が自分らのブロックに集める)。
	// 初めて開かれるスレ (oldRead == 0) は全レスが新着や:
	// 未読一覧が「未読 N 件」と出しとるのに開いたら何も
	// 新着やない、は整合せえへんからや (2026-12-11 運用者判断)。
	// 着地ジャンプだけは初読ではせえへん (先頭から読む)。
	// この分離は以前は
	// ページ上部のジャンプリンクナビにも供給しとった; その
	// ナビはもうあらへん (自動ジャンプがもう最初の新着レスに
	// 着くから)、せやから境界値はもうテンプレートに渡されへん。
	// 書き戻し自体は変わっとらんで
}

func (st *threadViewState) applySideEffects() {
	// ツリー表示はレスを返信構造順に並べる。モードはここで
	// 決める。書き戻しの範囲も決めるからや。表示モードは
	// ちょうど1つだけあって、全体の既定表示設定に保持される:
	// このページの明示的な ?view= 切替はその設定を書き換える
	// (設定フォームも同じ値を編集する)、せやから全スレが同じ
	// 開き方をして、スレごとのモード記憶はあらへん。明示的な
	// 切替が無かったら、保存された設定が適用される。切替
	// リンクが出す正確な値 ("tree" / "normal") だけが切替として
	// 数えられる: それ以外の ?view= 値は切替やないから、この
	// 表示を切り替えもせえへんし、全体モードを書き換えも
	// せえへんで (設定はユーザー別や、WishList 06)
	// GET の副作用 (表示モード保存・既読進行) は同一オリジン
	// からの遷移でだけやるんや (決定事項15)。他サイトの <img>
	// やリンクで既読を潰されへんようにやで。表示自体は
	// cross-site でもそのまま出す (読むだけは無害や)。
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
				// このページは切り替えたモードで描かれるままや;
				// 遅れるのは保存されたモードだけや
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
		// 書き戻しはレス番号 (位置) で定義されて、表示順では
		// 絶対あらへん。通常表示はスレを末尾まで既読にする;
		// ツリー表示はしたらあかん — レスが並び替わっとるから、
		// 開くことは新しいレスを読んだことにはならへん。保存
		// された Read/Now をそのまま返す (max-merge はそれらに
		// 触らへん) して、Count だけを取得した合計に更新する。
		// 新着チェックがやるのと同じやで
		readPos, nowPos := int64(st.total), int64(st.total)
		if st.treeMode || st.filterActive {
			// ツリー表示はレスを並び替えるし、抽出は1人の
			// 投稿者の分だけ出すから、どっちを開いてもスレを
			// 読み通したことにはならへん: 両方とも既読位置は
			// そのままにして、Count だけ更新するで
			readPos, nowPos = st.oldRead, st.record.Now
		}
		if _, err := st.s.store.UpdateThreadProgress(st.r.Context(), st.username, st.threadURL, readPos, nowPos, int64(st.total)); err != nil {
			// ページ自体は問題あらへん; 遅れるのは共有の既読
			// 位置だけや。ログして続けるで
			log.Printf("viewer: %s への書き戻しできんかったわ: %v", st.threadURL, err)
		}
		// 読み込み履歴 (WishList 18): この表示を履歴に残す。
		// 書き戻しと同じ条件や — 同一オリジンの通常表示だけや。
		// ツリー表示でも開いたことは開いたことやから残すで。
		// 失敗してもページは壊さん (ログだけや)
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
		// ツリー表示は同じレスを時系列やなく返信構造順に出す。新着の
		// 分離、ジャンプ先、#resN の id は通常表示と共有やから、
		// アンカーは両方で効き続ける; 違うのは順序と書き戻しの
		// 範囲 (上記) だけやで
		posts = buildTreeViewPosts(st.result.Thread.Posts, st.oldRead, st.isFavorite, st.threadURL, st.linkSig, renderOpts, idCounts)
	default:
		posts = make([]viewerPost, 0, len(st.result.Thread.Posts))
		for _, p := range st.result.Thread.Posts {
			posts = append(posts, makeViewerPostWithIDCount(p, st.oldRead, st.isFavorite, st.threadURL, st.linkSig, renderOpts, idCounts.forPost(p.Number)))
		}
	}

	// NG (WishList 22) と ID 回数による自動あぼーん:
	// ルールと閾値をそれぞれ独立に読み込み、片方が取れんくてもページは壊さん。
	// 抽出フィルタのあとに、スレ全体集計 (idCounts) を使ってあぼーんを適用するで。
	var ngInfo *viewerNGInfo
	rules, rerr := st.s.store.ListNGRules(st.r.Context(), st.username)
	if rerr != nil {
		log.Printf("viewer: NGルール取れんかったわ: %v", rerr)
	}
	idThreshold, terr := st.s.store.NGIDCountThreshold(st.r.Context(), st.username)
	if terr != nil {
		log.Printf("viewer: ID回数あぼーん閾値取れんかったわ: %v", terr)
		idThreshold = 0
	}
	if len(rules) > 0 || idThreshold >= ngIDCountMinActiveThreshold {
		chain, cerr := st.s.store.NGChainAboon(st.r.Context(), st.username)
		if cerr != nil {
			log.Printf("viewer: 連鎖あぼーん設定取れんかったわ: %v", cerr)
		}
		hidden := computeAboonSetWithIDThreshold(st.result.Thread.Posts, rules, chain, idCounts, idThreshold)
		var ngCount int
		posts, ngCount = applyAboon(posts, hidden)
		if ngCount > 0 {
			ngInfo = &viewerNGInfo{Count: ngCount}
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
	// この開始番号を POST に含めて渡すで。未読分は未読あり・抽出なし・
	// LLM 設定済み・お気に入りのときだけ出し、全体要約は全既読や抽出表示
	// でも（LLM 設定済み・お気に入り・レスありなら）出すで。
	summarizeStart := 0
	if st.isFavorite && st.total > 0 && st.oldRead < int64(st.total) {
		for _, p := range st.result.Thread.Posts {
			if int64(p.Number) > st.oldRead {
				summarizeStart = p.Number
				break
			}
		}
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
		CanPost:            st.isFavorite && st.s.poster.factory != nil && post.PostableThreadURL(st.threadURL),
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
	// 次スレは 5ch の板だけや (したらばはスレ立てに対応しとらん)。
	// スレキーの長さは関係あらへん (新しく立てるスレやからな)。
	if st.isFavorite {
		if loc, ok := dat.ParseThreadURL(st.threadURL); ok && !dat.IsShitarabaURL(st.threadURL) {
			data.BoardURL = loc.BoardURL()
			data.CanNextThread = st.s.poster.factory != nil
		}
	}
	if st.prevUnread != nil {
		data.PrevUnread = &viewerNavLink{URL: st.prevUnread.URL, Title: st.prevUnread.Title}
	}
	if st.nextUnread != nil {
		data.NextUnread = &viewerNavLink{URL: st.nextUnread.URL, Title: st.nextUnread.Title}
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
// レス番号まで進めるやつや。ツリー表示自体はページを開いても
// 位置を絶対進めへん (レスが並び替わっとるから、開くことは
// 読むことやない); 代わりにそのスクリプトが、どのレスが
// ビューポートに入ったかを追跡して最大値をここに報告する。
// ChMate が表示されたレスを覚えてちょうどその分を既読にする
// やり方や。位置は1つの数字やから、古い位置と報告された最大値
// の間のレスは、ツリー順が画面に置かんかったとしてもそれで
// カバーされる — ChMate がやるのと同じ数値位置のトレード
// オフや。マージは store の通常の max-merge (巻き戻しなし) で、
// 報告は保存された Count にクランプされて、Now は既読位置に
// 従う。WebUI 専用や: ここは何も同期 API に触らへんで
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
	// クエリ文字列で); FormValue は両方をカバーするで
	threadURL := strings.TrimSpace(r.FormValue("url"))
	seen, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("seen")), 10, 64)
	if threadURL == "" || err != nil || seen < 0 {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	// 報告できるのは保存済みお気に入りだけや。viewer 自身と
	// 同じや: このエンドポイントが読み手自身のリストの外の
	// スレを作ったり触ったりしたらあかんで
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
	// のはサーバーが知っとるレスだけやし、末尾を越えた報告が
	// max-merge 経由で Count を膨らましたらあかんで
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
