package app

import (
	_ "embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
)

// boardLinkInfo は、お気に入りリストがスレ行からそのスレの
// 板ページへリンクを描くのに要るもんや
type boardLinkInfo struct {
	From  string // スレ自身の URL や。板ページの ?from= として運ばれるで
	Board string
	Host  string
}

// boardLink は保存済みスレ URL の板リンクを導くやつや。URL が
// read.cgi の形をしとらんかったら nil や (板を導けんから、その
// 行にはリンクを描かへん)。したらばのスレも自分の板へリンク
// するで; その板ラベルはカテゴリと板 id の組や。JBBS の板が
// 指されるのはそのレベルやで
func boardLink(threadURL string) *boardLinkInfo {
	if loc, ok := dat.ParseShitarabaURL(threadURL); ok {
		return &boardLinkInfo{From: threadURL, Board: loc.Category + "/" + loc.Board, Host: loc.Host}
	}
	loc, ok := dat.ParseThreadURL(threadURL)
	if !ok {
		return nil
	}
	return &boardLinkInfo{From: threadURL, Board: loc.Board, Host: loc.Host}
}

// knownThreadForm は、URL が板機能の扱えるスレ形式のどれかを
// 返すやつや: 5ch の read.cgi の形か、したらばのずれた形や
func knownThreadForm(threadURL string) bool {
	if _, ok := dat.ParseThreadURL(threadURL); ok {
		return true
	}
	_, ok := dat.ParseShitarabaURL(threadURL)
	return ok
}

type boardThreadRow struct {
	URL         string // 板スレの正規 read.cgi URL や
	Title       string
	Count       int64
	Created     string // スレ開始時刻や。キーがタイムスタンプやないときは "" や
	CreatedUnix string // ソート用の Unix 秒や。不明なときは "" や
	Momentum    string // 1日あたりのレス数や。不明なときは "" や
	MomentumVal string // ソート用の生の勢い値や。不明なときは "" や
	Registered  bool   // もうお気に入りに入っとるかどうかや
}

type boardPageData struct {
	Board    string
	Host     string
	From     string // ページに到達した元のスレ URL や
	BoardURL string // メニューブラウザから来たときの板トップ URL や (WishList 05)
	// NewThreadURL は新規スレ立てフォームへの板トップ URL や
	// (WishList 16)。5ch 板で書き込みが有効なときだけ入る;
	// したらばや書き込み無効やと "" で、リンクは出えへんで
	NewThreadURL string
	Message      string
	// Error は失敗文言（D）や。?error= で受けて .notice-state で
	// 描く（§2.3）。成功文言の Message（E、?message=）とは分ける。
	Error     string
	Threads   []boardThreadRow
	Username  string
	TabBar    template.HTML
	AppHeader template.HTML
	FontStyle template.HTML
	Theme     string
	CSRFToken string
}

//go:embed templates/board.html
var rawBoardPageTmpl string

//go:embed assets/board.js
var rawBoardJS string

//go:embed templates/board_error.html
var rawBoardErrorTmpl string

var (
	boardJS        = normalizeLF(rawBoardJS)
	boardPageTmpl  = template.Must(template.New("board-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(buildBoardPageTemplate()))
	boardErrorTmpl = template.Must(template.New("board-error").Parse(buildBoardErrorTemplate()))
)

func buildBoardPageTemplate() string {
	tmpl := normalizeLF(rawBoardPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", forkCreditHTML())
	tmpl = replaceOnceOrPanic(tmpl, "/*__BOARD_NOTICE_JS__*/", autoDismissNoticeJS("board-message"))
	return replaceOnceOrPanic(tmpl, "/*__BOARD_JS__*/", boardJS)
}

func buildBoardErrorTemplate() string {
	tmpl := normalizeLF(rawBoardErrorTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	return replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
}

// handleBoardPage は板のライブなスレ一覧 (subject.txt から、
// 要求のたびに取得) を見せるやつや。まだお気に入りやない
// スレを登録できるようにや。板の特定は2通りある: ?from= は
// その板の保存済みスレどれかの URL で — スキーム、ホスト、
// プレフィックス、板名は全部その実 URL から来る — もう1つは
// ?boardurl= で、BBS メニューがリンクする板トップ URL や
// (WishList 05 のメニューブラウザ)。まだお気に入りの無い
// 板用やで
func (s *Server) handleBoardPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if !sameOriginRequest(r) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}

	from := strings.TrimSpace(r.URL.Query().Get("from"))
	boardURL := strings.TrimSpace(r.URL.Query().Get("boardurl"))
	boardName, boardHost := "", ""
	shitaraba := false
	var boardLoc dat.Location // メニューモードでの板の位置や
	if sloc, ok := dat.ParseShitarabaURL(from); ok {
		boardName, boardHost, shitaraba = sloc.Category+"/"+sloc.Board, sloc.Host, true
		boardURL = ""
	} else if loc, ok := dat.ParseThreadURL(from); ok {
		boardName, boardHost = loc.Board, loc.Host
		boardURL = ""
	} else if loc, ok := dat.ParseBoardURL(boardURL); ok {
		// メニューモード: 元スレがあらへんから、追加フォームの
		// 戻り先は from= やなくこの板 URL になるで
		boardName, boardHost, boardLoc = loc.Board, loc.Host, loc
		from = ""
	}
	if boardName == "" {
		s.renderBoardError(w, r, http.StatusBadRequest, "その URL やと板が分からんわ。お気に入り一覧の板リンクか、メニューから開いてや")
		return
	}

	if s.subject == nil {
		s.renderBoardError(w, r, http.StatusServiceUnavailable, "板の表示はこのサーバーでは使えんのや")
		return
	}

	var subjects []dat.SubjectThread
	var err error
	if from != "" {
		subjects, err = s.subject.FetchSubject(r.Context(), from)
	} else {
		subjects, err = s.subject.FetchSubjectForBoard(r.Context(), boardLoc)
	}
	if err != nil {
		message := "板のスレ一覧取れんかったわ…"
		if errors.Is(err, dat.ErrForbidden) {
			message = "5ch 側に取得を拒否されたわ（403）。この板からは追加できんで"
		} else if errors.Is(err, dat.ErrNotFound) {
			message = "板のスレ一覧（subject.txt）があらへんかったわ"
		}
		logTarget := from
		if logTarget == "" {
			logTarget = boardLoc.BoardURL()
		}
		log.Printf("板の subject 取れんかったわ (%s): %v", logTarget, err)
		s.renderBoardError(w, r, http.StatusBadGateway, message)
		return
	}

	stored, err := s.store.ListThreads(r.Context(), username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("板画面: スレ一覧取れんかったわ: %v", err)
		return
	}
	registered := make(map[string]bool, len(stored))
	for _, record := range stored {
		registered[record.URL] = true
	}

	now := time.Now()
	rows := make([]boardThreadRow, 0, len(subjects))
	for _, subject := range subjects {
		var threadURL string
		var ok bool
		switch {
		case shitaraba:
			threadURL, ok = dat.ShitarabaThreadURL(from, subject.Key)
		case from != "":
			threadURL, ok = dat.ThreadURL(from, subject.Key)
		default:
			// メニューモード: 正規の read.cgi URL は板の
			// 位置情報そのものから組み立てるで
			threadURL, ok = boardLoc.ThreadURL(subject.Key), subject.Key != ""
		}
		if !ok {
			continue
		}
		row := boardThreadRow{
			URL:        threadURL,
			Title:      subject.Title,
			Count:      subject.Count,
			Registered: registered[threadURL],
		}
		if created, ok := subject.CreatedAt(); ok {
			row.Created = created.Local().Format("2006/01/02 15:04")
			row.CreatedUnix = strconv.FormatInt(created.Unix(), 10)
		}
		if momentum, ok := subject.Momentum(now); ok {
			row.Momentum = strconv.FormatFloat(momentum, 'f', 1, 64)
			row.MomentumVal = strconv.FormatFloat(momentum, 'f', 6, 64)
		}
		rows = append(rows, row)
	}

	// 新規スレ立て (WishList 16) へのリンク: 5ch 板で書き込みが
	// 有効なときだけや。メニューモードは板 URL そのもの、
	// from モードは元スレから板トップ URL を組み立てるんや
	newThreadURL := ""
	if !shitaraba && s.posterFor(username) != nil {
		if boardURL != "" {
			newThreadURL = boardURL
		} else if from != "" {
			if loc, ok := dat.ParseThreadURL(from); ok {
				newThreadURL = loc.BoardURL()
			}
		}
	}

	// 他のリスト系ページと同じで no-store や: 読んでから戻る
	// ボタンでここへ戻ると再リクエストが走るから、タブバーの
	// 未読合計は今の数字になるで
	renderHTML(w, http.StatusOK, true, boardPageTmpl, boardPageData{
		Board:        boardName,
		Host:         boardHost,
		From:         from,
		BoardURL:     boardURL,
		NewThreadURL: newThreadURL,
		Message:      r.URL.Query().Get("message"),
		Error:        r.URL.Query().Get("error"),
		Threads:      rows,
		Username:     username,
		TabBar:       tabBarHTML(tabBoards, totalUnread(stored)),
		AppHeader:    s.appHeader(r),
		FontStyle:    s.fontStyle(r.Context()),
		Theme:        s.themeName(r.Context()),
		CSRFToken:    csrfTokenFromContext(r),
	}, "板画面描けんかったわ")
}

// handleAddThread は板のスレ1件を新しいお気に入りとして登録
// するやつや (POST /threads/add)。登録は store がサーバー
// 追加保護フラグ付きでやる; このハンドラはフォームを検証
// して、結果を板ページに戻して知らせるで
func (s *Server) handleAddThread(w http.ResponseWriter, r *http.Request) {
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
	title := strings.TrimSpace(r.FormValue("title"))
	from := strings.TrimSpace(r.FormValue("from"))
	boardURL := strings.TrimSpace(r.FormValue("boardurl"))

	// 成功文言は E として message=、失敗文言は D として
	// error= で返す（§2.3）。戻り先の決め方は共通や。
	redirectWithKey := func(key, message string) {
		if from != "" && knownThreadForm(from) {
			redirectWithFlash(w, r, "/board?from="+url.QueryEscape(from), key, message)
			return
		}
		if _, ok := dat.ParseBoardURL(boardURL); ok {
			// 板ページへはメニューブラウザから来た: 板トップ
			// URL でそこへ戻るで
			redirectWithFlash(w, r, "/board?boardurl="+url.QueryEscape(boardURL), key, message)
			return
		}
		redirectWithFlash(w, r, "/", key, message)
	}
	redirectWith := func(message string) { redirectWithKey("message", message) }
	redirectWithError := func(message string) { redirectWithKey("error", message) }

	if threadURL == "" || title == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if !knownThreadForm(threadURL) {
		redirectWithError("その URL は追加できんわ")
		return
	}

	count := int64(0)
	if raw := strings.TrimSpace(r.FormValue("count")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			http.Error(w, "count の値が変やで", http.StatusBadRequest)
			return
		}
		count = parsed
	}

	added, err := s.store.AddThread(r.Context(), username, threadURL, title, "★", count)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("スレ追加できんかったわ: %v", err)
		return
	}

	if added {
		redirectWith("お気に入りに追加したで。次の同期で端末に届くで")
	} else {
		redirectWith("そのスレはもう登録されとるで")
	}
}

type boardErrorData struct {
	Message   string
	AppHeader template.HTML
	FontStyle template.HTML
	Theme     string
}

func (s *Server) renderBoardError(w http.ResponseWriter, r *http.Request, status int, message string) {
	renderHTML(w, status, false, boardErrorTmpl, boardErrorData{Message: message, AppHeader: s.appHeader(r), FontStyle: s.fontStyle(r.Context()), Theme: s.themeName(r.Context())}, "板エラー画面描けんかったわ")
}
