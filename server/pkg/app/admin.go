package app

import (
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

// stripMessageQueryJS は表示直後に URL クエリから message だけを取り除く
// 共通スクリプトや。他のクエリ（unread・from・boardurl・url・view・error 等）と
// ハッシュ（#resN）はそのまま残し、再読み込み時に一時メッセージが再表示されるのを防ぐで。
const stripMessageQueryJS = `(() => {
          if (!window.history || !window.history.replaceState) { return; }
          try {
            const u = new URL(window.location.href);
            if (!u.searchParams.has('message')) { return; }
            u.searchParams.delete('message');
            const qs = u.searchParams.toString();
            window.history.replaceState(window.history.state, '', u.pathname + (qs ? '?' + qs : '') + u.hash);
          } catch (e) {}
        })();`

type adminPageData struct {
	Username       string
	Threads        []store.ThreadRecord
	FolderGroups   []adminFolderGroup
	Folders        []string
	Message        string
	Client         store.ClientInfo
	SyncLogs       []store.SyncLog
	FreshAvailable bool
	Fresh          freshCheckStatus
	ShowArchived   bool
	UnreadOnly     bool
	TotalUnread    int64
	TabBar         template.HTML
	FontStyle      template.HTML
	Theme          string
	CSRFToken      string
}

var adminPageTmpl = template.Must(template.New("admin-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape, "boardlink": boardLink, "threadCard": renderThreadCard}).Parse(`<!DOCTYPE html>
<html lang="en" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{if .UnreadOnly}}なんJ Sync — 未読やで{{else}}なんJ Sync{{end}}</title>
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
      --danger: #b42318;
      --danger-bg: #fff1ef;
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
        radial-gradient(circle at bottom right, rgba(180, 35, 24, 0.14), transparent 22%),
        linear-gradient(160deg, #fbf6ee 0%, #f3e6d6 52%, #efe3d7 100%);
    }

    /* .shell・.hero・h1・.badge・.notice・.sub のページ規則は
       削除した（§2.6.2）：ベース（theme.go）が同じ項目を決めて
       おり、ページ側は負けていた／重なっていたためや。
       ユーザー表示は .user-line（ベース）を使う。 */
    .table-wrap {
      overflow-x: auto;
      border: 1px solid var(--line);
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
      white-space: nowrap;
    }

    /* 960px の media query（ヒーロー・h1・右ブロックの左寄せ
       反転）は削除した（§2.6.2）：ヒーローはベースで常に
       縦積み・左寄せになったためや。顔文字が割れないことは
       ベース .hero { display: block } で保たれる
       （branding_test 参照）。760px の media query の
       .shell は削除した（ベースが決める）。table の
       min-width: 560px は有効な規則（760px 以下で通常規則の
       min-width: 640px を上書きする）やから残す：消すと
       計算スタイルが変わる（実装セルフレビュー Minor 1 で
       計画書 §2.6.2 を訂正済み）。th, td の padding は
       ベースにないため残す。 */
    @media (max-width: 760px) {
      th, td {
        padding: 10px 12px;
      }

      table {
        min-width: 560px;
      }
    }
` + threadCardsCSS + tabBarCSS + `  </style>
  <script>` + threadCardsScript + `</script>
</head>
<body>
  <main class="shell">
    <section class="hero">
      <div>
        {{if .UnreadOnly}}
        <h1>未読やで</h1>
        <p class="sub">{{len .Threads}} スレ ／ 未読は合計 {{.TotalUnread}} 件やで</p>
        {{else}}
        <h1>なんJ Sync <span style="white-space: nowrap;">(´・ω・｀)</span></h1>
        <p class="sub">今の状態を見て、いらんもんはブラウザから消せるで</p>
        {{end}}
      </div>
      <div>
        <div class="user-line" id="list-user-badge" data-username="{{.Username}}">ユーザー: {{.Username}} / {{len .Threads}} 件やで</div>
        {{if .Client.LastSyncAt}}
        <div class="sub">
          前回の同期: <span class="sync-time">{{.Client.LastSyncAt}}</span><br>
          今日の同期: {{.Client.SyncCount}} 回やで
        </div>
        {{end}}
        <div style="margin-top: 10px;">
          <button class="edit-toggle" type="button" onclick="toggleEdit(this)">編集やで</button>
          <a href="/trash">ゴミ箱やん</a>
          {{if .FreshAvailable}}
          <form method="post" action="/threads/check-fresh" style="display: inline-block; margin: 0;">
            <input type="hidden" name="csrf" value="{{.CSRFToken}}">
            <input type="hidden" name="return_to" value="{{if .UnreadOnly}}/?unread=1{{else}}/{{end}}">
            <button class="save-button" type="submit" {{if .Fresh.Running}}disabled{{end}}>新着チェックやで</button>
          </form>
          {{end}}
          <form method="post" action="/threads/show-archived" style="display: inline-block; margin: 0 0 0 8px;">
            <input type="hidden" name="csrf" value="{{.CSRFToken}}">
            <input type="hidden" name="return_to" value="{{if .UnreadOnly}}/?unread=1{{else}}/{{end}}">
            <label style="font-size: 0.9rem; white-space: nowrap;"><input type="checkbox" name="show_archived" value="1" {{if .ShowArchived}}checked{{end}} onchange="this.form.submit()"> DAT落ちも表示する</label>
          </form>
        </div>
      </div>
    </section>
    {{if .Message}}<p class="notice" id="admin-message">{{.Message}}</p>{{end}}
    {{if .Fresh.Running}}
    <p class="notice notice-state">新着チェック中やで… <span id="fresh-progress">{{.Fresh.Checked}} / {{.Fresh.Total}}</span> 件見たで</p>
    <script>
      let freshPollFailures = 0;
      const freshPoll = setInterval(async () => {
        // 編集中はリロードせえへん（未読の取り直しとおんなじ配慮や）。
        // リロードを先送りするだけで、ポーリング自体は続けるで。
        const maybeReload = () => {
          if (document.body.classList.contains('edit-mode')) { return false; }
          clearInterval(freshPoll);
          location.reload();
          return true;
        };
        try {
          const res = await fetch('/threads/check-fresh/status', { cache: 'no-store' });
          if (!res.ok) { throw new Error('status ' + res.status); }
          freshPollFailures = 0;
          const st = await res.json();
          const el = document.getElementById('fresh-progress');
          if (el) { el.textContent = st.checked + ' / ' + st.total; }
          if (!st.running) {
            maybeReload();
          }
        } catch (e) {
          /* 短い不調の間はポーリングを続けるけど、失敗が ~20s
             続いたら諦めて、サーバーがおる状態へリロードする。
             永遠にポーリングし続けるのとはちゃうで */
          freshPollFailures++;
          if (freshPollFailures >= 10) {
            if (!maybeReload()) { freshPollFailures = 0; }
          }
        }
      }, 2000);
    </script>
    {{else if .Fresh.EverRan}}
    <p class="notice" id="fresh-result">新着チェック終わったで: 新着あったスレ {{.Fresh.WithNew}} 件（{{.Fresh.Total}} 件中 {{.Fresh.Checked}} 件見た{{if .Fresh.Failed}}、{{.Fresh.Failed}} 件は見れんかった{{if .Fresh.FailedDB}}（うち {{.Fresh.FailedDB}} 件は DB の問題やった）{{end}}{{end}}）</p>
    {{end}}
    <script>
      // 一時的なお知らせ（一覧のメッセージ・新着チェックの結果）は
      // 8秒たったらフェードして消えるで。スレ画面のメッセージとおんなじ扱いや。
      // URL の message クエリは表示直後に落として、再読み込み時の再表示を防ぐで。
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
        dismiss(document.getElementById('admin-message'));
        dismiss(document.getElementById('fresh-result'));
      })();
    </script>

    {{if .SyncLogs}}
    <h2 style="font-size: 1.2rem; margin-top: 0; margin-bottom: 12px;">最近の同期やで</h2>
    <section class="table-wrap" style="margin-bottom: 24px;">
      <table>
        <thead>
          <tr>
            <th>クライアント名</th>
            <th>バージョン</th>
            <th>OS</th>
            <th>同期 #</th>
            <th>時刻</th>
          </tr>
        </thead>
        <tbody>
          {{range .SyncLogs}}
          <tr>
            <td style="font-weight: bold;">{{.ClientName}}</td>
            <td>{{.ClientVersion}}</td>
            <td>{{.OS}}</td>
            <td class="metrics">{{.SyncNumber}}</td>
            <td class="sync-time">{{.CreatedAt}}</td>
          </tr>
          {{end}}
        </tbody>
      </table>
    </section>
    {{end}}

    <section>
      {{if .Threads}}
      <div class="sort-bar" role="group" aria-label="並べ替え">
        <span class="sort-label">並べ替え:</span>
        <button type="button" data-sort-key="default" onclick="sortThreadsByKey(this)" class="active">既定</button>
        <button type="button" data-sort-key="thread" onclick="sortThreadsByKey(this)">スレ</button>
        <button type="button" data-sort-key="dir" onclick="sortThreadsByKey(this)">★</button>
        <button type="button" data-sort-key="read" onclick="sortThreadsByKey(this)">既読</button>
        <button type="button" data-sort-key="now" onclick="sortThreadsByKey(this)">現在位置</button>
        <button type="button" data-sort-key="count" onclick="sortThreadsByKey(this)">レス数</button>
        <button type="button" data-sort-key="unread" onclick="sortThreadsByKey(this)">未読</button>
        <button type="button" data-sort-key="updated_at" onclick="sortThreadsByKey(this)">更新</button>
      </div>
      <div class="thread-list" id="threads-list">
        {{range .FolderGroups}}
        <div class="folder-group-header"><span class="folder-name">📁 {{if .Folder}}{{.Folder}}{{else}}未分類{{end}} ({{.Count}}件)</span>{{if .Folder}}<form class="folder-delete-form" method="post" action="/threads/folder/delete" onsubmit="return confirm('このフォルダを消しますか？中のスレは未分類に戻ります。')"><input type="hidden" name="csrf" value="{{$.CSRFToken}}"><input type="hidden" name="return_to" value="{{if $.UnreadOnly}}/?unread=1{{else}}/{{end}}"><input type="hidden" name="folder" value="{{.Folder}}"><button class="folder-delete-button" type="submit">フォルダを消すで</button></form>{{end}}</div>
        {{range .DirGroups}}
        <div class="dir-group-header">{{.Dir}}</div>
        {{range .Threads}}{{threadCard . $.CSRFToken $.Folders $.UnreadOnly}}{{end}}
        {{end}}
        {{end}}
      </div>
      {{else}}
      <div class="empty">{{if .UnreadOnly}}未読のスレあらへんわ{{else}}まだスレあらへんわ{{end}}</div>
      {{end}}
    </section>
` + forkCreditHTML() + `
  </main>
  {{.TabBar}}
  {{if not .Fresh.Running}}
  <script>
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
              if (!document.body.classList.contains('edit-mode')) {
                window.location.reload();
                return;
              }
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
  {{end}}
</body>
</html>`))

// dirStarRank は Dir 文字列に符号化された ChMate のお気に入り
// ランクを返すやつや。ChMate はお気に入りを純粋に星ランクで
// 整理する — ラベルの形は /0/☆, /1/★, /2/★★, /3/★★★, /4/★★★★,
// /5/★★★★★ や — せやから ☆ はランク 0、★ はランク 1 で、
// ★ が増えるごとに1つ上がる。ok は純粋な星ランクやない文字列
// では false や; 実データはそんなもんを作らへん (store は空の
// dir を ★ に正規化する) けど、現れても順序は全順序で決定的
// なままやで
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
			// ランク 0 のマーカーや; 星には数えへんで
		default:
			return 0, false
		}
	}
	return rank, true
}

// compareThreadDirs は Dir 値を星ランクの昇順に並べるやつや:
// ☆ < ★ < ★★ < ★★★ < ★★★★ < ★★★★★ や。純粋な星ランクやない
// 値は全ランクグループの後ろにソートされて、その中では文字列
// として並ぶで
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

// compareThreadsForDisplay はお気に入りリストの正規の順序や。
// アプリの全 (フィルタなし) リストと照らして確認した ChMate の
// お気に入り順序や: 星ランク (Dir) グループ、次に文字列としての
// スレタイトル、URL が最後のタイブレークで順序は全順序になる。
// 未読状態、板、更新時刻は一切関係あらへん — 1つの板のスレが
// 集まって見えるのは、タイトルがプレフィックスを共有しとる
// からだけやで
func compareThreadsForDisplay(a, b store.ThreadRecord) int {
	if c := compareThreadDirs(a.Dir, b.Dir); c != 0 {
		return c
	}
	if a.Title != b.Title {
		return strings.Compare(a.Title, b.Title)
	}
	return strings.Compare(a.URL, b.URL)
}

// sortThreadsForDisplay は管理リストを正規の表示順にソート
// するやつや。ListThreads やなくわざとここに住んどる: store の
// 順序 (updated_at DESC、次に URL) は新着チェックと共有で、
// あっちは表示順を適用してほしくないんや。viewer の前/次の
// 未読ナビもこの同じ順序を歩くで (findUnreadNeighbors を見てや)
func sortThreadsForDisplay(threads []store.ThreadRecord) {
	sort.SliceStable(threads, func(i, j int) bool {
		return compareThreadsForDisplay(threads[i], threads[j]) < 0
	})
}

// adminThreadGroup はお気に入りリストの Dir グループ1つや:
// グループヘッダ行 (Dir) と表示順のスレどもやで
type adminThreadGroup struct {
	Dir     string
	Threads []store.ThreadRecord
}

// groupThreadsForDisplay は表示順にソートされたリストを Dir
// グループへ順番に割るやつや。リストページのグループヘッダ行
// 用や。新しいグループは Dir が変わるたびに始まるで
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

// adminFolderGroup はお気に入りリストのフォルダ1つや
// (WishList 24): フォルダ名 (空文字は未分類)、件数、
// その中の Dir グループどもやで
type adminFolderGroup struct {
	Folder    string
	Count     int
	DirGroups []adminThreadGroup
}

// compareFolderNames はフォルダ名の順序や: 名前順で、
// 空文字 (未分類) は一番後ろや。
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

// groupThreadsByFolder はお気に入りリストをフォルダ分けする
// やつや。フォルダ順 (未分類は一番下)、その中は正規の表示順
// (Dir、タイトル、URL) や。viewer の前/次ナビが使う
// sortThreadsForDisplay は触らへん: あっちはフォルダを
// 知らへん順序のままや。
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

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	threads, err := s.store.ListThreads(r.Context(), username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("スレ一覧取れんかったわ: %v", err)
		return
	}

	// DAT落ちの表示設定や (既定は表示する)。OFF のときは DAT落ち
	// 扱いのスレだけ一覧から隠すで — 過去ログ倉庫 (oyster) から
	// 取れた印が付いとるスレと、件数が 1000 に届いとるスレや。
	// 未読数やタブのバッジは隠しても今まで通り数えるから、
	// TabBar は絞る前の threads で作る。開いたこともチェック
	// したこともないスレは Archived が立っとらんし件数も 1000
	// 未満やから表示される。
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

	// 未読だけの表示や (?unread=1)。DAT落ちフィルタのあとに
	// 未読フィルタを掛けるで — 未読が0のスレは合計に寄与せえへん
	// から、絞ったあとの合計も絞る前と同じ値になる。タブバーの
	// バッジはお気に入り全体の数やから、絞る前の threads で
	// 数えるで。小見出しの合計はちゃう：未読表示のときだけ表示分で
	// 数え直す — DAT落ちを隠す設定のとき、隠れたスレの未読まで
	// 合計に入っとると並んどるスレの合計と食い違うからな。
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

	// リストは store のライブビューや — 未読数はスレが読まれる
	// につれて動く (ツリー表示の表示済みレス報告経由も含む)。
	// no-store でページを戻る/進むキャッシュの外に置くから、
	// 戻るボタンでここへ戻ったら再リクエストが走って、読み手が
	// 去ったときの固まったページやなく今の数字が出る。スレ
	// 画面はわざと bfcache 復元を保っとる: あっちの追跡
	// スクリプトは復元された状態から再開するんや
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tab := tabThreads
	if unreadOnly {
		tab = tabUnread
	}
	if err := adminPageTmpl.Execute(w, adminPageData{
		Username:       username,
		Threads:        visibleThreads,
		FolderGroups:   groupThreadsByFolder(visibleThreads),
		Folders:        folders,
		Message:        r.URL.Query().Get("message"),
		Client:         clientInfo,
		SyncLogs:       syncLogs,
		FreshAvailable: s.dat != nil,
		Fresh:          s.freshStatusSnapshot(username),
		ShowArchived:   showArchived,
		UnreadOnly:     unreadOnly,
		TotalUnread:    displayTotalUnread,
		TabBar:         tabBarHTML(tab, totalUnread(threads)),
		FontStyle:      s.fontStyle(r.Context()),
		Theme:          s.themeName(r.Context()),
		CSRFToken:      csrfTokenFromContext(r),
	}); err != nil {
		log.Printf("管理画面描けんかったわ: %v", err)
	}
}

// handleShowArchived はスレ一覧の DAT落ち表示チェックボックスの
// 保存先や。チェックが外れとったら show_archived は送られて
// こへんから、無い = OFF や。保存したら一覧へ戻るで。
// redirectTarget はフォーム送信のあとの行き先を決めるやつや。
// return_to が "/" か "/?unread=1" のときだけそのまま使い、
// それ以外（外部URLや "//evil" など）は "/" に落とすで。
// メッセージ付きのリダイレクト用に、行き先にクエリがあるときは
// "&message="、無いときは "?message=" で付けるで。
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
	username, ok := s.authenticate(w, r)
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

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		// 設定画面 (設定やんタブの行き先) が設定フォームの
		// 住む唯一の場所や
		s.handleSettingsPage(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	enabled := r.FormValue("deletion_sync_enabled") == "1"
	if err := s.store.SetDeletionSyncEnabled(r.Context(), username, enabled); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("削除同期の設定保存できんかったわ: %v", err)
		return
	}

	defaultTree := r.FormValue("default_view") == "tree"
	if err := s.store.SetDefaultViewTree(r.Context(), username, defaultTree); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("既定の表示の設定保存できんかったわ: %v", err)
		return
	}

	// フォントサイズ欄は 5% 刻みのスライダーや (50〜100%、step 5);
	// 欄が無い場合 (それより前のフォーム) は保存値をそのままにして、
	// パースできん値も同じや — store は渡されたどんな数字も対応
	// 範囲にクランプするで
	fontPercent, err := s.store.FontSizePercent(r.Context(), username)
	if err != nil {
		log.Printf("フォントサイズ設定取れんかったわ: %v", err)
		fontPercent = store.FontSizeDefaultPercent
	}
	if raw := strings.TrimSpace(r.FormValue("font_size")); raw != "" {
		if parsed, perr := strconv.Atoi(raw); perr == nil {
			if err := s.store.SetFontSizePercent(r.Context(), username, parsed); err != nil {
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				log.Printf("フォントサイズ設定保存できんかったわ: %v", err)
				return
			}
			fontPercent = store.ClampFontSizePercent(parsed)
		}
	}

	// テーマ欄は light/dark/auto/hai の select や; 欄が無い場合
	// (それより前のフォーム) は保存値をそのままにして、
	// 知らん値も store が light へ正規化するで。灰は手動だけ、
	// 自動はライト/ダークだけや
	theme, err := s.store.Theme(r.Context(), username)
	if err != nil {
		log.Printf("テーマ設定取れんかったわ: %v", err)
		theme = store.ThemeDefault
	}
	if raw := strings.TrimSpace(r.FormValue("theme")); raw != "" {
		if err := s.store.SetTheme(r.Context(), username, raw); err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			log.Printf("テーマ設定保存できんかったわ: %v", err)
			return
		}
		theme = store.NormalizeTheme(raw)
	}

	// 画像サムネイルとモザイクのチェックボックスや
	// (WishList 13)。削除同期と同じで、欄が無い = OFF やで
	// (チェックボックスは外すと送られてこへんからな)。
	thumbEnabled := r.FormValue("thumb_enabled") == "1"
	if err := s.store.SetThumbEnabled(r.Context(), username, thumbEnabled); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("サムネイルの設定保存できんかったわ: %v", err)
		return
	}
	thumbMosaic := r.FormValue("thumb_mosaic") == "1"
	if err := s.store.SetThumbMosaic(r.Context(), username, thumbMosaic); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("モザイクの設定保存できんかったわ: %v", err)
		return
	}

	// スレを開いたときの新着チェックのチェックボックスや。
	// 欄が無い = OFF やで (チェックボックスは外すと送られてこへんからな)。
	checkFreshOnOpen := r.FormValue("check_fresh_on_open") == "1"
	if err := s.store.SetCheckFreshOnOpen(r.Context(), username, checkFreshOnOpen); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("開いたときの新着チェックの設定保存できんかったわ: %v", err)
		return
	}

	// 連鎖あぼーんのチェックボックスや (WishList 22)。
	// 欄が無い = OFF やで (チェックボックスは外すと送られてこへんからな)。
	ngChainAboon := r.FormValue("ng_chain_aboon") == "1"
	if err := s.store.SetNGChainAboon(r.Context(), username, ngChainAboon); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("連鎖あぼーんの設定保存できんかったわ: %v", err)
		return
	}

	deletionState := "OFF"
	if enabled {
		deletionState = "ON"
	}
	thumbState := "OFF"
	if thumbEnabled {
		thumbState = "ON"
	}
	mosaicState := "OFF"
	if thumbMosaic {
		mosaicState = "ON"
	}
	viewName := "通常表示やで"
	if defaultTree {
		viewName = "ツリー表示やで"
	}
	// bbsmenu URL は入力された通りに保存される (各スロットは
	// trim して、スロット順に改行で連結); フェッチャは使う
	// たびにエントリを検証して、使えるもんが残っとらんかったら
	// 既定メニューにフォールバックするから、保存が板の引っ越し
	// 解決を壊すことは絶対あらへん。
	// スロット値は1行に収めなあかん: 保存リストは改行連結や
	// から、1欄の中に改行が紛れ込んだら余分なメニューとして
	// 表面化して、後の全スロットの初期表示がずれる — CR/LF は
	// trim の前に剥がすで。
	// リストより前のフォーム (WishList 04 の単一 bbsmenu_url
	// 欄を送るやつ) はスロット1として読むから、古いページの
	// 保存が黙ってリストを消すことはあらへんで
	cleanSlot := func(value string) string {
		value = strings.ReplaceAll(value, "\r", "")
		value = strings.ReplaceAll(value, "\n", "")
		return strings.TrimSpace(value)
	}
	slots := make([]string, 0, dat.MaxMenuURLs)
	for i := 0; i < dat.MaxMenuURLs; i++ {
		slots = append(slots, cleanSlot(r.FormValue(bbsMenuSlotName(i))))
	}
	if slots[0] == "" {
		if legacy := cleanSlot(r.FormValue("bbsmenu_url")); legacy != "" {
			slots[0] = legacy
		}
	}
	if err := s.store.SetBBSMenuURLs(r.Context(), username, strings.Join(slots, "\n")); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("bbsmenu URL の設定保存できんかったわ: %v", err)
		return
	}

	message := "保存したで: 削除同期は " + deletionState + "、既定の表示は " + viewName +
		"、フォントサイズは " + strconv.Itoa(fontPercent) + "%" +
		"、テーマは " + themeLabel(theme) +
		"、サムネイルは " + thumbState + "、モザイクは " + mosaicState + " やで"
	// 設定画面のフォームは return=settings を持っとるから保存は
	// その画面に戻る; それの無い post は元のリストへの
	// リダイレクトのままやで
	target := "/?message=" + url.QueryEscape(message)
	if r.FormValue("return") == "settings" {
		target = "/settings?message=" + url.QueryEscape(message)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) handleRestoreThread(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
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

	restored, err := s.store.RestoreThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("スレ戻せんかったわ: %v", err)
		return
	}

	// 成功文言は E として ?message=、失敗文言は D として
	// ?error= でゴミ箱へ返す（§2.3）。
	if restored {
		http.Redirect(w, r, "/trash?message="+url.QueryEscape("戻したで。次の同期で端末にも戻るで"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/trash?error="+url.QueryEscape("戻せんかったわ"), http.StatusSeeOther)
}

func (s *Server) handlePurgeThread(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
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

	purged, err := s.store.PurgeTrashedThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("スレ完全削除できんかったわ: %v", err)
		return
	}

	// 成功文言は E として ?message=、失敗文言は D として
	// ?error= でゴミ箱へ返す（§2.3）。
	if purged {
		http.Redirect(w, r, "/trash?message="+url.QueryEscape("完全に消したで。もう戻らへんで"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/trash?error="+url.QueryEscape("ゴミ箱にあらへんかったわ"), http.StatusSeeOther)
}

func (s *Server) handleDeleteThread(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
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

	w.Header().Set("Content-Type", "application/json")
	if result.Deleted {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "message": "消したで"})
	} else {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": "そのスレあらへんわ"})
	}
}

func (s *Server) handleUpdateThread(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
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

	parseInt := func(key string) (int64, error) {
		v := strings.TrimSpace(r.FormValue(key))
		if v == "" {
			return 0, nil
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid %s", key)
		}
		return n, nil
	}

	writeBadRequest := func(msg string) {
		if r.Header.Get("Accept") == "application/json" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": msg})
			return
		}
		http.Error(w, msg, http.StatusBadRequest)
	}

	read, err := parseInt("read")
	if err != nil {
		writeBadRequest("read の値が変やで（0 以上の数字を入れてや）")
		return
	}
	now, err := parseInt("now")
	if err != nil {
		writeBadRequest("now の値が変やで（0 以上の数字を入れてや）")
		return
	}
	count, err := parseInt("count")
	if err != nil {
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
		w.Header().Set("Content-Type", "application/json")
		if found {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "message": "更新したで"})
		} else {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": "そのスレあらへんわ"})
		}
		return
	}

	message := "そのスレあらへんわ"
	if found {
		message = "更新したで"
	}
	http.Redirect(w, r, "/?message="+url.QueryEscape(message), http.StatusSeeOther)
}
