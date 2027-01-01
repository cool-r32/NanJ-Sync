package app

import (
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
)

// boardIndexEntry は板一覧の1板分: 板の識別子は既存の板
// 機能がスレ URL から導出するもの (read.cgi の板セグメントと
// ホスト) で、その板の代表お気に入り (板ページへはその板の
// いずれかのスレ経由で /board?from= として遷移する) と、その板の
// 保存済みスレ全体のお気に入り数/未読数を持つ。
type boardIndexEntry struct {
	Board        string
	Host         string
	From         string // この板の代表スレ URL
	Threads      int
	Unread       int64
	SearchTitles string // 絞り込み検索用にその板のお気に入りスレタイトルを改行で連結した文字列
	searchTitles []string
}

// aggregateBoards はお気に入りリストを板ごとに集約する。
// URL が read.cgi の形式でないスレは板を導出できないため飛ばす。
// お気に入りリストがそのような行に板リンクを出さないのと
// まったく同じ挙動である。板の代表スレは渡された順の最初のもの
// (ハンドラは表示順を渡すため選択は決定的) で、結果は
// 板名、次にホストでソートする。
func aggregateBoards(threads []store.ThreadRecord) []boardIndexEntry {
	index := make(map[string]int)
	boards := make([]boardIndexEntry, 0)
	for _, thread := range threads {
		link := boardLink(thread.URL)
		if link == nil {
			continue
		}
		key := link.Host + "\x00" + link.Board
		if i, ok := index[key]; ok {
			boards[i].Threads++
			boards[i].Unread += thread.Unread()
			if thread.Title != "" {
				boards[i].searchTitles = append(boards[i].searchTitles, thread.Title)
			}
			continue
		}
		index[key] = len(boards)
		entry := boardIndexEntry{
			Board:   link.Board,
			Host:    link.Host,
			From:    thread.URL,
			Threads: 1,
			Unread:  thread.Unread(),
		}
		if thread.Title != "" {
			entry.searchTitles = []string{thread.Title}
		}
		boards = append(boards, entry)
	}
	for i := range boards {
		boards[i].SearchTitles = strings.Join(boards[i].searchTitles, "\n")
	}
	sort.Slice(boards, func(i, j int) bool {
		if boards[i].Board != boards[j].Board {
			return boards[i].Board < boards[j].Board
		}
		return boards[i].Host < boards[j].Host
	})
	return boards
}

type boardsPageData struct {
	Boards     []boardIndexEntry
	TabBar     template.HTML
	AppHeader  template.HTML
	FontStyle  template.HTML
	ForkCredit template.HTML
	Theme      string
	PublicMode bool
}

//go:embed templates/boards.html
var rawBoardsPageTmpl string

var boardsPageTmpl = template.Must(template.New("boards-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(buildBoardsPageTemplate()))

func buildBoardsPageTemplate() string {
	tmpl := normalizeLF(rawBoardsPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	return replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", "{{.ForkCredit}}")
}

// handleBoardsPage はお気に入りに出てくる板の一覧を出す
// (GET /boards)。各板は既存の /board ページへ
// リンクする。他のリスト系ページと同じく store の
// ライブビューであり no-store で返す。
func (s *Server) handleBoardsPage(w http.ResponseWriter, r *http.Request) {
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
		log.Printf("板一覧: スレ一覧取れんかったわ: %v", err)
		return
	}
	sortThreadsForDisplay(threads)

	renderHTML(w, http.StatusOK, true, boardsPageTmpl, boardsPageData{
		Boards:     aggregateBoards(threads),
		TabBar:     tabBarHTML(tabBoards, totalUnread(threads)),
		AppHeader:  s.appHeader(r),
		FontStyle:  s.fontStyle(r.Context()),
		ForkCredit: s.forkCredit(),
		Theme:      s.themeName(r.Context()),
		PublicMode: s.cfg.PublicMode,
	}, "板一覧画面描けんかったわ")
}
