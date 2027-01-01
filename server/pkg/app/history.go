package app

import (
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/store"
)

// 履歴ページ (WishList 18) は読み込み履歴と書き込み履歴を表示
// する。タブバーは1つの「履歴」タブだけで、内部で読み込み /
// 書き込みを切り替える。ChMate は履歴と
// 書込履歴を別タブにしているが、WebUI は1タブにまとめている。
// どちらもユーザー別で、保持上限は 200 件、1ページ 50 件。
// 履歴は閲覧のたびに変わるため no-store で返す。
const historyPageSize = 50

type historyRow struct {
	URL     string
	Title   string
	Excerpt string
	At      string
}

type historyPageData struct {
	Kind          string // "read" か "post"
	SearchEnabled bool
	Rows          []historyRow
	Page       int
	TotalPages int
	Total      int
	HasPrev    bool
	HasNext    bool
	TabBar     template.HTML
	AppHeader  template.HTML
	FontStyle  template.HTML
	ForkCredit template.HTML
	Theme      string
}

//go:embed templates/history.html
var rawHistoryPageTmpl string

var historyPageTmpl = template.Must(template.New("history-page").Funcs(template.FuncMap{
	"urlquery": url.QueryEscape,
	"add":      func(a, b int) int { return a + b },
	"sub":      func(a, b int) int { return a - b },
}).Parse(buildHistoryPageTemplate()))

func buildHistoryPageTemplate() string {
	tmpl := normalizeLF(rawHistoryPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	return replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", "{{.ForkCredit}}")
}

// handleHistoryPage は履歴ページを描く。kind=read が読み込み
// 履歴 (既定)、kind=post が書き込み履歴。page は1からで、範囲外は
// 端に丸める。
func (s *Server) handleHistoryPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if kind != "post" {
		kind = "read"
	}
	page := 1
	if n, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("page"))); err == nil && n > 0 {
		page = n
	}

	ctx := r.Context()
	var total int
	var err error
	if kind == "post" {
		total, err = s.store.CountPostHistory(ctx, username)
	} else {
		total, err = s.store.CountReadHistory(ctx, username)
	}
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("履歴画面: 件数取れんかったわ: %v", err)
		return
	}
	totalPages := (total + historyPageSize - 1) / historyPageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}

	var entries []store.HistoryEntry
	if kind == "post" {
		entries, err = s.store.ListPostHistory(ctx, username, historyPageSize, (page-1)*historyPageSize)
	} else {
		entries, err = s.store.ListReadHistory(ctx, username, historyPageSize, (page-1)*historyPageSize)
	}
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("履歴画面: 履歴取れんかったわ: %v", err)
		return
	}

	rows := make([]historyRow, 0, len(entries))
	for _, entry := range entries {
		rows = append(rows, historyRow{
			URL:     entry.URL,
			Title:   entry.Title,
			Excerpt: entry.Excerpt,
			At:      formatHistoryTime(entry.At),
		})
	}

	renderHTML(w, http.StatusOK, true, historyPageTmpl, historyPageData{
		Kind:          kind,
		SearchEnabled: s.searchAvailable(),
		Rows:          rows,
		Page:       page,
		TotalPages: totalPages,
		Total:      total,
		HasPrev:    page > 1,
		HasNext:    page < totalPages,
		TabBar:     tabBarHTML(tabHistory, s.unreadTotal(ctx, username)),
		AppHeader:  s.appHeader(r),
		FontStyle:  s.fontStyle(ctx),
		ForkCredit: s.forkCredit(),
		Theme:      s.themeName(ctx),
	}, "履歴画面描けんかったわ")
}

// formatHistoryTime は RFC3339Nano の時刻を「2006/01/02 15:04」
// に変換する。パースできなければ元の文字列をそのまま返す。
func formatHistoryTime(raw string) string {
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return raw
	}
	return parsed.In(time.Local).Format("2006/01/02 15:04")
}

// excerptOf は本文の先頭 100 文字だけを抽出する。書き込み履歴は
// 抜粋のみ残す仕様 (WishList 18)。100 文字ちょうどまでは
// そのまま、超えたら 100 文字で切り詰める。
func excerptOf(body string) string {
	runes := []rune(body)
	if len(runes) <= 100 {
		return body
	}
	return string(runes[:100])
}
