package app

import (
	"html/template"
	"log"
	"net/http"

	"github.com/romtenma/monasync/pkg/store"
)

type trashPageData struct {
	Username  string
	Message   string
	Trashed   []store.DeletedThreadRecord
	TabBar    template.HTML
	FontStyle template.HTML
	Theme     string
	CSRFToken string
}

var trashPageTmpl = template.Must(template.New("trash-page").Parse(`<!DOCTYPE html>
<html lang="en" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>なんJ Sync — ゴミ箱やで</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.14); --accent: #0f766e; --accent-strong: #115e59; --paper: rgba(255, 251, 245, 0.92); --danger: #b42318; --danger-bg: #fff1ef; }
    * { box-sizing: border-box; }
    body { margin: 0; min-height: 100vh; padding-bottom: 88px; font-family: "Bahnschrift", "Yu Gothic UI", "Segoe UI Variable Text", sans-serif; color: var(--ink); background: linear-gradient(160deg, #fbf6ee 0%, #f3e6d6 52%, #efe3d7 100%); }
    .shell { width: min(1120px, calc(100% - 32px)); margin: 32px auto; padding: 28px; border-radius: 24px; background: var(--paper); box-shadow: 0 24px 60px rgba(69,44,23,0.12); }
    h1 { margin: 0 0 6px; font-size: 2rem; letter-spacing: -0.03em; }
    .sub { color: var(--muted); margin: 0 0 18px; }
    .notice { margin: 0 0 20px; padding: 14px 16px; border-left: 4px solid var(--accent); border-radius: 14px; background: rgba(15,118,110,0.08); }
    .table-wrap { overflow-x: auto; border: 1px solid var(--line); border-radius: 18px; background: rgba(255,255,255,0.72); }
    table { width: 100%; border-collapse: collapse; min-width: 640px; }
    th, td { padding: 14px 16px; text-align: left; border-bottom: 1px solid var(--line); vertical-align: top; }
    th { font-size: 0.82rem; text-transform: uppercase; letter-spacing: 0.08em; color: var(--muted); background: rgba(255,250,244,0.88); }
    tr:last-child td { border-bottom: 0; }
    .title { font-weight: 700; margin-bottom: 6px; }
    .url { color: var(--muted); word-break: break-all; font-size: 0.92rem; }
    .dir { font-weight: 700; color: var(--accent-strong); }
    .metrics { font-feature-settings: "tnum" 1; white-space: nowrap; }
    .empty { padding: 40px 24px; text-align: center; color: var(--muted); }
    a.back { color: var(--accent-strong); font-weight: 700; }
    button.restore { border: 0; border-radius: 999px; padding: 8px 14px; background: rgba(15,118,110,0.12); color: var(--accent-strong); font: inherit; font-weight: 700; cursor: pointer; }
    button.purge { border: 0; border-radius: 999px; padding: 8px 14px; background: var(--danger-bg); color: var(--danger); font: inherit; font-weight: 700; cursor: pointer; }
    form.inline { display: inline; }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <p><a class="back" href="/">← お気に入り一覧やで</a></p>
    <h1>ゴミ箱やで</h1>
    <p class="sub">消したスレはここに置いてあるで。戻すとお気に入りに復活して、次の同期で端末にも戻るで。完全削除したらもう戻らへんで</p>
    {{if .Message}}<p class="notice">{{.Message}}</p>{{end}}
    <section class="table-wrap">
      {{if .Trashed}}
      <table>
        <thead>
          <tr>
            <th>スレ</th>
            <th>フォルダ</th>
            <th>既読</th>
            <th>現在位置</th>
            <th>レス数</th>
            <th></th>
          </tr>
        </thead>
        <tbody>
          {{range .Trashed}}
          <tr>
            <td>
              <div class="title">{{if .Title}}{{.Title}}{{else}}（データあらへん — 戻せんわ）{{end}}</div>
              <div class="url">{{.URL}}</div>
            </td>
            <td class="dir">{{.Dir}}</td>
            <td class="metrics">{{.Read}}</td>
            <td class="metrics">{{.Now}}</td>
            <td class="metrics">{{.Count}}</td>
            <td style="white-space: nowrap;">
              {{if .Title}}
              <form class="inline" method="post" action="/threads/restore">
                <input type="hidden" name="csrf" value="{{$.CSRFToken}}">
                <input type="hidden" name="url" value="{{.URL}}">
                <button class="restore" type="submit">戻すで</button>
              </form>
              {{end}}
              <form class="inline" method="post" action="/threads/purge">
                <input type="hidden" name="csrf" value="{{$.CSRFToken}}">
                <input type="hidden" name="url" value="{{.URL}}">
                <button class="purge" type="submit">完全削除や</button>
              </form>
            </td>
          </tr>
          {{end}}
        </tbody>
      </table>
      {{else}}
      <div class="empty">ゴミ箱は空っぽやで</div>
      {{end}}
    </section>
  </main>
  {{.TabBar}}
</body>
</html>`))

func (s *Server) handleTrashPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	trashed, err := s.store.ListTrashedThreads(r.Context(), username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("ゴミ箱一覧取れんかったわ: %v", err)
		return
	}

	// 他のタブバー画面と同じで no-store や: 戻る/進むで復元されたら
	// 再リクエストが走るから、ゴミ箱の中身もタブバーの未読合計も
	// 今の状態が出るで
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := trashPageTmpl.Execute(w, trashPageData{
		Username:  username,
		Message:   r.URL.Query().Get("message"),
		Trashed:   trashed,
		TabBar:    tabBarHTML(tabTrash, s.unreadTotal(r.Context(), username)),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
		CSRFToken: csrfTokenFromContext(r),
	}); err != nil {
		log.Printf("ゴミ箱画面描けんかったわ: %v", err)
	}
}
