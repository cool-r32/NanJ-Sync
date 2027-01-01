
    let threadSort = { key: 'default', direction: 'desc' };
    // 絞り込み検索語はページ内メモリのみで保持し、永続設定は持たない。
    let threadFilterQuery = '';

    // 並べ替えとスクロール位置の保存・復元や (M2)。リロード（未読の
    // 取り直し・新着チェック完了の自動リロード・手動リロード・POST 遷移）
    // で並べ替えとスクロールが捨てられへんように、sessionStorage に
    // 1 セットで保存するで。タブごとの保存や（リロードは同じタブで
    // 起きるからな）。復元したら消さへん：次に一覧を開いたときも
    // 同じ並べ替えが残る方が使いやすいからな。
    function threadSortStorageKey() {
      const isUnread = new URLSearchParams(window.location.search).get('unread') === '1';
      return isUnread ? 'nanjsync-thread-sort-v1:unread' : 'nanjsync-thread-sort-v1:all';
    }
    const knownThreadSortKeys = ['default', 'thread'];

    function threadSortStateUser() {
      const badge = document.getElementById('list-user-badge');
      return badge ? (badge.dataset.username || '') : '';
    }

    function saveThreadSortState() {
      try {
        const state = {
          key: threadSort.key,
          direction: threadSort.direction,
          scrollY: window.scrollY || 0,
          unread: new URLSearchParams(window.location.search).get('unread') === '1',
          user: threadSortStateUser(),
        };
        window.sessionStorage.setItem(threadSortStorageKey(), JSON.stringify(state));
      } catch (e) { /* sessionStorage が使えへんときは復元せえへんだけや */ }
    }

    function loadThreadSortState() {
      try {
        const raw = window.sessionStorage.getItem(threadSortStorageKey());
        if (!raw) { return null; }
        const state = JSON.parse(raw);
        if (!state || knownThreadSortKeys.indexOf(state.key) === -1) { return null; }
        if (state.direction !== 'asc' && state.direction !== 'desc') { return null; }
        if (state.unread !== (new URLSearchParams(window.location.search).get('unread') === '1')) { return null; }
        if (state.user !== threadSortStateUser()) { return null; }
        if (typeof state.scrollY !== 'number' || state.scrollY < 0) { return null; }
        return state;
      } catch (e) { return null; }
    }

    // ソートバーの active／↑↓ を threadSort に合わせるで。
    // sortThreadsByKey と復元の両方から使うんや。
    function markSortBarButtons() {
      document.querySelectorAll('.sort-bar button[data-sort-key]').forEach(b => {
        b.classList.remove('active');
        const base = b.dataset.baseLabel || b.textContent.replace(/ [↑↓]$/, '');
        b.dataset.baseLabel = base;
        b.textContent = base;
      });
      const btn = document.querySelector('.sort-bar button[data-sort-key="' + threadSort.key + '"]');
      if (!btn) { return; }
      const mark = threadSort.key === 'default' ? '' : (threadSort.direction === 'asc' ? ' ↑' : ' ↓');
      const base = btn.dataset.baseLabel || btn.textContent.replace(/ [↑↓]$/, '');
      btn.dataset.baseLabel = base;
      btn.textContent = base + mark;
      btn.classList.add('active');
    }

    function restoreThreadSortState() {
      const state = loadThreadSortState();
      if (!state) { return null; }
      threadSort.key = state.key;
      threadSort.direction = state.direction;
      markSortBarButtons();
      return state;
    }

    function restoreThreadScrollPosition(state) {
      if (!state) { return; }
      // ソート適用後・requestAnimationFrame 後にスクロールを戻すで。
      // scrollRestoration は既定の auto のまま（ブラウザ任せ）にして、
      // こっちが後から上書きするんや。
      requestAnimationFrame(() => { window.scrollTo(0, state.scrollY); });
    }

    // 自動リロード・手動リロード・POST 遷移のどれでも、離れる直前に
    // 並べ替えとスクロール位置を保存するで。各 location.reload() の
    // 直前に書く設計やと、手動リロードや POST 遷移ではスクロールが
    // 戻らへん不整合が残るからな。
    window.addEventListener('beforeunload', () => { saveThreadSortState(); });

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

    function getThreadSortValue(card, key) {
      const attr = { thread: 'title', dir: 'dir', read: 'read', now: 'now', count: 'count', unread: 'unread', updated_at: 'updated' }[key];
      if (!attr) {
        return '';
      }
      const raw = (card.dataset[attr] || '').trim();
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

    function threadRowURL(card) {
      return (card.dataset.url || '').trim();
    }

    function threadRowDir(card) {
      return card.dataset.dir || '';
    }

    function threadRowFolder(card) {
      return card.dataset.folder || '';
    }

    function threadRowTitle(card) {
      return card.dataset.title || '';
    }

    function threadRowBoard(card) {
      return card.dataset.board || '';
    }

    function threadCardMatchesFilter(card, normalizedQuery) {
      if (!normalizedQuery) {
        return true;
      }
      return threadRowTitle(card).toLowerCase().indexOf(normalizedQuery) !== -1 ||
        threadRowBoard(card).toLowerCase().indexOf(normalizedQuery) !== -1;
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
    // その順序 (サーバー側の groupThreadsByFolder) は
    // フォルダ順 (未分類は一番下)、次に星ランク (Dir) 降順、
    // スレタイトル昇順、URL 昇順が最後のタイブレークや。未読状態と板は
    // 一切関係あらへん — 1つの板のスレが集まって見えるのは、
    // タイトルがプレフィックスを共有しとるからだけや。代わりに
    // 読み込み時に単一列でソートしたら、グループ化が黙って潰れて
    // しまうで
    function compareFolderNames(a, b) {
      if (a === '' && b === '') {
        return 0;
      }
      if (a === '') {
        return 1;
      }
      if (b === '') {
        return -1;
      }
      return compareCodePoints(a, b);
    }

    function compareDefaultThreadRows(a, b) {
      const folderCmp = compareFolderNames(threadRowFolder(a), threadRowFolder(b));
      if (folderCmp !== 0) {
        return folderCmp;
      }
      const dirCmp = compareThreadDirs(threadRowDir(a), threadRowDir(b));
      if (dirCmp !== 0) {
        return -dirCmp;
      }
      const aTitle = threadRowTitle(a);
      const bTitle = threadRowTitle(b);
      if (aTitle !== bTitle) {
        return compareCodePoints(aTitle, bTitle);
      }
      return compareCodePoints(threadRowURL(a), threadRowURL(b));
    }

    function makeDirGroupHeader(dir) {
      const el = document.createElement('div');
      el.className = 'dir-group-header';
      el.textContent = dir;
      return el;
    }

    function makeFolderGroupHeader(folder, count) {
      const el = document.createElement('div');
      el.className = 'folder-group-header';
      const label = document.createElement('span');
      label.className = 'folder-name';
      label.textContent = '📁 ' + (folder || '未分類') + ' (' + count + '件)';
      el.appendChild(label);
      if (folder) {
        const form = document.createElement('form');
        form.className = 'folder-delete-form';
        form.method = 'post';
        form.action = '/threads/folder/delete';
        form.onsubmit = () => confirm('このフォルダを消しますか？中のスレは未分類に戻ります。');
        const csrf = document.createElement('input');
        csrf.type = 'hidden';
        csrf.name = 'csrf';
        csrf.value = csrfToken();
        // 送信したあとも今の表示（スレ一覧か未読表示か）に留まるで。
        // いまの URL のクエリに unread=1 があったら未読表示や。
        const back = document.createElement('input');
        back.type = 'hidden';
        back.name = 'return_to';
        back.value = new URLSearchParams(window.location.search).get('unread') === '1' ? '/?unread=1' : '/';
        const name = document.createElement('input');
        name.type = 'hidden';
        name.name = 'folder';
        name.value = folder;
        const btn = document.createElement('button');
        btn.className = 'folder-delete-button';
        btn.type = 'submit';
        btn.textContent = 'フォルダを消すで';
        form.appendChild(csrf);
        form.appendChild(back);
        form.appendChild(name);
        form.appendChild(btn);
        el.appendChild(form);
      }
      return el;
    }

    function applyThreadSort() {
      const list = document.querySelector('#threads-list');
      if (!list || !threadSort.key) {
        return;
      }

      const cards = Array.from(list.querySelectorAll('.thread-card'));
      const normalizedQuery = threadFilterQuery.trim().toLowerCase();
      let visibleCount = 0;
      cards.forEach(card => {
        const matched = threadCardMatchesFilter(card, normalizedQuery);
        card.style.display = matched ? '' : 'none';
        if (matched) {
          visibleCount++;
        }
      });

      const countEl = document.getElementById('thread-list-filter-count');
      const clearBtn = document.getElementById('thread-list-filter-clear');
      const emptyEl = document.getElementById('threads-filter-empty');
      if (countEl) {
        countEl.textContent = normalizedQuery === '' ? '' : ('全 ' + cards.length + ' 件中 ' + visibleCount + ' 件やで');
      }
      if (clearBtn) {
        clearBtn.hidden = threadFilterQuery === '';
      }
      if (emptyEl) {
        emptyEl.hidden = !(normalizedQuery !== '' && visibleCount === 0);
      }
      list.hidden = normalizedQuery !== '' && visibleCount === 0;

      // Dir グループヘッダとフォルダヘッダは既定順の
      // グループ化だけを出す。絞り込み中は一致カードを持つグループだけ
      // ヘッダを作り、件数も一致件数に合わせる。
      list.querySelectorAll('.dir-group-header, .folder-group-header').forEach(header => header.remove());
      if (threadSort.key === 'default') {
        cards.sort(compareDefaultThreadRows);
        const folderCounts = Object.create(null);
        cards.forEach(card => {
          if (!threadCardMatchesFilter(card, normalizedQuery)) {
            return;
          }
          const folder = threadRowFolder(card);
          folderCounts[folder] = (folderCounts[folder] || 0) + 1;
        });
        let lastFolder = null;
        let lastDir = null;
        cards.forEach(card => {
          if (threadCardMatchesFilter(card, normalizedQuery)) {
            const folder = threadRowFolder(card);
            if (folder !== lastFolder) {
              list.appendChild(makeFolderGroupHeader(folder, folderCounts[folder]));
              lastFolder = folder;
              lastDir = null;
            }
            const dir = threadRowDir(card);
            if (dir !== lastDir) {
              list.appendChild(makeDirGroupHeader(dir));
              lastDir = dir;
            }
          }
          list.appendChild(card);
        });
      } else {
        cards.sort((a, b) => {
          if (threadSort.key === 'dir') {
            const cmp = compareThreadDirs(threadRowDir(a), threadRowDir(b));
            if (cmp !== 0) {
              return threadSort.direction === 'asc' ? cmp : -cmp;
            }
            return threadRowURL(a).localeCompare(threadRowURL(b));
          }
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
        cards.forEach(card => list.appendChild(card));
      }
    }

    function sortThreadsByKey(btn) {
      const key = btn.dataset.sortKey;
      if (!key) {
        return;
      }

      if (key === 'default') {
        threadSort.key = 'default';
      } else if (threadSort.key === key) {
        threadSort.direction = threadSort.direction === 'asc' ? 'desc' : 'asc';
      } else {
        threadSort.key = key;
        threadSort.direction = key === 'updated_at' ? 'desc' : 'asc';
      }

      markSortBarButtons();

      applyThreadSort();
      saveThreadSortState();
    }

    // タブバーの未読合計はサーバー描画や; 下のページ内編集と
    // 削除は、自分らのカードに適用する差分でそれを歩調合わせ
    // しとるから、次のページ読み込みまでバーが画面のカードと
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
      const next = Math.max(0, current + delta);
      el.textContent = next;
      el.setAttribute('data-total-unread', String(next));
    }

    function showNotice(msg) {
      let el = document.getElementById('admin-message');
      if (!el) {
        el = document.createElement('p');
        el.id = 'admin-message';
        el.className = 'notice';
        const anchor = document.querySelector('.hero') || document.querySelector('.shell h1');
        if (anchor) {
          anchor.insertAdjacentElement('afterend', el);
        } else {
          document.querySelector('.shell').prepend(el);
        }
      }
      el.textContent = msg;
      el.style.display = '';
      el.style.opacity = '';
      // 一時的なお知らせやから 8 秒でフェードして消えるで。連打されたら
      // タイマーを入れ直す（フェード開始済みでも消去予約ごと取り消す）。
      if (el._dismissTimer) { clearTimeout(el._dismissTimer); }
      if (el._removeTimer) { clearTimeout(el._removeTimer); }
      el._dismissTimer = setTimeout(() => {
        el.style.transition = 'opacity 0.5s';
        el.style.opacity = '0';
        el._removeTimer = setTimeout(() => el.remove(), 500);
      }, 8000);
    }

    async function parseJSONOrError(res) {
      const ct = (res.headers.get('content-type') || '').toLowerCase();
      if (ct.includes('application/json')) {
        return await res.json();
      }
      const text = (await res.text()).trim();
      return { ok: false, message: text || ('エラーやで (' + res.status + ')') };
    }

    // CSRF トークンは cookie から読むんや (double-submit や)。
    function csrfToken() {
      const m = document.cookie.match(/(?:^|; )nanjsync_csrf=([^;]*)/);
      return m ? decodeURIComponent(m[1]) : '';
    }

    function countCardUnreadReplies(card, readNum) {
      const raw = (card.dataset.replies || '').trim();
      if (!raw) { return 0; }
      let count = 0;
      for (const part of raw.split(',')) {
        const n = Number(part.trim());
        if (!Number.isNaN(n) && n > readNum) {
          count++;
        }
      }
      return count;
    }

    function refreshRepliesNavLink() {
      const link = document.querySelector('.hero a.replies-nav-button[href="/replies"]');
      if (!link) { return; }
      let threadCount = 0;
      document.querySelectorAll('#threads-list .thread-card').forEach(c => {
        const r = Number(c.dataset.read || 0);
        if (countCardUnreadReplies(c, Number.isNaN(r) ? 0 : r) > 0) {
          threadCount++;
        }
      });
      link.textContent = threadCount > 0
        ? ('返信あったスレやで（未読 ' + threadCount + ' スレ）')
        : '返信あったスレやで';
    }

    function syncReplyBadgesAndNav(card, readNum) {
      if (card) {
        const unreadReplies = countCardUnreadReplies(card, readNum);
        const titleEl = card.querySelector('.card-title');
        if (titleEl) {
          let badge = titleEl.querySelector('.reply-badge');
          if (unreadReplies > 0) {
            if (!badge) {
              badge = document.createElement('span');
              badge.className = 'reply-badge';
              const archivedBadge = titleEl.querySelector('.archived-badge');
              if (archivedBadge) {
                titleEl.insertBefore(badge, archivedBadge);
                titleEl.insertBefore(document.createTextNode(' '), archivedBadge);
              } else {
                titleEl.appendChild(document.createTextNode(' '));
                titleEl.appendChild(badge);
              }
            }
            badge.textContent = '返信 ' + unreadReplies;
          } else if (badge) {
            badge.remove();
          }
          let autoBadge = titleEl.querySelector('.auto-next-badge');
          if (card.dataset.autoNext === '1' && readNum === 0) {
            if (!autoBadge) {
              autoBadge = document.createElement('span');
              autoBadge.className = 'badge auto-next-badge';
              autoBadge.textContent = '次スレ自動追加';
              const firstLink = titleEl.querySelector('a');
              if (firstLink) {
                firstLink.insertAdjacentElement('afterend', autoBadge);
                firstLink.insertAdjacentText('afterend', ' ');
              }
            }
          } else if (autoBadge) {
            autoBadge.remove();
          }
        }
      }
      refreshRepliesNavLink();
    }

    function confirmDelete(btn) {
      if (btn.dataset.confirm !== 'true') {
        btn.dataset.confirm = 'true';
        btn.innerText = 'マジで消すで';
        btn.style.backgroundColor = '#b42318';
        btn.style.color = '#fff';
        if (btn._confirmTimer) { clearTimeout(btn._confirmTimer); }
        btn._confirmTimer = setTimeout(() => {
          btn.dataset.confirm = 'false';
          btn.innerText = '消すで';
          btn.style.backgroundColor = 'var(--danger-bg)';
          btn.style.color = 'var(--danger)';
        }, 3000);
      } else {
        if (btn._confirmTimer) { clearTimeout(btn._confirmTimer); btn._confirmTimer = null; }
        const card = btn.closest('.thread-card');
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
          .then(parseJSONOrError)
          .then(data => {
            showNotice(data.message || (data.ok ? '消したで' : '消せんかったわ'));
            if (data.ok) {
              const removedUnread = Number(card.dataset.unread || 0);
              card.remove();
              adjustTabUnreadTotal(-removedUnread);
              refreshRepliesNavLink();
              applyThreadSort();
              const badge = document.getElementById('list-user-badge');
              if (badge) {
                const remain = document.querySelectorAll('#threads-list .thread-card').length;
                badge.textContent = badge.textContent.replace(/\d+ 件やで/, remain + ' 件やで');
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
      const card = btn.closest('.thread-card');
      const url = card.dataset.url;
      const prevRead = card.querySelector('.edit-val[data-field="read"]').textContent.trim();
      const prevNow = card.querySelector('.edit-val[data-field="now"]').textContent.trim();
      const prevCount = card.querySelector('.edit-val[data-field="count"]').textContent.trim();
      const readRaw = card.querySelector('.edit-input[data-field="read"]').value.trim();
      const nowRaw  = card.querySelector('.edit-input[data-field="now"]').value.trim();
      const countRaw = card.querySelector('.edit-input[data-field="count"]').value.trim();
      const read = readRaw === '' ? '0' : readRaw;
      const now  = nowRaw === '' ? '0' : nowRaw;
      const count = countRaw === '' ? '0' : countRaw;

      const body = new URLSearchParams({ url, read, now, count, csrf: csrfToken() });

      btn.disabled = true;
      btn.textContent = '...';

      fetch('/threads/update', {
        method: 'POST',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'Accept': 'application/json' },
        body: body.toString(),
      })
        .then(parseJSONOrError)
        .then(data => {
          if (data.ok) {
            card.querySelector('.edit-val[data-field="read"]').textContent = read;
            card.querySelector('.edit-val[data-field="now"]').textContent  = now;
            card.querySelector('.edit-val[data-field="count"]').textContent = count;
            card.dataset.read = read;
            card.dataset.now = now;
            card.dataset.count = count;

            const unread = Math.max(0, Number(count) - Number(read));
            card.dataset.unread = unread;
            const unreadEl = card.querySelector('.unread-value');
            unreadEl.innerHTML = unread > 0 ? '<span class="unread-badge">' + unread + '</span>' : '0';
            card.classList.toggle('has-unread', unread > 0);
            const prevUnread = Math.max(0, Number(prevCount) - Number(prevRead));
            adjustTabUnreadTotal(unread - prevUnread);
            syncReplyBadgesAndNav(card, Number(read));

            const progressChanged = prevRead !== String(read) || prevNow !== String(now) || prevCount !== String(count);
            if (progressChanged) {
              const nowIso = new Date().toISOString();
              const updatedEl = card.querySelector('.thread-updated');
              card.dataset.updated = nowIso;
              updatedEl.dataset.sortValue = nowIso;
              updatedEl.textContent = formatShortDateTime(new Date(nowIso));
              updatedEl.title = formatFullDateTime(new Date(nowIso));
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
      // 保たれる。単一列ソートに潰れてしまうのとはちゃうで。
      // 保存されとる並べ替えがあったら、既存の applyThreadSort()
      // を呼ぶ前に threadSort にセットするで。別リスナーで後から
      // 上書きしたら二重適用とチラつきになるからな。
      const filterInput = document.getElementById('thread-list-filter-input');
      const filterClear = document.getElementById('thread-list-filter-clear');
      if (filterInput) {
        threadFilterQuery = filterInput.value || '';
        const onFilterChange = () => {
          threadFilterQuery = filterInput.value || '';
          applyThreadSort();
        };
        filterInput.addEventListener('input', (event) => {
          if (event.isComposing) { return; }
          onFilterChange();
        });
        filterInput.addEventListener('compositionend', onFilterChange);
        if (filterClear) {
          filterClear.addEventListener('click', () => {
            filterInput.value = '';
            onFilterChange();
            filterInput.focus();
          });
        }
      }
      const savedSort = restoreThreadSortState();
      applyThreadSort();
      restoreThreadScrollPosition(savedSort);
    });
