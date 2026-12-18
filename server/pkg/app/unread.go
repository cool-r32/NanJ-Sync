package app

import (
	"html/template"
	"log"
	"net/http"
	"net/url"

	"github.com/romtenma/monasync/pkg/store"
)

type unreadPageData struct {
	Username     string
	ThreadGroups []adminThreadGroup
	ThreadCount  int
	TotalUnread  int64
	TabBar       template.HTML
	FontStyle    template.HTML
	Theme        string
}

// 未読画面は ChMate の未読タブを WebUI の画面にしたやつや:
// 未読レスのあるお気に入りを、全リストと同じ正規の並びと
// Dir グループで出す、それだけや。全リストと違って
// クライアント側のソートスクリプトも編集/削除の操作もあらへん:
// これは読むためのリストや（ChMate の未読タブにも列ソートは
// あらへん）、並びはサーバーが描いて、変更はスレやんタブ側の
// 仕事や。スクリプトが無いから、ページ内再ソートの既定順
// ミラーがずれる心配もあらへんで
var unreadPageTmpl = template.Must(template.New("unread-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape, "boardlink": boardLink}).Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>なんJ Sync — 未読やで</title>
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
      font-family: "Bahnschrift", "Yu Gothic UI", "Segoe UI Variable Text", sans-serif;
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

    h1 {
      margin: 0;
      font-size: clamp(1.6rem, 3vw, 2.4rem);
      line-height: 1.1;
      letter-spacing: -0.03em;
    }

    .sub {
      margin: 10px 0 20px;
      color: var(--muted);
      font-size: 0.98rem;
    }

    .table-wrap {
      overflow-x: auto;
      border: 1px solid var(--line);
      border-radius: 18px;
      background: rgba(255, 255, 255, 0.72);
    }

    table {
      width: 100%;
      border-collapse: collapse;
      min-width: 640px;
    }

    th, td {
      padding: 14px 16px;
      text-align: left;
      border-bottom: 1px solid var(--line);
      vertical-align: top;
    }

    th {
      font-size: 0.82rem;
      text-transform: uppercase;
      letter-spacing: 0.08em;
      color: var(--muted);
      background: rgba(255, 250, 244, 0.88);
    }

    tr:last-child td {
      border-bottom: 0;
    }

    tr.dir-group-header td {
      background: rgba(15, 118, 110, 0.12);
      color: var(--accent-strong);
      font-weight: 700;
      font-size: 1.02rem;
      letter-spacing: 0.04em;
      padding: 10px 16px;
    }

    .title {
      font-weight: 700;
      margin-bottom: 6px;
    }

    .title a {
      color: var(--accent-strong);
    }

    .url {
      color: var(--muted);
      word-break: break-all;
      font-size: 0.92rem;
    }

    .dir {
      font-weight: 700;
      color: var(--accent-strong);
    }

    .metrics {
      font-feature-settings: "tnum" 1;
      white-space: nowrap;
    }

    .unread-badge {
      display: inline-block;
      min-width: 2.2em;
      text-align: center;
      padding: 2px 8px;
      border-radius: 999px;
      background: var(--accent);
      color: #fff;
      font-weight: 700;
    }

    .empty {
      padding: 40px 24px;
      text-align: center;
      color: var(--muted);
    }

    @media (max-width: 760px) {
      .shell {
        width: min(100% - 16px, 100%);
        margin: 8px auto;
        padding: 20px;
        border-radius: 20px;
      }
    }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <h1>未読やで</h1>
    <p class="sub" data-total-unread="{{.TotalUnread}}">{{.ThreadCount}} スレ ／ 未読は合計 {{.TotalUnread}} 件やで</p>
    <section class="table-wrap">
      {{if .ThreadGroups}}
      <table>
        <thead>
          <tr>
            <th>スレ</th>
            <th>フォルダ</th>
            <th>既読</th>
            <th>現在位置</th>
            <th>レス数</th>
            <th>未読</th>
          </tr>
        </thead>
        <tbody>
          {{range .ThreadGroups}}
          <tr class="dir-group-header"><td colspan="6">{{.Dir}}</td></tr>
          {{range .Threads}}
          <tr>
            <td>
              <div class="title"><a href="/thread?url={{urlquery .URL}}">{{.Title}}</a></div>
              {{with boardlink .URL}}<div class="url">板やで: <a href="/board?from={{urlquery .From}}" style="color: var(--accent-strong); font-weight: 700;">{{.Board}}</a> <span style="color: var(--muted);">({{.Host}})</span></div>{{end}}
            </td>
            <td class="dir">{{.Dir}}</td>
            <td class="metrics">{{.Read}}</td>
            <td class="metrics">{{.Now}}</td>
            <td class="metrics">{{.Count}}</td>
            <td class="metrics"><span class="unread-badge">{{.Unread}}</span></td>
          </tr>
          {{end}}
          {{end}}
        </tbody>
      </table>
      {{else}}
      <div class="empty">未読のスレあらへんわ</div>
      {{end}}
    </section>
  </main>
  {{.TabBar}}
  <script>
    // 戻ってきたときだけやのうて、開くたびに合計を取り直して
    // 変わっとったら描き直すで。no-store で再取得はされとるけど、
    // ツリー表示の既読ビーコン (pagehide で送るやつ) がまだ
    // サーバーに届いとらんかったら、取り直した合計が古いままに
    // なるからな。取り直しは戻る/進むの検出 (navigation.type が
    // back_forward) に頼っとったけど、iOS Chrome (WKWebView)
    // ではその検出が効かへん — 戻っても取り直しが走らへんかった。
    // せやから検出はやめて毎回走らせるで。戻る/進むキャッシュ
    // から復元されたときはこのスクリプトは再実行されへん
    // (pageshow だけが来る) から、その場合も取り直すで。
    // ビーコンが遅れたときのために数回まで取り直す (1回だけやと
    // 遅いビーコンに負ける)。変わってへんかったら何もせえへん
    // (チラつき無し)。通常表示は開いた時点で既読が進んどるから、
    // まず変わらへん。
    (() => {
      const current = document.querySelector('[data-total-unread]');
      if (!current) { return; }
      const delays = [800, 1500, 3000, 5000];
      let running = false;
      const check = (attempt) => {
        if (attempt === 0) {
          if (running) { return; }
          running = true;
        }
        window.setTimeout(() => {
          window.fetch(window.location.href, { credentials: 'same-origin', cache: 'no-store' }).then((resp) => resp.text()).then((html) => {
            const m = html.match(/data-total-unread="(\d+)"/);
            if (m && m[1] !== current.getAttribute('data-total-unread')) {
              window.location.reload();
              return;
            }
            if (attempt + 1 < delays.length) { check(attempt + 1); } else { running = false; }
          }).catch(() => { running = false; });
        }, delays[attempt]);
      };
      check(0);
      window.addEventListener('pageshow', (event) => {
        if (event.persisted) { check(0); }
      });
    })();
  </script>
</body>
</html>`))

// handleUnreadPage は未読だけのお気に入りリストを出すやつや
// (GET /unread)。全リストと同じで store のライブビューやし
// no-store で出すから、読んでから戻ってきたら残りが見える。
// ただし no-store だけでは足らへん: ツリー表示の既読は
// pagehide のビーコンで届く非同期報告やから、戻るボタンの
// 再取得がビーコンより先に処理されたら、取り直した合計が
// 古いままになる。その窓を塞ぐのが上の再確認スクリプトや
// (開くたびに合計を取り直して、変わっとったら reload。戻る/進む
// キャッシュからの復元時も取り直すし、ビーコンが遅れたときは
// 数回まで取り直す)。固まったページは出さへんで
func (s *Server) handleUnreadPage(w http.ResponseWriter, r *http.Request) {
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
		log.Printf("未読画面: スレ一覧取れんかったわ: %v", err)
		return
	}

	unread := make([]store.ThreadRecord, 0, len(threads))
	for _, thread := range threads {
		if thread.Unread() > 0 {
			unread = append(unread, thread)
		}
	}
	sortThreadsForDisplay(unread)
	total := totalUnread(unread)

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := unreadPageTmpl.Execute(w, unreadPageData{
		Username:     username,
		ThreadGroups: groupThreadsForDisplay(unread),
		ThreadCount:  len(unread),
		TotalUnread:  total,
		TabBar:       tabBarHTML(tabUnread, total),
		FontStyle:    s.fontStyle(r.Context()),
		Theme:        s.themeName(r.Context()),
	}); err != nil {
		log.Printf("未読画面描けんかったわ: %v", err)
	}
}
