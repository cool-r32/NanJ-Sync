package app

import (
	"html/template"
	"log"
	"net/http"
	"net/url"
	"sort"

	"github.com/romtenma/monasync/pkg/store"
)

// boardIndexEntry は板一覧の1板分や: 板の正体は既存の板
// 機能がスレ URL から導くもの (read.cgi の板セグメントと
// ホスト) で、その板の代表お気に入り (板ページへはその板の
// どれかのスレ経由で /board?from= として行く) と、その板の
// 保存済みスレ全体のお気に入り数/未読数を持つで
type boardIndexEntry struct {
	Board   string
	Host    string
	From    string // この板の代表スレ URL や
	Threads int
	Unread  int64
}

// aggregateBoards はお気に入りリストを板ごとに畳むやつや。
// URL が read.cgi の形をしとらんスレは板を導けんから飛ばす。
// お気に入りリストがそういう行に板リンクを出さへんのと
// まったく同じや。板の代表スレは渡された順の最初のもん
// (ハンドラは表示順を渡すから選択は決定的や) で、結果は
// 板名、それからホストでソートするで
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
			continue
		}
		index[key] = len(boards)
		boards = append(boards, boardIndexEntry{
			Board:   link.Board,
			Host:    link.Host,
			From:    thread.URL,
			Threads: 1,
			Unread:  thread.Unread(),
		})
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
	Boards    []boardIndexEntry
	TabBar    template.HTML
	FontStyle template.HTML
	Theme     string
}

var boardsPageTmpl = template.Must(template.New("boards-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>なんJ Sync — 板一覧やで</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; --accent-strong: #115e59; }
    * { box-sizing: border-box; }
    body { margin: 0; padding-bottom: 88px; font-family: "Yu Gothic UI", "Hiragino Sans", sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    h1 { font-size: 1.25rem; line-height: 1.4; margin: 8px 0 4px; }
    .meta { color: var(--muted); font-size: 0.85rem; margin-bottom: 12px; }
    table { width: 100%; border-collapse: collapse; background: rgba(255,255,255,0.8); border: 1px solid var(--line); border-radius: 12px; overflow: hidden; }
    th, td { padding: 9px 12px; text-align: left; border-bottom: 1px solid var(--line); vertical-align: top; font-size: 0.92rem; }
    th { color: var(--muted); font-size: 0.8rem; background: rgba(255,250,244,0.9); }
    tr:last-child td { border-bottom: 0; }
    td.num, th.num { text-align: right; font-feature-settings: "tnum" 1; white-space: nowrap; }
    .board-name a { color: var(--accent-strong); font-weight: 700; }
    .host { color: var(--muted); font-size: 0.85rem; }
    .unread-badge { display: inline-block; min-width: 2.2em; text-align: center; padding: 2px 8px; border-radius: 999px; background: var(--accent); color: #fff; font-weight: 700; font-size: 0.85rem; }
    .empty { padding: 40px 24px; text-align: center; color: var(--muted); border: 1px solid var(--line); border-radius: 12px; background: rgba(255,255,255,0.8); }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <h1>板一覧やで</h1>
    <div class="meta">お気に入りのスレがある板やで ／ {{len .Boards}} 板</div>
    <p style="margin: 0 0 14px;"><a href="/boards/menu" style="color: var(--accent-strong); font-weight: 700;">メニューから板を探すで →</a></p>
    {{if .Boards}}
    <table>
      <thead>
        <tr><th>板</th><th class="num">スレ数</th><th class="num">未読</th></tr>
      </thead>
      <tbody>
        {{range .Boards}}
        <tr>
          <td class="board-name"><a href="/board?from={{urlquery .From}}">{{.Board}}</a> <span class="host">({{.Host}})</span></td>
          <td class="num">{{.Threads}}</td>
          <td class="num">{{if gt .Unread 0}}<span class="unread-badge">{{.Unread}}</span>{{else}}0{{end}}</td>
        </tr>
        {{end}}
      </tbody>
    </table>
    {{else}}
    <div class="empty">板あらへんわ</div>
    {{end}}
  </main>
  {{.TabBar}}
</body>
</html>`))

// handleBoardsPage はお気に入りに出てくる板の一覧を出す
// やつや (GET /boards)。各板は既存の /board ページへ
// リンクしとる。他のリスト系ページと同じで store の
// ライブビューやし no-store で出すで
func (s *Server) handleBoardsPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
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

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := boardsPageTmpl.Execute(w, boardsPageData{
		Boards:    aggregateBoards(threads),
		TabBar:    tabBarHTML(tabBoards, totalUnread(threads)),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}); err != nil {
		log.Printf("板一覧画面描けんかったわ: %v", err)
	}
}
