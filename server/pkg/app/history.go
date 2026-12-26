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

// 履歴ページ (WishList 18) は読み込み履歴と書き込み履歴を出す
// やつや。タブバーは1つの「履歴」タブだけで、中で読み込み /
// 書き込みを切り替える。ChMate は履歴と
// 書込履歴を別タブにしとるけど、WebUI は1タブにまとめたんや。
// どっちもユーザー別で、保持は 200 件まで、1ページ 50 件や。
// 履歴は見るたびに変わるから no-store で出すで
const historyPageSize = 50

type historyRow struct {
	URL     string
	Title   string
	Excerpt string
	At      string
}

type historyPageData struct {
	Kind       string // "read" か "post" や
	Rows       []historyRow
	Page       int
	TotalPages int
	Total      int
	HasPrev    bool
	HasNext    bool
	TabBar     template.HTML
	AppHeader  template.HTML
	FontStyle  template.HTML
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
	return replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", forkCreditHTML())
}

// handleHistoryPage は履歴ページを描くやつや。kind=read が読み込み
// 履歴 (既定)、kind=post が書き込み履歴や。page は1からで、範囲外は
// 端に寄せるで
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
		Kind:       kind,
		Rows:       rows,
		Page:       page,
		TotalPages: totalPages,
		Total:      total,
		HasPrev:    page > 1,
		HasNext:    page < totalPages,
		TabBar:     tabBarHTML(tabHistory, s.unreadTotal(ctx, username)),
		AppHeader:  s.appHeader(r),
		FontStyle:  s.fontStyle(ctx),
		Theme:      s.themeName(ctx),
	}, "履歴画面描けんかったわ")
}

// formatHistoryTime は RFC3339Nano の時刻を「2006/01/02 15:04」
// に直すやつや。読めへんかったら元の文字列をそのまま返すで
func formatHistoryTime(raw string) string {
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return raw
	}
	return parsed.In(time.Local).Format("2006/01/02 15:04")
}

// excerptOf は本文の先頭 100 文字だけを抜くやつや。書き込み履歴は
// 抜粋だけ残す決まりや (WishList 18)。100 文字ちょうどまでは
// そのまま、超えたら 100 文字で切るで
func excerptOf(body string) string {
	runes := []rune(body)
	if len(runes) <= 100 {
		return body
	}
	return string(runes[:100])
}
