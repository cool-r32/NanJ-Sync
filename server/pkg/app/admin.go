package app

import (
	"encoding/json"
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

type adminPageData struct {
	Username       string
	Threads        []store.ThreadRecord
	ThreadGroups   []adminThreadGroup
	Message        string
	Client         store.ClientInfo
	SyncLogs       []store.SyncLog
	FreshAvailable bool
	Fresh          freshCheckStatus
	TabBar         template.HTML
	FontStyle      template.HTML
	Theme          string
	CSRFToken      string
}

var adminPageTmpl = template.Must(template.New("admin-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape, "boardlink": boardLink}).Parse(`<!DOCTYPE html>
<html lang="en" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>なんJ Sync</title>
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
      font-family: "Bahnschrift", "Yu Gothic UI", "Segoe UI Variable Text", sans-serif;
      color: var(--ink);
      background:
        radial-gradient(circle at top left, rgba(15, 118, 110, 0.18), transparent 26%),
        radial-gradient(circle at bottom right, rgba(180, 35, 24, 0.14), transparent 22%),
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
      backdrop-filter: blur(18px);
    }

    .hero {
      display: flex;
      justify-content: space-between;
      gap: 16px;
      align-items: end;
      margin-bottom: 20px;
    }

    h1 {
      margin: 0;
      font-size: clamp(2rem, 4vw, 3.5rem);
      line-height: 0.95;
      letter-spacing: -0.05em;
    }

    .sub {
      margin: 10px 0 0;
      color: var(--muted);
      font-size: 0.98rem;
    }

    .badge {
      padding: 10px 14px;
      border-radius: 999px;
      background: rgba(15, 118, 110, 0.1);
      color: var(--accent-strong);
      font-weight: 700;
      white-space: nowrap;
    }

    .notice {
      margin: 0 0 20px;
      padding: 14px 16px;
      border-left: 4px solid var(--accent);
      border-radius: 14px;
      background: rgba(15, 118, 110, 0.08);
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
      /* 見出しが1文字ずつ縦に折れるのを防ぐ（フォルダ列が潰れた時） */
      white-space: nowrap;
    }

    th.sortable {
      cursor: pointer;
      user-select: none;
    }

    th.sortable:hover {
      color: var(--accent-strong);
    }

    th.sortable.active {
      color: var(--accent-strong);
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

    tr.has-unread td {
      background: rgba(15, 118, 110, 0.05);
    }

    tr.has-unread .title a {
      color: var(--accent-strong);
    }

    tr:not(.has-unread) .title {
      color: var(--muted);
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

    .delete-form {
      margin: 0;
    }

    .delete-button {
      border: 0;
      border-radius: 999px;
      padding: 10px 14px;
      background: var(--danger-bg);
      color: var(--danger);
      font: inherit;
      font-weight: 700;
      cursor: pointer;
    }

    .delete-button:hover {
      background: #ffe3de;
    }

    .save-button {
      border: 0;
      border-radius: 999px;
      padding: 10px 14px;
      background: rgba(15, 118, 110, 0.12);
      color: var(--accent-strong);
      font: inherit;
      font-weight: 700;
      cursor: pointer;
      display: none;
    }

    .save-button:hover {
      background: rgba(15, 118, 110, 0.22);
    }

    .edit-toggle {
      border: 1px solid var(--line);
      border-radius: 999px;
      padding: 8px 18px;
      background: rgba(255,255,255,0.7);
      color: var(--ink);
      font: inherit;
      font-weight: 600;
      cursor: pointer;
    }

    .edit-toggle.active {
      background: var(--accent);
      color: #fff;
      border-color: var(--accent);
    }

    .edit-input {
      display: none;
      width: 72px;
      padding: 4px 8px;
      border: 1px solid var(--line);
      border-radius: 8px;
      font: inherit;
      font-feature-settings: "tnum" 1;
      background: #fff;
      color: var(--ink);
    }

    body.edit-mode .edit-input {
      display: inline-block;
    }

    body.edit-mode .edit-val {
      display: none;
    }

    body.edit-mode .save-button {
      display: inline-block;
    }

    body.edit-mode .delete-button {
      display: none;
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

      .hero {
        flex-direction: column;
        align-items: flex-start;
      }

      /* 狭い画面では見出しを小さくし、右側ブロック（バッジ・同期情報・
         ボタン）も左寄せにして、右寄せのまま縦積みになる違和感をなくす */
      h1 {
        font-size: 1.65rem;
      }

      .hero > div:last-child {
        text-align: left !important;
      }

      th, td {
        padding: 10px 12px;
      }

      table {
        min-width: 560px;
      }
    }
` + tabBarCSS + `  </style>
  <script>
    let threadSort = { key: 'default', direction: 'desc' };

    function formatFullDateTime(date) {
      return new Intl.DateTimeFormat(undefined, {
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
      }).format(date);
    }

    function formatShortDateTime(date) {
      return new Intl.DateTimeFormat(undefined, {
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
      }).format(date);
    }

    function getThreadSortValue(row, key) {
      const cell = row.querySelector('[data-sort-key="' + key + '"]');
      if (!cell) {
        return '';
      }
      const raw = (cell.dataset.sortValue || cell.textContent || '').trim();
      if (key === 'read' || key === 'now' || key === 'count' || key === 'unread') {
        const n = Number(raw);
        return Number.isNaN(n) ? 0 : n;
      }
      if (key === 'updated_at') {
        const t = Date.parse(raw);
        return Number.isNaN(t) ? 0 : t;
      }
      return raw.toLowerCase();
    }

    function threadRowURL(row) {
      return (row.querySelector('td[data-sort-key="thread"]')?.dataset.url || '').trim();
    }

    function threadRowDir(row) {
      return (row.querySelector('td[data-sort-key="dir"]')?.textContent || '');
    }

    function threadRowTitle(row) {
      return (row.querySelector('td[data-sort-key="thread"] .title')?.textContent || '');
    }

    // Dir 文字列に符号化された ChMate の星ランクや (サーバー側の
    // dirStarRank): ☆ はランク 0、★ はランク 1、★★★★★ の
    // ランク 5 までや。純粋な星ランクやない文字列は null やで
    function dirStarRank(dir) {
      const trimmed = (dir || '').trim();
      if (trimmed === '') {
        return null;
      }
      let rank = 0;
      for (const ch of trimmed) {
        if (ch === '★') {
          rank++;
        } else if (ch !== '☆') {
          return null;
        }
      }
      return rank;
    }

    // Unicode コードポイントでの文字列比較や。サーバーの UTF-8
    // 文字列のバイト単位比較に合わせとる。素の < は UTF-16
    // コード単位で比較するから、astral な文字 (サロゲートペア、
    // 最初の単位は U+D800–U+DBFF) が、サーバーが後ろに置く
    // U+E000–U+FFFF の BMP 文字より前に来てしまう — そうなると
    // それらの範囲が混ざったタイトルでミラーがサーバーの順序
    // からずれるんや
    function compareCodePoints(a, b) {
      const ai = Array.from(a);
      const bi = Array.from(b);
      const n = Math.min(ai.length, bi.length);
      for (let i = 0; i < n; i++) {
        const ac = ai[i].codePointAt(0);
        const bc = bi[i].codePointAt(0);
        if (ac !== bc) {
          return ac < bc ? -1 : 1;
        }
      }
      if (ai.length === bi.length) {
        return 0;
      }
      return ai.length < bi.length ? -1 : 1;
    }

    function compareThreadDirs(a, b) {
      const ra = dirStarRank(a);
      const rb = dirStarRank(b);
      if (ra !== null && rb !== null) {
        if (ra !== rb) {
          return ra - rb;
        }
      } else if (ra !== null) {
        return -1;
      } else if (rb !== null) {
        return 1;
      }
      return compareCodePoints(a, b);
    }

    // サーバーの正規リスト順序をミラーしたやつや。ページ内の
    // 再ソート (初回パスと、インライン編集の後) が、新鮮な
    // ページ読み込みが各行を置く場所にちょうど着くようにや。
    // その順序 (サーバー側の compareThreadsForDisplay) は
    // ChMate のお気に入り順序で、アプリの全リストと照らして
    // 確認済みや: 星ランク (Dir) グループ、次にスレタイトル、
    // URL が最後のタイブレークや。未読状態と板は一切関係
    // あらへん — 1つの板のスレが集まって見えるのは、タイトルが
    // プレフィックスを共有しとるからだけや。代わりに読み込み
    // 時に単一列でソートしたら、グループ化が黙って潰れて
    // しまうで
    function compareDefaultThreadRows(a, b) {
      const dirCmp = compareThreadDirs(threadRowDir(a), threadRowDir(b));
      if (dirCmp !== 0) {
        return dirCmp;
      }
      const aTitle = threadRowTitle(a);
      const bTitle = threadRowTitle(b);
      if (aTitle !== bTitle) {
        return compareCodePoints(aTitle, bTitle);
      }
      return compareCodePoints(threadRowURL(a), threadRowURL(b));
    }

    function makeDirGroupHeader(dir) {
      const tr = document.createElement('tr');
      tr.className = 'dir-group-header';
      const td = document.createElement('td');
      td.colSpan = 8;
      td.textContent = dir;
      tr.appendChild(td);
      return tr;
    }

    function applyThreadSort() {
      const table = document.querySelector('#threads-table');
      if (!table || !threadSort.key) {
        return;
      }

      const tbody = table.querySelector('tbody');
      const rows = Array.from(tbody.querySelectorAll('tr.thread-row'));
      // Dir グループヘッダ行は既定順のグループ化だけを出す。
      // それ以外は何もせえへん: 既定ソートはグループ境界で
      // それらを作り直して、単一列ソートは落とすから、ヘッダが
      // 間違った行のラベルになることは絶対あらへんで
      tbody.querySelectorAll('tr.dir-group-header').forEach(header => header.remove());
      if (threadSort.key === 'default') {
        rows.sort(compareDefaultThreadRows);
        let lastDir = null;
        rows.forEach(row => {
          const dir = threadRowDir(row);
          if (dir !== lastDir) {
            tbody.appendChild(makeDirGroupHeader(dir));
            lastDir = dir;
          }
          tbody.appendChild(row);
        });
      } else {
        rows.sort((a, b) => {
          const av = getThreadSortValue(a, threadSort.key);
          const bv = getThreadSortValue(b, threadSort.key);
          if (av < bv) {
            return threadSort.direction === 'asc' ? -1 : 1;
          }
          if (av > bv) {
            return threadSort.direction === 'asc' ? 1 : -1;
          }
          return threadRowURL(a).localeCompare(threadRowURL(b));
        });
        rows.forEach(row => tbody.appendChild(row));
      }
    }

    function sortThreadsByHeader(th) {
      const key = th.dataset.sortKey;
      if (!key) {
        return;
      }

      if (threadSort.key === key) {
        threadSort.direction = threadSort.direction === 'asc' ? 'desc' : 'asc';
      } else {
        threadSort.key = key;
        threadSort.direction = key === 'updated_at' ? 'desc' : 'asc';
      }

      document.querySelectorAll('#threads-table thead th.sortable').forEach(header => {
        header.classList.remove('active');
        const base = header.dataset.baseLabel || header.textContent.replace(/ [↑↓]$/, '');
        header.dataset.baseLabel = base;
        header.textContent = base;
      });

      const mark = threadSort.direction === 'asc' ? '↑' : '↓';
      const base = th.dataset.baseLabel || th.textContent.replace(/ [↑↓]$/, '');
      th.dataset.baseLabel = base;
      th.textContent = base + ' ' + mark;
      th.classList.add('active');

      applyThreadSort();
    }

    // タブバーの未読合計はサーバー描画や; 下のページ内編集と
    // 削除は、自分らの行に適用する差分でそれを歩調合わせ
    // しとるから、次のページ読み込みまでバーが画面の行と
    // 食い違うことはあらへんで
    function adjustTabUnreadTotal(delta) {
      if (!delta) {
        return;
      }
      const el = document.querySelector('nav.tabbar .tab-count');
      if (!el) {
        return;
      }
      const current = parseInt(el.textContent, 10);
      if (Number.isNaN(current)) {
        return;
      }
      el.textContent = Math.max(0, current + delta);
    }

    function showNotice(msg) {
      let el = document.querySelector('.notice');
      if (!el) {
        el = document.createElement('p');
        el.className = 'notice';
        const hero = document.querySelector('.hero');
        hero.insertAdjacentElement('afterend', el);
      }
      el.textContent = msg;
      el.style.display = '';
    }

    // CSRF トークンは cookie から読むんや (double-submit や)。
    function csrfToken() {
      const m = document.cookie.match(/(?:^|; )nanjsync_csrf=([^;]*)/);
      return m ? decodeURIComponent(m[1]) : '';
    }

    function confirmDelete(btn) {
      if (btn.dataset.confirm !== 'true') {
        btn.dataset.confirm = 'true';
        btn.innerText = 'マジで消すで';
        btn.style.backgroundColor = '#b42318';
        btn.style.color = '#fff';
        setTimeout(() => {
          btn.dataset.confirm = 'false';
          btn.innerText = '消すで';
          btn.style.backgroundColor = 'var(--danger-bg)';
          btn.style.color = 'var(--danger)';
        }, 3000);
      } else {
        const row = btn.closest('tr');
        const form = btn.closest('.delete-form');
        const threadUrl = form.querySelector('input[name="url"]').value;
        const body = new URLSearchParams({ url: threadUrl, csrf: csrfToken() });

        btn.disabled = true;
        btn.textContent = '...';

        fetch('/threads/delete', {
          method: 'POST',
          headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'Accept': 'application/json' },
          body: body.toString(),
        })
          .then(res => res.json())
          .then(data => {
            showNotice(data.message || (data.ok ? '消したで' : '消せんかったわ'));
            if (data.ok) {
              const unreadCell = row.querySelector('td[data-sort-key="unread"]');
              const removedUnread = unreadCell ? Number(unreadCell.dataset.sortValue || 0) : 0;
              const header = row.previousElementSibling;
              row.remove();
              adjustTabUnreadTotal(-removedUnread);
              // 下に行が残っとらんグループヘッダも一緒に消すで
              if (header && header.classList.contains('dir-group-header')) {
                const next = header.nextElementSibling;
                if (!next || next.classList.contains('dir-group-header')) {
                  header.remove();
                }
              }
            } else {
              btn.textContent = '消すで';
              btn.disabled = false;
              btn.dataset.confirm = 'false';
              btn.style.backgroundColor = 'var(--danger-bg)';
              btn.style.color = 'var(--danger)';
            }
          })
          .catch(() => {
            alert('通信エラーやわ');
            btn.textContent = '消すで';
            btn.disabled = false;
            btn.dataset.confirm = 'false';
            btn.style.backgroundColor = 'var(--danger-bg)';
            btn.style.color = 'var(--danger)';
          });
      }
    }

    function toggleEdit(btn) {
      const isEdit = document.body.classList.toggle('edit-mode');
      btn.classList.toggle('active', isEdit);
      btn.textContent = isEdit ? '編集やめる' : '編集やで';
    }

    function saveThread(btn) {
      const row = btn.closest('tr');
      const url = row.querySelector('.save-form input[name="url"]').value;
      const prevRead = row.querySelector('.edit-val[data-field="read"]').textContent.trim();
      const prevNow = row.querySelector('.edit-val[data-field="now"]').textContent.trim();
      const prevCount = row.querySelector('.edit-val[data-field="count"]').textContent.trim();
      const read = row.querySelector('.edit-input[data-field="read"]').value;
      const now  = row.querySelector('.edit-input[data-field="now"]').value;
      const count = row.querySelector('.edit-input[data-field="count"]').value;

      const body = new URLSearchParams({ url, read, now, count, csrf: csrfToken() });

      btn.disabled = true;
      btn.textContent = '...';

      fetch('/threads/update', {
        method: 'POST',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'Accept': 'application/json' },
        body: body.toString(),
      })
        .then(res => res.json())
        .then(data => {
          if (data.ok) {
            row.querySelector('.edit-val[data-field="read"]').textContent = read;
            row.querySelector('.edit-val[data-field="now"]').textContent  = now;
            row.querySelector('.edit-val[data-field="count"]').textContent = count;
            row.querySelector('td[data-sort-key="read"]').dataset.sortValue = read;
            row.querySelector('td[data-sort-key="now"]').dataset.sortValue = now;
            row.querySelector('td[data-sort-key="count"]').dataset.sortValue = count;

            const unread = Math.max(0, Number(count) - Number(read));
            const unreadCell = row.querySelector('td[data-sort-key="unread"]');
            unreadCell.dataset.sortValue = unread;
            unreadCell.innerHTML = unread > 0 ? '<span class="unread-badge">' + unread + '</span>' : '0';
            row.classList.toggle('has-unread', unread > 0);
            const prevUnread = Math.max(0, Number(prevCount) - Number(prevRead));
            adjustTabUnreadTotal(unread - prevUnread);

            const progressChanged = prevRead !== String(read) || prevNow !== String(now) || prevCount !== String(count);
            if (progressChanged) {
              const nowIso = new Date().toISOString();
              const updatedCell = row.querySelector('td[data-sort-key="updated_at"]');
              const updatedAt = new Date(nowIso);
              updatedCell.dataset.sortValue = nowIso;
              updatedCell.textContent = formatShortDateTime(updatedAt);
              updatedCell.title = formatFullDateTime(updatedAt);
            }

            applyThreadSort();
            btn.textContent = 'できたで';
            setTimeout(() => { btn.textContent = '保存するで'; btn.disabled = false; }, 1500);
          } else {
            alert(data.message || '保存できんかったわ');
            btn.textContent = '保存するで';
            btn.disabled = false;
          }
        })
        .catch(() => {
          alert('通信エラーやわ');
          btn.textContent = '保存するで';
          btn.disabled = false;
        });
    }

    document.addEventListener('DOMContentLoaded', () => {
      document.querySelectorAll('.sync-time').forEach(el => {
        const raw = (el.dataset.sortValue || el.textContent || '').trim();
        const d = new Date(raw);
        if(!isNaN(d)) {
          el.textContent = formatShortDateTime(d);
          el.title = formatFullDateTime(d);
        }
      });

      // サーバーは正規の順序 (星ランク、次にタイトル) で描く;
      // 対応するクライアント側の既定を再適用したらその順序が
      // 保たれる。単一列ソートに潰れてしまうのとはちゃうで
      applyThreadSort();
    });
  </script>
</head>
<body>
  <main class="shell">
    <section class="hero">
      <div>
        <h1>なんJ Sync (´・ω・｀)</h1>
        <p class="sub">今の状態を見て、いらんもんはブラウザから消せるで</p>
      </div>
      <div style="text-align: right;">
        <div class="badge" style="margin-bottom: 8px; display: inline-block;">ユーザー: {{.Username}} / {{len .Threads}} 件やで</div>
        {{if .Client.LastSyncAt}}
        <div class="sub" style="margin: 0; font-size: 0.85rem;">
          前回の同期: <span class="sync-time">{{.Client.LastSyncAt}}</span><br>
          今日の同期: {{.Client.SyncCount}} 回やで
        </div>
        {{end}}
        <div style="margin-top: 10px;">
          <button class="edit-toggle" type="button" onclick="toggleEdit(this)">編集やで</button>
          <a href="/trash" class="edit-toggle" style="text-decoration: none; display: inline-block;">ゴミ箱やん</a>
          {{if .FreshAvailable}}
          <form method="post" action="/threads/check-fresh" style="display: inline-block; margin: 0;">
            <input type="hidden" name="csrf" value="{{.CSRFToken}}">
            <button class="edit-toggle" type="submit" {{if .Fresh.Running}}disabled{{end}}>新着チェックやで</button>
          </form>
          {{end}}
        </div>
      </div>
    </section>
    {{if .Message}}<p class="notice">{{.Message}}</p>{{end}}
    {{if .Fresh.Running}}
    <p class="notice">新着チェック中やで… <span id="fresh-progress">{{.Fresh.Checked}} / {{.Fresh.Total}}</span> 件見たで</p>
    <script>
      let freshPollFailures = 0;
      const freshPoll = setInterval(async () => {
        try {
          const res = await fetch('/threads/check-fresh/status');
          if (!res.ok) { throw new Error('status ' + res.status); }
          freshPollFailures = 0;
          const st = await res.json();
          const el = document.getElementById('fresh-progress');
          if (el) { el.textContent = st.checked + ' / ' + st.total; }
          if (!st.running) {
            clearInterval(freshPoll);
            location.reload();
          }
        } catch (e) {
          /* 短い不調の間はポーリングを続けるけど、失敗が ~20s
             続いたら諦めて、サーバーがおる状態へリロードする。
             永遠にポーリングし続けるのとはちゃうで */
          freshPollFailures++;
          if (freshPollFailures >= 10) {
            clearInterval(freshPoll);
            location.reload();
          }
        }
      }, 2000);
    </script>
    {{else if .Fresh.EverRan}}
    <p class="notice">新着チェック終わったで: 新着あったスレ {{.Fresh.WithNew}} 件（{{.Fresh.Total}} 件中 {{.Fresh.Checked}} 件見た{{if .Fresh.Failed}}、{{.Fresh.Failed}} 件は見れんかった{{end}}）</p>
    {{end}}

    {{if .SyncLogs}}
    <h2 style="font-size: 1.2rem; margin-top: 0; margin-bottom: 12px; color: var(--accent-strong);">最近の同期やで</h2>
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

    <section class="table-wrap">
      {{if .Threads}}
      <table id="threads-table">
        <thead>
          <tr>
            <th class="sortable" data-sort-key="thread" onclick="sortThreadsByHeader(this)">スレ</th>
            <th class="sortable" data-sort-key="dir" onclick="sortThreadsByHeader(this)">フォルダ</th>
            <th class="sortable" data-sort-key="read" onclick="sortThreadsByHeader(this)">既読</th>
            <th class="sortable" data-sort-key="now" onclick="sortThreadsByHeader(this)">現在位置</th>
            <th class="sortable" data-sort-key="count" onclick="sortThreadsByHeader(this)">レス数</th>
            <th class="sortable" data-sort-key="unread" onclick="sortThreadsByHeader(this)">未読</th>
            <th class="sortable" data-sort-key="updated_at" onclick="sortThreadsByHeader(this)">更新</th>
            <th></th>
          </tr>
        </thead>
        <tbody>
          {{range .ThreadGroups}}
          <tr class="dir-group-header"><td colspan="8">{{.Dir}}</td></tr>
          {{range .Threads}}
          <tr class="thread-row{{if gt .Unread 0}} has-unread{{end}}">
            <td data-sort-key="thread" data-url="{{.URL}}">
              <div class="title"><a href="/thread?url={{urlquery .URL}}" style="color: inherit;">{{.Title}}</a></div>
              {{with boardlink .URL}}<div class="url">板やで: <a href="/board?from={{urlquery .From}}" style="color: var(--accent-strong); font-weight: 700;">{{.Board}}</a> <span style="color: var(--muted);">({{.Host}})</span></div>{{end}}
            </td>
            <td class="dir" data-sort-key="dir">{{.Dir}}</td>
            <td class="metrics" data-sort-key="read" data-sort-value="{{.Read}}">
              <span class="edit-val" data-field="read">{{.Read}}</span>
              <input class="edit-input" type="number" min="0" data-field="read" value="{{.Read}}">
            </td>
            <td class="metrics" data-sort-key="now" data-sort-value="{{.Now}}">
              <span class="edit-val" data-field="now">{{.Now}}</span>
              <input class="edit-input" type="number" min="0" data-field="now" value="{{.Now}}">
            </td>
            <td class="metrics" data-sort-key="count" data-sort-value="{{.Count}}">
              <span class="edit-val" data-field="count">{{.Count}}</span>
              <input class="edit-input" type="number" min="0" data-field="count" value="{{.Count}}">
            </td>
            <td class="metrics" data-sort-key="unread" data-sort-value="{{.Unread}}">{{if gt .Unread 0}}<span class="unread-badge">{{.Unread}}</span>{{else}}0{{end}}</td>
            <td class="metrics sync-time thread-updated" data-sort-key="updated_at" data-sort-value="{{.UpdatedAt}}">{{.UpdatedAt}}</td>
            <td>
              <form class="delete-form" method="post" action="/threads/delete">
                <input type="hidden" name="csrf" value="{{$.CSRFToken}}">
                <input type="hidden" name="url" value="{{.URL}}">
                <button class="delete-button" type="button" onclick="confirmDelete(this)">消すで</button>
              </form>
              <form class="save-form" style="display:none;">
                <input type="hidden" name="url" value="{{.URL}}">
              </form>
              <button class="save-button" type="button" onclick="saveThread(this)">保存するで</button>
            </td>
          </tr>
          {{end}}
          {{end}}
        </tbody>
      </table>
      {{else}}
      <div class="empty">まだスレあらへんわ</div>
      {{end}}
    </section>
` + forkCreditHTML() + `
  </main>
  {{.TabBar}}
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
	sortThreadsForDisplay(threads)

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
	if err := adminPageTmpl.Execute(w, adminPageData{
		Username:       username,
		Threads:        threads,
		ThreadGroups:   groupThreadsForDisplay(threads),
		Message:        r.URL.Query().Get("message"),
		Client:         clientInfo,
		SyncLogs:       syncLogs,
		FreshAvailable: s.dat != nil,
		Fresh:          s.freshStatusSnapshot(username),
		TabBar:         tabBarHTML(tabThreads, totalUnread(threads)),
		FontStyle:      s.fontStyle(r.Context()),
		Theme:          s.themeName(r.Context()),
		CSRFToken:      csrfTokenFromContext(r),
	}); err != nil {
		log.Printf("管理画面描けんかったわ: %v", err)
	}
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

	// フォントサイズ欄は固定ステップの select や; 欄が無い場合
	// (それより前のフォーム) は保存値をそのままにして、パース
	// できん値も同じや — store は渡されたどんな数字も対応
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

	// テーマ欄は light/dark/auto の select や; 欄が無い場合
	// (それより前のフォーム) は保存値をそのままにして、
	// 知らん値も store が light へ正規化するで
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

	message := "戻せんかったわ"
	if restored {
		message = "戻したで。次の同期で端末にも戻るで"
	}
	http.Redirect(w, r, "/trash?message="+url.QueryEscape(message), http.StatusSeeOther)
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

	message := "ゴミ箱にあらへんかったわ"
	if purged {
		message = "完全に消したで。もう戻らへんで"
	}
	http.Redirect(w, r, "/trash?message="+url.QueryEscape(message), http.StatusSeeOther)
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
		return strconv.ParseInt(v, 10, 64)
	}

	read, err := parseInt("read")
	if err != nil {
		http.Error(w, "read の値が変やで", http.StatusBadRequest)
		return
	}
	now, err := parseInt("now")
	if err != nil {
		http.Error(w, "now の値が変やで", http.StatusBadRequest)
		return
	}
	count, err := parseInt("count")
	if err != nil {
		http.Error(w, "count の値が変やで", http.StatusBadRequest)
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
