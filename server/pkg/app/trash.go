package app

import (
	"html/template"
	"log"
	"net/http"

	"github.com/romtenma/monasync/pkg/store"
)

type trashPageData struct {
	Username string
	Message  string
	// Error は失敗文言（D）や。?error= で受けて .notice-state で
	// 描く（§2.3）。成功文言の Message（E、?message=）とは分ける。
	Error     string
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
    body { margin: 0; min-height: 100vh; padding-bottom: 88px; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif; color: var(--ink); background: linear-gradient(160deg, #fbf6ee 0%, #f3e6d6 52%, #efe3d7 100%); }
    /* .shell・h1・.notice のページ規則は削除した（§2.6.2）：
       ベース（theme.go）が同じ項目を決めており、ページ側は
       負けていた／重なっていたためや。.table-wrap は角・背景を
       削除し、罫と横スクロールだけ残す。 */
    .table-wrap { overflow-x: auto; border: 1px solid var(--line); }
    table { width: 100%; border-collapse: collapse; min-width: 640px; }
    th, td { padding: 14px 16px; text-align: left; border-bottom: 1px solid var(--line); vertical-align: top; }
    th { font-size: 0.82rem; text-transform: uppercase; letter-spacing: 0.08em; color: var(--muted); background: rgba(255,250,244,0.88); }
    tr:last-child td { border-bottom: 0; }
    .title { font-weight: 700; margin-bottom: 6px; }
    .url { color: var(--muted); word-break: break-all; font-size: 0.92rem; }
    .dir { font-weight: 700; color: var(--accent-strong); }
    .metrics { font-feature-settings: "tnum" 1; white-space: nowrap; }
    /* a.back は削除した（§2.4.4）：戻るリンクは nav.links
       （ベース）に統一するためや。button.restore の文字色は
       B'''（§2.2.5）で --ink に変えた（灰で白文字になって
       読めなかったため）。restore／purge の角 999px は死に
       ルール（ベースの button 規則が角 0 にする）として削除。
       padding は統一性レビュー F7 で B'' の基準（10px 14px）に
       揃えた：purge は B'' そのもの、restore は同じ行に並ぶ
       相方やから同じ大きさにする。restore の地のティール tint は
       light 用で、灰では theme.go の hai 上書きが --panel-light
       にする（統一性レビュー F2）。 */
    button.restore { border: 0; padding: 10px 14px; background: rgba(15,118,110,0.12); color: var(--ink); font: inherit; font-weight: 700; cursor: pointer; }
    button.purge { border: 0; padding: 10px 14px; background: var(--danger-bg); color: var(--danger); font: inherit; font-weight: 700; cursor: pointer; }
    form.inline { display: inline; }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/">← お気に入り一覧やで</a></nav>
    <h1>ゴミ箱やで</h1>
    <p class="sub">消したスレはここに置いてあるで。戻すとお気に入りに復活して、次の同期で端末にも戻るで。完全削除したらもう戻らへんで</p>
    {{if .Message}}<p class="notice" id="trash-message">{{.Message}}</p>{{end}}
    {{if .Error}}<p class="notice notice-state">{{.Error}}</p>{{end}}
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
` + forkCreditHTML() + `
  </main>
  {{.TabBar}}
  <script>
    // 一時的なお知らせ（ゴミ箱の成功メッセージ）は 8秒たったら
    // フェードして消えるで。一覧のメッセージとおんなじ扱いや。
    // 失敗文言（.notice-state、?error=）は対象にせえへん（§2.3）。
    (() => {
      ` + stripMessageQueryJS + `
      const dismiss = (el) => {
        if (!el) { return; }
        if (el._dismissTimer) { clearTimeout(el._dismissTimer); }
        if (el._removeTimer) { clearTimeout(el._removeTimer); }
        el._dismissTimer = setTimeout(() => {
          el.style.transition = 'opacity 0.5s';
          el.style.opacity = '0';
          el._removeTimer = setTimeout(() => el.remove(), 500);
        }, 8000);
      };
      dismiss(document.getElementById('trash-message'));
    })();
  </script>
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
		Error:     r.URL.Query().Get("error"),
		Trashed:   trashed,
		TabBar:    tabBarHTML(tabTrash, s.unreadTotal(r.Context(), username)),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
		CSRFToken: csrfTokenFromContext(r),
	}); err != nil {
		log.Printf("ゴミ箱画面描けんかったわ: %v", err)
	}
}
