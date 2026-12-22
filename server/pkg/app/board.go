package app

import (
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
	FontStyle template.HTML
	Theme     string
	CSRFToken string
}

var boardPageTmpl = template.Must(template.New("board-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Board}} 板のスレ一覧やで</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; --accent-strong: #115e59; }
    * { box-sizing: border-box; }
    body { margin: 0; padding-bottom: 88px; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    /* h1・.notice・nav.links・.badge のページ規則は削除した
       （§2.6.2）：ベース（theme.go）が同じ項目を決めており、
       ページ側は負けていた／重なっていたためや。table は
       角・背景を削除し、罫だけ残す。button.add は角・padding・
       サイズ・背景・文字色を削除し、ベースの B 規則に移した
       （hover の背景もベースの B hover が決める）。
       .notice の font-size（0.92rem）は統一性レビュー F16 で
       削除した：メッセージの文字サイズは全ページ本文サイズに
       統一する（viewer.go・newthread.go・posting.go・users.go の
       同規則も同時に外した）。 */
    .meta { color: var(--muted); font-size: 0.85rem; }
    .board-filter { display: flex; gap: 8px; align-items: center; margin: 10px 0 8px; }
    .board-filter input[type="search"] { flex: 1; min-width: 0; font: inherit; padding: 8px 10px; border: 1px solid var(--line); background: var(--input-bg); color: var(--ink); }
    .board-filter button { border: 1px solid var(--line); padding: 8px 10px; font: inherit; background: var(--input-bg); color: var(--ink); font-weight: 700; cursor: pointer; white-space: nowrap; }
    .board-filter button[hidden] { display: none; }
    .sort-bar { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin: 8px 0 12px; }
    .sort-bar .sort-label { color: var(--muted); font-size: 0.9rem; }
    .sort-bar button { font: inherit; }
    table { width: 100%; border-collapse: collapse; border: 1px solid var(--line); overflow: hidden; }
    th, td { padding: 9px 12px; text-align: left; border-bottom: 1px solid var(--line); vertical-align: top; font-size: 0.92rem; }
    th { color: var(--muted); font-size: 0.8rem; background: rgba(255,250,244,0.9); }
    tr:last-child td { border-bottom: 0; }
    td.num, th.num { text-align: right; font-feature-settings: "tnum" 1; white-space: nowrap; }
    form.add { margin: 0; }
    button.add { border: 0; font: inherit; font-weight: 700; cursor: pointer; white-space: nowrap; }
    .thread-title a { color: var(--accent-strong); font-weight: 700; }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/">← お気に入り一覧やで</a>{{if .NewThreadURL}}<a href="/threads/new?board={{urlquery .NewThreadURL}}">新規スレを立てるで</a>{{end}}</nav>
    <h1>{{.Board}} 板のスレ一覧やで</h1>
    <div class="meta" id="board-meta" data-total="{{len .Threads}}" data-user="{{.Username}}">{{.Host}} ／ <span id="board-count">{{len .Threads}} スレやで</span><span id="board-order">（subject.txt の順や）</span></div>
    {{if .Message}}<p class="notice" id="board-message">{{.Message}}</p>{{end}}
    {{if .Error}}<p class="notice notice-state">{{.Error}}</p>{{end}}
    {{if .Threads}}
    <div class="board-filter">
      <input type="search" id="board-filter-input" placeholder="スレタイ絞り込みやで" aria-label="スレタイ絞り込み">
      <button type="button" id="board-filter-clear" hidden>クリア</button>
    </div>
    <div class="sort-bar" id="board-sort-bar" role="group" aria-label="並べ替え">
      <span class="sort-label">並べ替え:</span>
      <button type="button" data-sort-key="default" class="active">subject.txt 順</button>
      <button type="button" data-sort-key="momentum">勢い</button>
      <button type="button" data-sort-key="count">レス数</button>
      <button type="button" data-sort-key="created">スレ立て</button>
    </div>
    {{end}}
    <table>
      <thead>
        <tr><th>スレ</th><th class="num">レス数</th><th class="num">勢い</th><th>スレ立て</th><th></th></tr>
      </thead>
      <tbody id="board-tbody">
        {{range $i, $t := .Threads}}
        <tr data-order="{{$i}}" data-title="{{$t.Title}}" data-count="{{$t.Count}}" data-momentum="{{$t.MomentumVal}}" data-created="{{$t.CreatedUnix}}">
          <td class="thread-title">{{if $t.Registered}}<a href="/thread?url={{urlquery $t.URL}}">{{$t.Title}}</a>{{else}}{{$t.Title}}{{end}}</td>
          <td class="num">{{$t.Count}}</td>
          <td class="num">{{if $t.Momentum}}{{$t.Momentum}}/日{{end}}</td>
          <td>{{$t.Created}}</td>
          <td>{{if $t.Registered}}<span class="badge">登録済みやで</span>{{else}}<form class="add" method="post" action="/threads/add">
            <input type="hidden" name="csrf" value="{{$.CSRFToken}}">
            <input type="hidden" name="url" value="{{$t.URL}}">
            <input type="hidden" name="title" value="{{$t.Title}}">
            <input type="hidden" name="count" value="{{$t.Count}}">
            <input type="hidden" name="from" value="{{$.From}}">
            <input type="hidden" name="boardurl" value="{{$.BoardURL}}">
            <button class="add" type="submit">追加するで</button>
          </form>{{end}}</td>
        </tr>
        {{end}}
      </tbody>
    </table>
` + forkCreditHTML() + `
  </main>
  {{.TabBar}}
  <script>
    // 一時的なお知らせ（板ページの成功メッセージ）は 8秒たったら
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
      dismiss(document.getElementById('board-message'));
    })();
  </script>
  <script>
    // 板ページのスレタイ絞り込み・並べ替えや。行は DOM から消さず
    // display:none で隠すから、追加フォームはそのまま残るで。
    // 状態は sessionStorage にタブ単位・全板共通で保持する（お気に入り一覧の
    // ソートと同じ方式や）。
    (() => {
      const meta = document.getElementById('board-meta');
      const countEl = document.getElementById('board-count');
      const orderEl = document.getElementById('board-order');
      const filterInput = document.getElementById('board-filter-input');
      const filterClear = document.getElementById('board-filter-clear');
      const sortBar = document.getElementById('board-sort-bar');
      const tbody = document.getElementById('board-tbody');
      if (!meta || !countEl || !orderEl || !filterInput || !filterClear || !sortBar || !tbody) { return; }

      const total = parseInt(meta.dataset.total || '0', 10) || 0;
      const currentUser = meta.dataset.user || '';
      const storageKey = 'nanjsync-board-sort-v1:board';
      const knownKeys = ['default', 'momentum', 'count', 'created'];
      const orderLabels = {
        default: 'subject.txt',
        momentum: '勢い',
        count: 'レス数',
        created: 'スレ立て日時',
      };
      const state = { key: 'default', direction: 'desc', query: '' };
      const rows = Array.from(tbody.querySelectorAll('tr'));

      const saveState = () => {
        try {
          window.sessionStorage.setItem(storageKey, JSON.stringify({
            key: state.key,
            direction: state.direction,
            query: state.query,
            user: currentUser,
          }));
        } catch (e) { /* sessionStorage が使えへんときは保持せえへんだけや */ }
      };

      const loadState = () => {
        try {
          const raw = window.sessionStorage.getItem(storageKey);
          if (!raw) { return null; }
          const parsed = JSON.parse(raw);
          if (!parsed || typeof parsed !== 'object') { return null; }
          if (parsed.user !== currentUser) { return null; }
          if (knownKeys.indexOf(parsed.key) === -1) { return null; }
          if (parsed.direction !== 'asc' && parsed.direction !== 'desc') { return null; }
          if (typeof parsed.query !== 'string') { return null; }
          return parsed;
        } catch (e) {
          return null;
        }
      };

      const rowOrder = (tr) => {
        const n = parseInt(tr.dataset.order || '0', 10);
        return Number.isNaN(n) ? 0 : n;
      };

      const numericValue = (tr, key) => {
        const raw = tr.dataset[key];
        if (raw === undefined || raw === '') { return { valid: false, value: 0 }; }
        const n = Number(raw);
        if (Number.isNaN(n)) { return { valid: false, value: 0 }; }
        return { valid: true, value: n };
      };

      const updateSortUI = () => {
        sortBar.querySelectorAll('button[data-sort-key]').forEach((btn) => {
          btn.classList.remove('active');
          const base = btn.dataset.baseLabel || btn.textContent.replace(/ [↑↓]$/, '');
          btn.dataset.baseLabel = base;
          btn.textContent = base;
        });
        const activeBtn = sortBar.querySelector('button[data-sort-key="' + state.key + '"]');
        const arrow = state.direction === 'asc' ? '↑' : '↓';
        if (activeBtn) {
          const base = activeBtn.dataset.baseLabel || activeBtn.textContent.replace(/ [↑↓]$/, '');
          activeBtn.dataset.baseLabel = base;
          activeBtn.textContent = state.key === 'default' ? base : (base + ' ' + arrow);
          activeBtn.classList.add('active');
        }
        if (state.key === 'default') {
          orderEl.textContent = '（subject.txt の順や）';
        } else {
          orderEl.textContent = '（' + orderLabels[state.key] + 'の順や ' + arrow + '）';
        }
      };

      const applySort = () => {
        const sorted = rows.slice().sort((a, b) => {
          if (state.key === 'default') {
            return rowOrder(a) - rowOrder(b);
          }
          const va = numericValue(a, state.key);
          const vb = numericValue(b, state.key);
          if (!va.valid && !vb.valid) { return rowOrder(a) - rowOrder(b); }
          if (!va.valid) { return 1; }
          if (!vb.valid) { return -1; }
          if (va.value === vb.value) { return rowOrder(a) - rowOrder(b); }
          return state.direction === 'asc' ? (va.value - vb.value) : (vb.value - va.value);
        });
        for (const tr of sorted) {
          tbody.appendChild(tr);
        }
        updateSortUI();
      };

      const applyFilter = () => {
        const q = state.query.toLowerCase();
        let visible = 0;
        for (const tr of rows) {
          const title = (tr.dataset.title || '').toLowerCase();
          const matched = q === '' || title.indexOf(q) !== -1;
          tr.style.display = matched ? '' : 'none';
          if (matched) { visible++; }
        }
        filterClear.hidden = state.query === '';
        if (state.query === '') {
          countEl.textContent = total + ' スレやで';
        } else {
          countEl.textContent = '全 ' + total + ' 件中 ' + visible + ' 件やで';
        }
      };

      sortBar.addEventListener('click', (event) => {
        const btn = event.target.closest('button[data-sort-key]');
        if (!btn) { return; }
        const key = btn.dataset.sortKey;
        if (knownKeys.indexOf(key) === -1) { return; }
        if (key === 'default') {
          state.key = 'default';
          state.direction = 'desc';
        } else if (state.key === key) {
          state.direction = state.direction === 'desc' ? 'asc' : 'desc';
        } else {
          state.key = key;
          state.direction = 'desc';
        }
        applySort();
        saveState();
      });

      const onFilterChange = () => {
        state.query = filterInput.value;
        applyFilter();
        saveState();
      };
      filterInput.addEventListener('input', (event) => {
        if (event.isComposing) { return; }
        onFilterChange();
      });
      filterInput.addEventListener('compositionend', onFilterChange);
      filterClear.addEventListener('click', () => {
        filterInput.value = '';
        onFilterChange();
        filterInput.focus();
      });
      window.addEventListener('beforeunload', saveState);

      const saved = loadState();
      if (saved) {
        state.key = saved.key;
        state.direction = saved.direction;
        state.query = saved.query;
        filterInput.value = state.query;
      }
      applySort();
      applyFilter();
    })();
  </script>
</body>
</html>`))

var boardErrorTmpl = template.Must(template.New("board-error").Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>板出せんかったわ</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    * { box-sizing: border-box; }
    body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif; background: #fbf6ee; color: #1d1a17; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 24px auto; }
    /* .warn の直書き色は削除した（§2.6.2 の注記）：この
       テンプレートは themeStyleHTML を含むため、ベースの
       .warn 規則が効く。ベースは padding を決めないため、
       padding だけ残す。戻るリンクは nav.links に統一（§2.4.4）。
       a の色は統一性レビュー F4 で直書きティールをやめて
       --accent-strong にした（実際に勝つのは nav.links a の
       ベース規則で、計算スタイルは変わらへん）。
       ホームリンクの文言は統一性レビュー F15 の定義
       （← は来た画面への帰還にだけ付ける）で ← なしにした：
       エラー画面は来た画面が特定できず、帰還やないためや。 */
    .warn { padding: 12px 16px; }
    a { color: var(--accent-strong); font-weight: 700; }
  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/">お気に入り一覧やで</a></nav>
    <div class="warn"><p><strong>{{.Message}}</strong></p></div>
  </main>
</body>
</html>`))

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

	username, ok := s.authenticate(w, r)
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
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := boardPageTmpl.Execute(w, boardPageData{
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
		FontStyle:    s.fontStyle(r.Context()),
		Theme:        s.themeName(r.Context()),
		CSRFToken:    csrfTokenFromContext(r),
	}); err != nil {
		log.Printf("板画面描けんかったわ: %v", err)
	}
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

	username, ok := s.authenticate(w, r)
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
			http.Redirect(w, r, "/board?from="+url.QueryEscape(from)+"&"+key+"="+url.QueryEscape(message), http.StatusSeeOther)
			return
		}
		if _, ok := dat.ParseBoardURL(boardURL); ok {
			// 板ページへはメニューブラウザから来た: 板トップ
			// URL でそこへ戻るで
			http.Redirect(w, r, "/board?boardurl="+url.QueryEscape(boardURL)+"&"+key+"="+url.QueryEscape(message), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/?"+key+"="+url.QueryEscape(message), http.StatusSeeOther)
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
	FontStyle template.HTML
	Theme     string
}

func (s *Server) renderBoardError(w http.ResponseWriter, r *http.Request, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := boardErrorTmpl.Execute(w, boardErrorData{Message: message, FontStyle: s.fontStyle(r.Context()), Theme: s.themeName(r.Context())}); err != nil {
		log.Printf("板エラー画面描けんかったわ: %v", err)
	}
}
