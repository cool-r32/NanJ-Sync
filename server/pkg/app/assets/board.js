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
