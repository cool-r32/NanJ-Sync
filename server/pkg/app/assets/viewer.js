// --- section:toolbar ---
      // 固定ヘッダと帯の実高さを --app-header-height / --toolbar-height に入れて、
      // ツールバーの sticky オフセット・初期ジャンプ・#resN 着地・
      // ツリー表示の既読追跡（IntersectionObserver）の余白に使うで。
      (() => {
        const appHeader = document.querySelector('header.app-header');
        const toolbar = document.getElementById('thread-toolbar');
        if (!toolbar) { return; }
        let lastHeaderHeight = -1;
        let lastHeight = -1;
        const syncHeight = () => {
          const headerH = appHeader ? Math.round(appHeader.getBoundingClientRect().height * 100) / 100 : 0;
          const h = Math.ceil(toolbar.getBoundingClientRect().height);
          if (headerH === lastHeaderHeight && h === lastHeight) { return; }
          lastHeaderHeight = headerH;
          lastHeight = h;
          document.documentElement.style.setProperty('--app-header-height', headerH + 'px');
          document.documentElement.style.setProperty('--toolbar-height', h + 'px');
          window.dispatchEvent(new CustomEvent('nanjsync:toolbar-resize', { detail: { height: h, headerHeight: headerH } }));
        };
        syncHeight();
        if ('ResizeObserver' in window) {
          const ro = new ResizeObserver(syncHeight);
          if (appHeader) { ro.observe(appHeader); }
          ro.observe(toolbar);
        }
        window.addEventListener('resize', syncHeight);
        window.addEventListener('load', syncHeight);
        window.addEventListener('pageshow', syncHeight);
      })();
// --- section:thumb ---
    // 画像サムネイルのクリックや (WishList 13): モザイク中は
    // 鮮明化、鮮明化後は原寸を新規タブで開くんや。取得に
    // 失敗したサムネイルは枠ごと隠す (壊れた画像アイコンを
    // 並べへんためや; リンク自体は本文に残っとる)。
    // error イベントはバブルせえへんから capture で拾うで
    (() => {
      document.addEventListener('click', (event) => {
        const img = event.target.closest('img.thumb');
        if (!img) { return; }
        if (img.closest('#anchor-popup-body')) { return; }
        event.preventDefault();
        if (img.classList.contains('blurred')) {
          img.classList.remove('blurred');
        } else if (img.dataset.full) {
          window.open(img.dataset.full, '_blank', 'noopener');
        }
      });
      document.addEventListener('error', (event) => {
        const img = event.target;
        if (img && img.classList && img.classList.contains('thumb')) {
          const wrap = img.closest('.thumb-wrap');
          if (wrap) { wrap.style.display = 'none'; }
        }
      }, true);
    })();
// --- section:aboon ---
    (() => {
      document.addEventListener('click', (event) => {
        const btn = event.target.closest('.aboon-toggle');
        if (!btn) { return; }
        if (btn.closest('#anchor-popup-body')) { return; }
        const article = btn.closest('article.post.aboon');
        if (!article) { return; }
        const content = article.querySelector('.aboon-content');
        if (!content) { return; }
        const wasHidden = content.hidden;
        content.hidden = !wasHidden;
        btn.textContent = wasHidden ? '隠すで' : 'あぼーんやで';
      });
    })();
// --- section:search ---
    (() => {
      const input = document.getElementById('thread-search');
      const countEl = document.getElementById('thread-search-count');
      const prevBtn = document.getElementById('thread-search-prev');
      const nextBtn = document.getElementById('thread-search-next');
      if (!input || !countEl || !prevBtn || !nextBtn) { return; }
      let marks = [];
      let current = -1;
      const clearMarks = () => {
        for (const mark of marks) {
          const parent = mark.parentNode;
          if (!parent) { continue; }
          parent.replaceChild(document.createTextNode(mark.textContent), mark);
          parent.normalize();
        }
        marks = [];
        current = -1;
      };
      const updateCount = () => {
        if (!input.value) {
          countEl.textContent = '';
        } else if (marks.length === 0) {
          countEl.textContent = '0件や';
        } else {
          countEl.textContent = marks.length + '件ヒット (' + (current + 1) + '/' + marks.length + '件目)';
        }
      };
      const showCurrent = (scroll) => {
        for (const mark of marks) { mark.classList.remove('current'); }
        if (current < 0 || current >= marks.length) { return; }
        const mark = marks[current];
        mark.classList.add('current');
        if (scroll) { mark.scrollIntoView({ block: 'center' }); }
        updateCount();
      };
      const step = (delta) => {
        if (marks.length === 0) { return; }
        current = (current + delta + marks.length) % marks.length;
        showCurrent(true);
      };
      const runSearch = () => {
        clearMarks();
        const query = input.value;
        if (!query) { updateCount(); return; }
        const found = [];
        const articles = document.querySelectorAll('main.shell article.post');
        for (const article of articles) {
          if (article.classList.contains('context')) { continue; }
          const resMatch = article.id.match(/^res(\d+)$/);
          if (!resMatch) { continue; }
          const resNum = parseInt(resMatch[1], 10);
          const bodies = article.querySelectorAll(':scope > .post-body');
          for (const body of bodies) {
            const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
            const nodes = [];
            let node = walker.nextNode();
            while (node) {
              if (!node.parentNode.closest('button')) { nodes.push(node); }
              node = walker.nextNode();
            }
            for (const textNode of nodes) {
              const text = textNode.nodeValue;
              const starts = [];
              let from = 0;
              let idx = text.indexOf(query, from);
              while (idx !== -1) {
                starts.push(idx);
                from = idx + query.length;
                idx = text.indexOf(query, from);
              }
              for (let i = starts.length - 1; i >= 0; i--) {
                const range = document.createRange();
                range.setStart(textNode, starts[i]);
                range.setEnd(textNode, starts[i] + query.length);
                const mark = document.createElement('mark');
                range.surroundContents(mark);
                found.push({ res: resNum, mark: mark });
              }
            }
          }
        }
        found.sort((a, b) => {
          if (a.res !== b.res) { return a.res - b.res; }
          const pos = a.mark.compareDocumentPosition(b.mark);
          if (pos & Node.DOCUMENT_POSITION_FOLLOWING) { return -1; }
          if (pos & Node.DOCUMENT_POSITION_PRECEDING) { return 1; }
          return 0;
        });
        marks = found.map((item) => item.mark);
        if (marks.length > 0) {
          current = 0;
          showCurrent(true);
        } else {
          updateCount();
        }
      };
      input.addEventListener('input', (event) => {
        if (event.isComposing) { return; }
        runSearch();
      });
      input.addEventListener('compositionend', runSearch);
      input.addEventListener('keydown', (event) => {
        if (event.key === 'Enter') {
          event.preventDefault();
          step(1);
        }
      });
      prevBtn.addEventListener('click', () => step(-1));
      nextBtn.addEventListener('click', () => step(1));
    })();
// --- section:floatbar ---
    // iOS WebKit (Safari も iOS Chrome も同じや) は、最初の
    // フラグメントやスクリプトのジャンプの後、読み手が1回
    // スクロールするまでこの position:fixed バーを未描画の
    // ままにすることがある — 手動スクロールが再描画の
    // トリガーになっとったんや。代わりに、読み込みが落ち着いた
    // らそのトリガーを供給する: バーの transform を等価な
    // 表記に切り替えてレイアウトを読むことで合成レイヤーが
    // 再ラスタライズされて、それからプロパティをスタイル
    // シートに返す。このスクリプトはバーの後ろに座って、
    // DOMContentLoaded リスナーをジャンプスクリプトの後で
    // 登録して、二重のアニメーションフレームでジャンプの
    // スクロールが先に落ち着くから、2つが競合することは
    // あらへん; URL にフラグメントがある場合も、フレームが
    // 走る頃にはブラウザ自身のジャンプは終わっとる。pageshow は
    // 戻る/進むキャッシュをカバーして、visualViewport の
    // リサイズはバーの下でブラウザツールバーが伸び縮みする
    // のをカバーするで
    (() => {
      const bar = document.querySelector('nav.floatbar');
      if (!bar) { return; }
      let scheduled = false;
      const repaint = () => {
        if (scheduled) { return; }
        scheduled = true;
        requestAnimationFrame(() => {
          requestAnimationFrame(() => {
            scheduled = false;
            bar.style.transform = 'translate3d(0, 0, 0)';
            void bar.offsetHeight;
            bar.style.transform = '';
          });
        });
      };
      document.addEventListener('DOMContentLoaded', repaint);
      window.addEventListener('load', repaint);
      window.addEventListener('pageshow', repaint);
      if (window.visualViewport) {
        window.visualViewport.addEventListener('resize', repaint);
      }
      // iOS WebKit で #bottom へのフラグメントジャンプが効かへん場合があるため、
      // 「↑ 先頭や」「↓ 末尾や」はフラグメント任せにせず JS で即時スクロールするで。
      // href="#top" / "#bottom" と #top / #bottom マーカー自体は
      // JS 無効時のフォールバックとしてそのまま残す。
      bar.addEventListener('click', (event) => {
        if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) {
          return;
        }
        const link = event.target.closest('a[href="#top"], a[href="#bottom"]');
        if (!link) { return; }
        event.preventDefault();
        if (link.getAttribute('href') === '#top') {
          window.scrollTo(0, 0);
          return;
        }
        const doc = document.documentElement;
        const body = document.body;
        const maxY = Math.max(
          doc ? doc.scrollHeight : 0,
          body ? body.scrollHeight : 0
        );
        window.scrollTo(0, maxY);
      });
    })();
// --- section:tree-seen ---
    // ツリー表示: 実際に画面に届いたレスを覚えて一番大きい
    // やつを報告する。そうしたら表示された分ちょうどが既読に
    // なる — ChMate の既読の付け方や。ツリー表示のサーバー側
    // 書き戻しはわざと既読位置に触らへん (レスが並び替わっとる
    // ときは開くことは読むことやない); 代わりに進めるのが
    // このスクリプトで、JavaScript が無かったら前と同じく
    // 何も進まへん。ツリー順では表示番号は連続せえへんけど、
    // 既読位置は1つの数字やから、報告された最大値がそこまでの
    // 全部を代表する — ChMate がやるのと同じ数値位置の
    // トレードオフや。報告は pagehide と ページが隠れたとき
    // (モバイルブラウザが遷移時に保証するパスや) に、スクロール
    // 中は間引いて、sendBeacon と keepalive fetch の両方で出る
    // から、ページを離れるのがブロックされることはあらへんで
    (() => {
      if (!('IntersectionObserver' in window)) { return; }
      const threadURL = new URLSearchParams(window.location.search).get('url');
      if (!threadURL) { return; }
      let maxSeen = 0;
      let dirty = false;
      let timer = null;
      const report = () => {
        if (!dirty || maxSeen <= 0) { return; }
        dirty = false;
        const csrfMatch = document.cookie.match(/(?:^|; )nanjsync_csrf=([^;]*)/);
        const params = new URLSearchParams({ url: threadURL, seen: String(maxSeen), csrf: csrfMatch ? decodeURIComponent(csrfMatch[1]) : '' });
        // iOS Chrome (WKWebView) では pagehide 時の sendBeacon が
        // 届かへんことがあるから、keepalive fetch も一緒に送るで。
        // /threads/viewed は最大値マージで冪等やから二重送信は無害や。
        if (navigator.sendBeacon) { navigator.sendBeacon('/threads/viewed', params); }
        if (window.fetch) {
          window.fetch('/threads/viewed', { method: 'POST', body: params, keepalive: true }).catch(() => {});
        }
      };
      const schedule = () => {
        if (timer !== null) { return; }
        timer = window.setTimeout(() => { timer = null; report(); }, 3000);
      };
      const noteSeen = (el) => {
        const n = parseInt(el.id.replace('res', ''), 10);
        if (!isNaN(n) && n > maxSeen) {
          maxSeen = n;
          dirty = true;
          schedule();
        }
      };
      const readCSSPx = (name) => {
        const raw = window.getComputedStyle(document.documentElement).getPropertyValue(name);
        const parsed = parseFloat(raw);
        return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
      };
      const readToolbarHeight = () => Math.ceil(readCSSPx('--app-header-height') + readCSSPx('--toolbar-height'));
      const posts = document.querySelectorAll('article.post[id^="res"]');
      let observer = null;
      let observedTopMargin = -1;
      // 固定帯の下に隠れただけのレスを既読に数えへんよう、観測範囲の
      // 上端から --toolbar-height を差し引いて observer を組むで。
      const rebuildObserver = () => {
        const topMargin = readToolbarHeight();
        if (observer && topMargin === observedTopMargin) { return; }
        if (observer) { observer.disconnect(); }
        observedTopMargin = topMargin;
        observer = new IntersectionObserver((entries) => {
          for (const entry of entries) {
            if (entry.isIntersecting) { noteSeen(entry.target); }
          }
        }, { rootMargin: (-topMargin) + 'px 0px 0px 0px' });
        posts.forEach((el) => observer.observe(el));
      };
      rebuildObserver();
      window.addEventListener('nanjsync:toolbar-resize', rebuildObserver);
      // 戻るボタン (や任意の遷移) で離れると pagehide が発火
      // して、sendBeacon はページのアンロード中でも届く —
      // その時点までの読みが報告されるで
      window.addEventListener('pagehide', report);
      document.addEventListener('visibilitychange', () => {
        if (document.visibilityState === 'hidden') { report(); }
      });
      // 戻るボタンで戻ってくると、このページは戻る/進む
      // キャッシュからスクリプト状態 (maxSeen、observer) が
      // そのままで復元される — 追跡はそのまま再開や。けど
      // フリーズ前に間引かれた報告がまだ保留中かもしれんし、
      // 復元されたスクロール位置が画面にあるものの真実の
      // 出所や: それに対して見えるレスを再確認して、保留中の
      // もんを全部流すで
      window.addEventListener('pageshow', (event) => {
        if (!event.persisted) { return; }
        const topOffset = readToolbarHeight();
        posts.forEach((el) => {
          const rect = el.getBoundingClientRect();
          if (rect.bottom > topOffset && rect.top < window.innerHeight) { noteSeen(el); }
        });
        if (timer !== null) { window.clearTimeout(timer); timer = null; }
        report();
      });
    })();
// --- section:anchor-popup ---
    // アンカー先ポップアップ: 本文中の >>N をタップ/クリックした際、
    // 参照先の article#resN を複製し、アンカー要素の隣に文書座標
    // （position: absolute）で配置してスクロールに追従させる。複製側では
    // id を除去してページ内唯一性と既読追跡を保ち、対話要素も表示専用に
    // 無効化する（動作するのはポップアップ内の >>N と「そのレスへ移動」のみ）。
    (() => {
      const popup = document.getElementById('anchor-popup');
      const numEl = document.getElementById('anchor-popup-num');
      const jumpEl = document.getElementById('anchor-popup-jump');
      const closeBtn = document.getElementById('anchor-popup-close');
      const bodyEl = document.getElementById('anchor-popup-body');
      if (!popup || !numEl || !jumpEl || !closeBtn || !bodyEl) { return; }

      const EDGE_MARGIN = 8;
      const ANCHOR_GAP = 4;
      let activeAnchor = null;
      let lastPlacement = 'below';
      let lastViewportWidth = 0;

      const readViewport = () => {
        const docEl = document.documentElement;
        const clientW = docEl ? docEl.clientWidth : 0;
        const clientH = docEl ? docEl.clientHeight : 0;
        const innerW = window.innerWidth || 0;
        const innerH = window.innerHeight || 0;
        const vw = clientW > 0 ? clientW : innerW;
        const vh = (clientH > 0 && innerH > 0) ? Math.min(clientH, innerH) : (innerH || clientH);
        const scrollX = window.scrollX !== undefined ? window.scrollX : (window.pageXOffset || 0);
        const scrollY = window.scrollY !== undefined ? window.scrollY : (window.pageYOffset || 0);
        return { vw, vh, scrollX, scrollY };
      };

      const computePopupPosition = (anchorRect, popupRect, vp, clampVertical) => {
        let viewLeft = anchorRect.left;
        const maxViewLeft = Math.max(EDGE_MARGIN, vp.vw - EDGE_MARGIN - popupRect.width);
        if (viewLeft > maxViewLeft) { viewLeft = maxViewLeft; }
        if (viewLeft < EDGE_MARGIN) { viewLeft = EDGE_MARGIN; }

        const belowTop = anchorRect.bottom + ANCHOR_GAP;
        const aboveTop = anchorRect.top - ANCHOR_GAP - popupRect.height;
        let placement = lastPlacement;
        let viewTop = placement === 'above' ? aboveTop : belowTop;

        if (clampVertical) {
          const spaceBelow = (vp.vh - EDGE_MARGIN) - belowTop;
          const spaceAbove = (anchorRect.top - ANCHOR_GAP) - EDGE_MARGIN;
          if (spaceBelow >= popupRect.height || (spaceAbove < popupRect.height && spaceBelow >= spaceAbove)) {
            placement = 'below';
            viewTop = belowTop;
          } else {
            placement = 'above';
            viewTop = aboveTop;
          }
          const maxViewTop = Math.max(EDGE_MARGIN, vp.vh - EDGE_MARGIN - popupRect.height);
          if (viewTop > maxViewTop) { viewTop = maxViewTop; }
          if (viewTop < EDGE_MARGIN) { viewTop = EDGE_MARGIN; }
        }

        return {
          left: vp.scrollX + viewLeft,
          top: vp.scrollY + viewTop,
          placement,
        };
      };

      const positionPopup = (fallbackRect, clampVertical) => {
        // 内容表示前の旧座標でスクロールバーが増減するのを避けるため、仮配置して表示後に実寸とビューポート幅を再読する。
        const vp0 = readViewport();
        popup.style.maxWidth = Math.max(0, vp0.vw - EDGE_MARGIN * 2) + 'px';
        popup.style.left = vp0.scrollX + 'px';
        popup.style.top = vp0.scrollY + 'px';
        if (popup.hidden) { popup.hidden = false; }

        const vp = readViewport();
        if (vp.vw !== vp0.vw) {
          popup.style.maxWidth = Math.max(0, vp.vw - EDGE_MARGIN * 2) + 'px';
        }
        const anchorRect = (activeAnchor && activeAnchor.isConnected) ? activeAnchor.getBoundingClientRect() : fallbackRect;
        const popupRect = popup.getBoundingClientRect();
        const pos = computePopupPosition(anchorRect, popupRect, vp, clampVertical);
        lastPlacement = pos.placement;
        lastViewportWidth = vp.vw;
        popup.style.left = pos.left + 'px';
        popup.style.top = pos.top + 'px';
      };

      const close = () => {
        popup.hidden = true;
        bodyEl.textContent = '';
        popup.style.top = '';
        popup.style.left = '';
        popup.style.maxWidth = '';
        activeAnchor = null;
        lastPlacement = 'below';
        lastViewportWidth = 0;
      };

      const sanitizeClone = (source) => {
        const clone = source.cloneNode(true);
        clone.removeAttribute('id');
        clone.removeAttribute('data-depth');
        clone.classList.remove('context');
        clone.querySelectorAll('[id]').forEach((el) => el.removeAttribute('id'));

        if (clone.classList.contains('aboon')) {
          clone.querySelectorAll('.aboon-content').forEach((el) => el.remove());
          const toggle = clone.querySelector('.aboon-toggle');
          if (toggle) { toggle.textContent = 'あぼーんやで'; }
        }

        clone.querySelectorAll('button').forEach((btn) => {
          const span = document.createElement('span');
          span.className = btn.className;
          span.textContent = btn.textContent;
          btn.replaceWith(span);
        });

        clone.querySelectorAll('a').forEach((a) => {
          const href = a.getAttribute('href') || '';
          if (/^#res\d+$/.test(href)) { return; }
          a.removeAttribute('href');
          a.removeAttribute('target');
          a.removeAttribute('rel');
          a.setAttribute('aria-disabled', 'true');
        });

        clone.querySelectorAll('img.thumb').forEach((img) => {
          img.removeAttribute('data-full');
        });

        return clone;
      };

      const open = (num, triggerLink) => {
        const source = document.querySelector('main.shell article.post#res' + num);
        if (!source) { return false; }
        const inPopup = Boolean(triggerLink && triggerLink.closest('#anchor-popup'));
        const fallbackRect = triggerLink
          ? triggerLink.getBoundingClientRect()
          : { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 };
        if (!inPopup && triggerLink) {
          activeAnchor = triggerLink;
        }
        const rp = document.getElementById('reply-popup');
        if (rp) { rp.hidden = true; }
        numEl.textContent = num;
        jumpEl.setAttribute('href', '#res' + num);
        bodyEl.textContent = '';
        bodyEl.appendChild(sanitizeClone(source));
        positionPopup(fallbackRect, true);
        bodyEl.scrollTop = 0;
        return true;
      };

      closeBtn.addEventListener('click', close);
      jumpEl.addEventListener('click', close);

      document.addEventListener('click', (event) => {
        const link = event.target.closest('.post-body a[href^="#res"]');
        if (link) {
          const href = link.getAttribute('href') || '';
          const m = href.match(/^#res(\d+)$/);
          if (m && open(m[1], link)) {
            event.preventDefault();
            return;
          }
          close();
          return;
        }
        if (!event.target.closest('#anchor-popup')) { close(); }
      });

      document.addEventListener('keydown', (event) => {
        if (event.key === 'Escape') { close(); }
      });

      window.addEventListener('resize', () => {
        if (popup.hidden || !activeAnchor || !activeAnchor.isConnected) { return; }
        const vp = readViewport();
        if (vp.vw === lastViewportWidth) { return; }
        const ar = activeAnchor.getBoundingClientRect();
        const inView = ar.bottom >= 0 && ar.top <= vp.vh;
        positionPopup(ar, inView);
      });
    })();
// --- section:bfcache ---
    // 戻るボタンで bfcache から復元されたとき、設定で変えたテーマと
    // フォントサイズを描き直すで (M1 案 B-1)。スレ画面はわざと
    // no-store にしてへんから、復元された HTML は古いテーマのまま
    // なんや。ツリー表示の条件の中やなく無条件に置くで：通常表示でも
    // 効かせなあかんからな。fetch が失敗したら古いまま（エラー表示なし）。
    // テーマは保存値 (auto 含む) をそのまま data-theme に入れるんや：
    // 実効値に解決したら auto の端末追従が死ぬからな。
    (() => {
      window.addEventListener('pageshow', (event) => {
        if (!event.persisted) { return; }
        fetch('/settings/theme', { cache: 'no-store' }).then((res) => {
          if (!res.ok) { return null; }
          return res.json();
        }).then((data) => {
          if (!data) { return; }
          if (data.theme) { document.documentElement.setAttribute('data-theme', data.theme); }
          const style = document.getElementById('font-scale-style');
          if (style && data.font_size_percent) {
            style.textContent = 'html { font-size: ' + data.font_size_percent + '%; }';
          }
        }).catch(() => {});
      });
    })();
