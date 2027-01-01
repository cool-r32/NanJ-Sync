package app

import (
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
)

type adminPageData struct {
	Username       string
	Threads        []store.ThreadRecord
	FolderGroups   []adminFolderGroup
	Folders        []string
	Message        string
	Client         store.ClientInfo
	SyncLogs       []store.SyncLog
	FreshAvailable     bool
	SearchEnabled      bool
	Fresh              freshCheckStatus
	ShowArchived       bool
	UnreadOnly         bool
	TotalUnread        int64
	UnreadReplyThreads int
	TabBar             template.HTML
	FontStyle      template.HTML
	ForkCredit     template.HTML
	Theme          string
	CSRFToken      string
	AppHeader      template.HTML
}

//go:embed templates/admin.html
var rawAdminPageTmpl string

var adminPageTmpl = template.Must(template.New("admin-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape, "boardlink": boardLink, "threadCard": renderThreadCard}).Parse(buildAdminPageTemplate()))

func buildAdminPageTemplate() string {
	tmpl := normalizeLF(rawAdminPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__THREAD_CARDS_CSS__*/", threadCardsCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__THREAD_CARDS_SCRIPT__*/", threadCardsScript)
	tmpl = replaceOnceOrPanic(tmpl, "/*__ADMIN_NOTICE_JS__*/", autoDismissNoticeJS("admin-message", "fresh-result"))
	return replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", "{{.ForkCredit}}")
}

// dirStarRank は Dir 文字列に符号化された ChMate のお気に入り
// ランクを返す。ChMate はお気に入りを純粋に星ランクで
// 整理する — ラベルの形は /0/☆, /1/★, /2/★★, /3/★★★, /4/★★★★,
// /5/★★★★★ である — そのため ☆ はランク 0、★ はランク 1 で、
// ★ が増えるごとに1つ上がる。ok は純粋な星ランクではない文字列
// では false を返す; 実データはそのような値を作らない (store は空の
// dir を ★ に正規化する) が、現れても順序は全順序で決定的
// なまま保つ。
func dirStarRank(dir string) (rank int, ok bool) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return 0, false
	}
	for _, r := range dir {
		switch r {
		case '★':
			rank++
		case '☆':
			// ランク 0 のマーカー。星には数えない
		default:
			return 0, false
		}
	}
	return rank, true
}

// compareThreadDirs は Dir 値を星ランクの昇順に並べる:
// ☆ < ★ < ★★ < ★★★ < ★★★★ < ★★★★★。純粋な星ランクではない
// 値は全ランクグループの後ろにソートされ、その中では文字列
// として並ぶ。
func compareThreadDirs(a, b string) int {
	ra, oka := dirStarRank(a)
	rb, okb := dirStarRank(b)
	switch {
	case oka && okb:
		if ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
	case oka:
		return -1
	case okb:
		return 1
	}
	return strings.Compare(a, b)
}

// compareThreadsForDisplay はお気に入りリストの正規の順序。
// 星ランク (Dir) 降順（実機確認に基づく決定）、次にスレタイトル昇順、
// URL 昇順を最後のタイブレークにして全順序にする。
// 未読状態、板、更新時刻は一切関係ない — 1つの板のスレが
// 集まって見えるのは、タイトルがプレフィックスを共有している
// からだけである。
func compareThreadsForDisplay(a, b store.ThreadRecord) int {
	if c := compareThreadDirs(a.Dir, b.Dir); c != 0 {
		return -c
	}
	if a.Title != b.Title {
		return strings.Compare(a.Title, b.Title)
	}
	return strings.Compare(a.URL, b.URL)
}

// sortThreadsForDisplay は管理リストを正規の表示順にソート
// する。ListThreads ではなくあえてここに置いている: store の
// 順序 (updated_at DESC、次に URL) は新着チェックと共有で、
// そちらには表示順を適用したくないため。viewer の前/次の
// 未読ナビもこの同じ順序で辿る (findUnreadNeighbors 参照)。
func sortThreadsForDisplay(threads []store.ThreadRecord) {
	sort.SliceStable(threads, func(i, j int) bool {
		return compareThreadsForDisplay(threads[i], threads[j]) < 0
	})
}

// adminThreadGroup はお気に入りリストの Dir グループ1つ:
// グループヘッダ行 (Dir) と表示順のスレ一覧。
type adminThreadGroup struct {
	Dir     string
	Threads []store.ThreadRecord
}

// groupThreadsForDisplay は表示順にソートされたリストを Dir
// グループへ順番に分割する。リストページのグループヘッダ行
// 用。新しいグループは Dir が変わるたびに始まる。
func groupThreadsForDisplay(threads []store.ThreadRecord) []adminThreadGroup {
	var groups []adminThreadGroup
	prevDir := ""
	for i, thread := range threads {
		if i == 0 || thread.Dir != prevDir {
			groups = append(groups, adminThreadGroup{Dir: thread.Dir})
		}
		groups[len(groups)-1].Threads = append(groups[len(groups)-1].Threads, thread)
		prevDir = thread.Dir
	}
	return groups
}

// adminFolderGroup はお気に入りリストのフォルダ1つ
// (WishList 24): フォルダ名 (空文字は未分類)、件数、
// その中の Dir グループ一覧。
type adminFolderGroup struct {
	Folder    string
	Count     int
	DirGroups []adminThreadGroup
}

// compareFolderNames はフォルダ名の順序: 名前順で、
// 空文字 (未分類) は一番後ろ。
func compareFolderNames(a, b string) int {
	if a == "" && b == "" {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}
	return strings.Compare(a, b)
}

// groupThreadsByFolder はお気に入りリストをフォルダ分けする。
// フォルダ順 (未分類は一番下)、その中は正規の表示順
// (Dir、タイトル、URL)。viewer の前/次ナビが使う
// sortThreadsForDisplay は変更しない: そちらはフォルダを
// 考慮しない順序のままにする。
func groupThreadsByFolder(threads []store.ThreadRecord) []adminFolderGroup {
	sorted := make([]store.ThreadRecord, len(threads))
	copy(sorted, threads)
	sort.SliceStable(sorted, func(i, j int) bool {
		if c := compareFolderNames(sorted[i].Folder, sorted[j].Folder); c != 0 {
			return c < 0
		}
		return compareThreadsForDisplay(sorted[i], sorted[j]) < 0
	})
	var groups []adminFolderGroup
	var current []store.ThreadRecord
	flush := func() {
		if len(current) == 0 {
			return
		}
		groups = append(groups, adminFolderGroup{
			Folder:    current[0].Folder,
			Count:     len(current),
			DirGroups: groupThreadsForDisplay(current),
		})
		current = nil
	}
	for _, thread := range sorted {
		if len(current) > 0 && current[0].Folder != thread.Folder {
			flush()
		}
		current = append(current, thread)
	}
	flush()
	return groups
}

func (s *Server) handleAdminPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	threads, err := s.store.ListThreads(r.Context(), username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("スレ一覧取れんかったわ: %v", err)
		return
	}

	// DAT落ちの表示設定 (既定は表示する)。OFF のときは DAT落ち
	// 扱いのスレだけ一覧から隠す — 過去ログ倉庫 (oyster) から
	// 取れた印が付いているスレと、件数が 1000 に届いているスレ。
	// 未読数やタブのバッジは隠しても従来通り数えるため、
	// TabBar は絞る前の threads で作る。開いたこともチェック
	// したこともないスレは Archived が立っておらず件数も 1000
	// 未満なので表示される。
	showArchived, err := s.store.ShowArchivedThreads(r.Context(), username)
	if err != nil {
		log.Printf("DAT落ち表示設定取れんかったわ: %v", err)
		showArchived = true
	}
	visibleThreads := threads
	if !showArchived {
		visibleThreads = make([]store.ThreadRecord, 0, len(threads))
		for _, thread := range threads {
			if !thread.IsDead() {
				visibleThreads = append(visibleThreads, thread)
			}
		}
	}

	// 未読だけの表示 (?unread=1)。DAT落ちフィルタのあとに
	// 未読フィルタを掛ける — 未読が0のスレは合計に寄与しない
	// ため、絞ったあとの合計も絞る前と同じ値になる。タブバーの
	// バッジはお気に入り全体の数のため、絞る前の threads で
	// 数える。小見出しの合計は異なる: 未読表示のときだけ表示分で
	// 数え直す — DAT落ちを隠す設定のとき、隠れたスレの未読まで
	// 合計に入っていると並んでいるスレの合計と食い違うため。
	unreadOnly := r.URL.Query().Get("unread") == "1"
	if unreadOnly {
		filtered := make([]store.ThreadRecord, 0, len(visibleThreads))
		for _, thread := range visibleThreads {
			if thread.Unread() > 0 {
				filtered = append(filtered, thread)
			}
		}
		visibleThreads = filtered
	}
	displayTotalUnread := totalUnread(threads)
	if unreadOnly {
		displayTotalUnread = totalUnread(visibleThreads)
	}

	folders, err := s.store.ListFolders(r.Context(), username)
	if err != nil {
		log.Printf("フォルダ一覧取れんかったわ: %v", err)
		folders = nil
	}

	clientInfo, err := s.store.GetClientInfo(r.Context(), username)
	if err != nil {
		log.Printf("クライアント情報取れんかったわ: %v", err)
	}

	syncLogs, err := s.store.GetRecentSyncLogs(r.Context(), username, 4)
	if err != nil {
		log.Printf("同期ログ取れんかったわ: %v", err)
	}

	// リストは store のライブビュー — 未読数はスレが読まれる
	// につれて動く (ツリー表示の表示済みレス報告経由も含む)。
	// no-store でページを戻る/進むキャッシュの外に置くため、
	// 戻るボタンで戻ると再リクエストが走り、閲覧者が
	// 離脱した時点の古いページではなく現在の数字が出る。スレ
	// 画面はあえて bfcache 復元を保つ: そちらの追跡
	// スクリプトは復元された状態から再開する。
	tab := tabThreads
	if unreadOnly {
		tab = tabUnread
	}
	// 新着チェック結果バナーは完了直後の 1 回だけ表示する（WishList 48）。
	// 背景の未読同期 fetch（Sec-Fetch-Dest: empty や非 HTTPS LAN 向けの
	// X-NanJSync-Background ヘッダ）や先読みでは消費しない。
	var fresh freshCheckStatus
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")), "empty") ||
		strings.TrimSpace(r.Header.Get("X-NanJSync-Background")) == "1" ||
		isPrefetchRequest(r) {
		fresh = s.freshStatusSnapshot(username)
	} else {
		fresh = s.consumeFreshStatusForDisplay(username)
	}
	renderHTML(w, http.StatusOK, true, adminPageTmpl, adminPageData{
		Username:       username,
		Threads:        visibleThreads,
		FolderGroups:   groupThreadsByFolder(visibleThreads),
		Folders:        folders,
		Message:        r.URL.Query().Get("message"),
		Client:         clientInfo,
		SyncLogs:       syncLogs,
		FreshAvailable:     s.dat != nil,
		SearchEnabled:      s.searchAvailable(),
		Fresh:              fresh,
		ShowArchived:       showArchived,
		UnreadOnly:         unreadOnly,
		TotalUnread:        displayTotalUnread,
		UnreadReplyThreads: countUnreadReplyThreads(threads),
		TabBar:             tabBarHTML(tab, totalUnread(threads)),
		AppHeader:      s.appHeader(r),
		FontStyle:      s.fontStyle(r.Context()),
		ForkCredit:     s.forkCredit(),
		Theme:          s.themeName(r.Context()),
		CSRFToken:      csrfTokenFromContext(r),
	}, "管理画面描けんかったわ")
}

// handleShowArchived はスレ一覧の DAT落ち表示チェックボックスの
// 保存先。チェックが外れていると show_archived は送信され
// ないため、未指定 = OFF となる。保存後は一覧へ戻る。
// redirectTarget はフォーム送信後の遷移先を決める。
// return_to が "/" か "/?unread=1" のときだけそのまま使い、
// それ以外（外部URLや "//evil" など）は "/" に落とす。
// メッセージ付きのリダイレクト用に、遷移先にクエリがあるときは
// "&message="、無いときは "?message=" で付ける。
func redirectTarget(r *http.Request, message string) string {
	target := r.FormValue("return_to")
	if target != "/" && target != "/?unread=1" {
		target = "/"
	}
	if message == "" {
		return target
	}
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	return target + sep + "message=" + url.QueryEscape(message)
}

func (s *Server) handleShowArchived(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if err := s.store.SetShowArchivedThreads(r.Context(), username, r.FormValue("show_archived") == "1"); err != nil {
		log.Printf("DAT落ち表示設定保存できんかったわ: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, redirectTarget(r, ""), http.StatusSeeOther)
}

func (s *Server) handleDeleteThread(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	threadURL := strings.TrimSpace(r.FormValue("url"))
	if threadURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	result, err := s.store.DeleteThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("スレ消せんかったわ: %v", err)
		return
	}

	if result.Deleted {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "消したで"})
	} else {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "message": "そのスレあらへんわ"})
	}
}

func (s *Server) handleUpdateThread(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	threadURL := strings.TrimSpace(r.FormValue("url"))
	if threadURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	parseInt := func(key string) (int64, bool) {
		v := strings.TrimSpace(r.FormValue(key))
		if v == "" {
			return 0, true
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return 0, false
		}
		return n, true
	}

	writeBadRequest := func(msg string) {
		if r.Header.Get("Accept") == "application/json" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": msg})
			return
		}
		http.Error(w, msg, http.StatusBadRequest)
	}

	read, ok := parseInt("read")
	if !ok {
		writeBadRequest("read の値が変やで（0 以上の数字を入れてや）")
		return
	}
	now, ok := parseInt("now")
	if !ok {
		writeBadRequest("now の値が変やで（0 以上の数字を入れてや）")
		return
	}
	count, ok := parseInt("count")
	if !ok {
		writeBadRequest("count の値が変やで（0 以上の数字を入れてや）")
		return
	}

	found, err := s.store.UpdateThread(r.Context(), username, threadURL, read, now, count)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("スレ更新できんかったわ: %v", err)
		return
	}

	if r.Header.Get("Accept") == "application/json" {
		if found {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "更新したで"})
		} else {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "message": "そのスレあらへんわ"})
		}
		return
	}

	message := "そのスレあらへんわ"
	if found {
		message = "更新したで"
	}
	redirectWithFlash(w, r, "/", "message", message)
}
