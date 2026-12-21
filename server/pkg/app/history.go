package app

import (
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
	FontStyle  template.HTML
	Theme      string
}

var historyPageTmpl = template.Must(template.New("history-page").Funcs(template.FuncMap{
	"urlquery": url.QueryEscape,
	"add":      func(a, b int) int { return a + b },
	"sub":      func(a, b int) int { return a - b },
}).Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>なんJ Sync — 履歴やで</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root {
      color-scheme: light;
      --bg: #f6efe3;
      --paper: rgba(255, 251, 245, 0.92);
      --ink: #1d1a17;
      --muted: #6b6258;
      --line: rgba(77, 57, 36, 0.14);
      --accent: #0f766e;
      --accent-strong: #115e59;
      --shadow: 0 24px 60px rgba(69, 44, 23, 0.12);
    }

    * { box-sizing: border-box; }

    body {
      margin: 0;
      min-height: 100vh;
      padding-bottom: 88px;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif;
      color: var(--ink);
      background:
        radial-gradient(circle at top left, rgba(15, 118, 110, 0.18), transparent 26%),
        linear-gradient(160deg, #fbf6ee 0%, #f3e6d6 52%, #efe3d7 100%);
    }

    .shell {
      width: min(1120px, calc(100% - 32px));
      margin: 32px auto;
      padding: 28px;
      border: 1px solid rgba(255, 255, 255, 0.45);
      border-radius: 24px;
      background: var(--paper);
      box-shadow: var(--shadow);
    }

    /* h1 のページ規則は削除した（§2.6.2）：ベース（theme.go）が
       同じ項目を決めており、ページ側は負けていたためや。
       .kind-switch a と .pager a の角 999px、.row の角・背景、
       .empty も同じく死にルール／ベースの規則と重なるため
       削除した（.empty はベースの F 規則に移した）。
       .row は padding・罫だけ残す。 */
    .kind-switch { display: flex; gap: 8px; margin: 0 0 18px; }
    /* 非選択側もボタン形にする（統一性レビュー F9）：一覧の
       ソートバー（B' 相当：入力欄色の地・本文色・罫）と形を
       揃える。地なし文字やと「押せる切替」に見えへんためや。
       リンク遷移の実装はそのままで、見た目だけ合わせる。
       padding はページャーと揃えた 8px 16px のまま。 */
    .kind-switch a {
      padding: 8px 16px;
      border: 1px solid var(--line);
      background: var(--input-bg);
      color: var(--ink);
      font-weight: 700;
      text-decoration: none;
    }
    .kind-switch a.active { color: var(--paper); background: var(--accent); border-color: var(--accent); }

    .rows { display: flex; flex-direction: column; gap: 10px; }
    .row {
      padding: 12px 14px;
      border: 1px solid var(--line);
    }
    .row a.title { color: var(--ink); font-weight: 700; text-decoration: none; }
    .row a.title:hover { text-decoration: underline; }
    .row .at { margin-top: 2px; color: var(--muted); font-size: 0.85rem; }
    .row .excerpt { margin-top: 6px; color: var(--muted); font-size: 0.92rem; white-space: pre-wrap; overflow-wrap: anywhere; }

    .pager { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-top: 20px; }
    .pager a {
      padding: 8px 16px;
      border: 1px solid var(--line);
      color: var(--accent-strong);
      font-weight: 700;
      text-decoration: none;
    }
    .pager a.disabled { visibility: hidden; }
    .pager .range { color: var(--muted); font-size: 0.9rem; }
  ` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <h1>履歴やで</h1>
    <p class="sub">読んだスレと書いたレスの記録やで。200 件まで残るで。</p>
    <nav class="kind-switch">
      <a href="/history?kind=read"{{if eq .Kind "read"}} class="active" aria-current="page"{{end}}>読み込み履歴やん</a>
      <a href="/history?kind=post"{{if eq .Kind "post"}} class="active" aria-current="page"{{end}}>書き込み履歴やん</a>
    </nav>
    {{if .Rows}}
    <div class="rows">
      {{range .Rows}}
      <div class="row">
        <a class="title" href="/thread?url={{.URL | urlquery}}">{{.Title}}</a>
        <div class="at">{{.At}}</div>
        {{if .Excerpt}}<div class="excerpt">{{.Excerpt}}</div>{{end}}
      </div>
      {{end}}
    </div>
    <nav class="pager">
      {{if .HasPrev}}<a href="/history?kind={{.Kind}}&amp;page={{sub .Page 1}}">前へ</a>{{else}}<a class="disabled" aria-hidden="true">前へ</a>{{end}}
      <span class="range">{{.Page}} ページ目 / 全 {{.TotalPages}} ページ（{{.Total}} 件）</span>
      {{if .HasNext}}<a href="/history?kind={{.Kind}}&amp;page={{add .Page 1}}">次へ</a>{{else}}<a class="disabled" aria-hidden="true">次へ</a>{{end}}
    </nav>
    {{else}}
    <div class="empty">{{if eq .Kind "post"}}書き込み履歴あらへんわ{{else}}読み込み履歴あらへんわ{{end}}</div>
    {{end}}
` + forkCreditHTML() + `
  </main>
  {{.TabBar}}
</body>
</html>`))

// handleHistoryPage は履歴ページを描くやつや。kind=read が読み込み
// 履歴 (既定)、kind=post が書き込み履歴や。page は1からで、範囲外は
// 端に寄せるで
func (s *Server) handleHistoryPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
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

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := historyPageTmpl.Execute(w, historyPageData{
		Kind:       kind,
		Rows:       rows,
		Page:       page,
		TotalPages: totalPages,
		Total:      total,
		HasPrev:    page > 1,
		HasNext:    page < totalPages,
		TabBar:     tabBarHTML(tabHistory, s.unreadTotal(ctx, username)),
		FontStyle:  s.fontStyle(ctx),
		Theme:      s.themeName(ctx),
	}); err != nil {
		log.Printf("履歴画面描けんかったわ: %v", err)
	}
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
