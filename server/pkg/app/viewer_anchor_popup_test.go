package app

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/config"
)

func TestViewerAnchorPopupMarkupAndScript(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	srv.setPosterForTest(&stubPoster{})
	seedPostingThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+postableThreadURL)
	for _, want := range []string{
		`id="anchor-popup"`,
		`id="anchor-popup-num"`,
		`id="anchor-popup-jump"`,
		`id="anchor-popup-close"`,
		`id="anchor-popup-body"`,
		`そのレスへ移動`,
		`removeAttribute('id')`,
		`removeAttribute('data-full')`,
		`.aboon-content`,
		`aria-disabled`,
		`event.key === 'Escape'`,
		`document.getElementById('reply-popup')`,
		`document.getElementById('anchor-popup')`,
		`closest('#anchor-popup-body')`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("viewer missing anchor popup marker %q", want)
		}
	}

	idx := strings.Index(body, ".anchor-popup {")
	if idx < 0 {
		t.Fatal("missing .anchor-popup CSS rule")
	}
	rule := body[idx:]
	rule = rule[:strings.Index(rule, "}")]
	for _, want := range []string{
		"position: absolute",
		"top: 0",
		"left: 0",
		"z-index: 20",
		"width: min(640px, calc(100vw - 16px))",
		"max-width: calc(100vw - 16px)",
		"max-height: min(55vh, 420px)",
		"border-radius: 0",
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("anchor popup CSS rule missing %q: %s", want, rule)
		}
	}
	for _, banned := range []string{"position: fixed", "bottom: 72px", "translateX(-50%)"} {
		if strings.Contains(rule, banned) {
			t.Errorf("anchor popup CSS rule must not contain %q: %s", banned, rule)
		}
	}
}

func TestViewerAnchorPopupPositioningLogic(t *testing.T) {
	sections := parseNamedSections(viewerJS)
	script, ok := sections["anchor-popup"]
	if !ok {
		t.Fatal("missing anchor-popup section in viewerJS")
	}
	if strings.Contains(script, "addEventListener('scroll'") || strings.Contains(script, `addEventListener("scroll"`) {
		t.Fatal("anchor-popup script must not attach a scroll listener")
	}

	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}

	harness := `
const assert = require('assert');

class FakeClassList {
  constructor(initial = []) { this.set = new Set(initial); }
  contains(c) { return this.set.has(c); }
  add(c) { this.set.add(c); }
  remove(c) { this.set.delete(c); }
}

class FakeEl {
  constructor(tag = 'div', attrs = {}, classes = []) {
    this.tagName = tag.toUpperCase();
    this.attrs = { ...attrs };
    this.classList = new FakeClassList(classes);
    this.style = { top: '', left: '', maxWidth: '' };
    this.hidden = false;
    this.children = [];
    this.parent = null;
    this.textContentValue = '';
    this.scrollTop = 0;
    this.listeners = {};
    this.rect = { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 };
    this.connected = true;
    this.onGetRect = null;
  }
  get isConnected() {
    let cur = this;
    while (cur) {
      if (!cur.connected) return false;
      cur = cur.parent;
    }
    return true;
  }
  get textContent() { return this.textContentValue; }
  set textContent(v) {
    this.textContentValue = String(v);
    if (v === '') {
      for (const ch of this.children) {
        ch.parent = null;
        ch.connected = false;
      }
      this.children = [];
    }
  }
  get id() { return this.attrs.id || ''; }
  get className() { return Array.from(this.classList.set).join(' '); }
  set className(v) { this.classList = new FakeClassList(String(v).split(/\s+/).filter(Boolean)); }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; }
  removeAttribute(k) { delete this.attrs[k]; }
  appendChild(child) {
    child.parent = this;
    child.connected = true;
    this.children.push(child);
    return child;
  }
  replaceWith(other) {
    if (!this.parent) return;
    const idx = this.parent.children.indexOf(this);
    if (idx >= 0) {
      other.parent = this.parent;
      other.connected = true;
      this.parent.children[idx] = other;
      this.parent = null;
      this.connected = false;
    }
  }
  remove() {
    if (!this.parent) return;
    this.parent.children = this.parent.children.filter((c) => c !== this);
    this.parent = null;
    this.connected = false;
  }
  cloneNode(deep) {
    const c = new FakeEl(this.tagName, this.attrs, Array.from(this.classList.set));
    c.textContentValue = this.textContentValue;
    c.rect = { ...this.rect };
    c.onGetRect = this.onGetRect;
    if (deep) {
      for (const ch of this.children) {
        c.appendChild(ch.cloneNode(true));
      }
    }
    return c;
  }
  addEventListener(type, fn) {
    if (!this.listeners[type]) this.listeners[type] = [];
    this.listeners[type].push(fn);
  }
  dispatch(type, event = {}) {
    for (const fn of (this.listeners[type] || [])) fn(event);
  }
  matchesSelector(sel) {
    if (sel === '#anchor-popup') return this.attrs.id === 'anchor-popup';
    if (sel === '#anchor-popup-body') return this.attrs.id === 'anchor-popup-body';
    if (sel === '[id]') return Boolean(this.attrs.id);
    if (sel === '.aboon-content') return this.classList.contains('aboon-content');
    if (sel === '.aboon-toggle') return this.classList.contains('aboon-toggle');
    if (sel === 'button') return this.tagName === 'BUTTON';
    if (sel === 'a') return this.tagName === 'A';
    if (sel === 'img.thumb') return this.tagName === 'IMG' && this.classList.contains('thumb');
    if (sel === '.post-body a[href^="#res"]') {
      const href = this.attrs.href || '';
      if (this.tagName !== 'A' || !href.startsWith('#res')) return false;
      let cur = this.parent;
      while (cur) {
        if (cur.classList.contains('post-body')) return true;
        cur = cur.parent;
      }
      return false;
    }
    return false;
  }
  closest(sel) {
    let cur = this;
    while (cur) {
      if (cur.matchesSelector(sel)) return cur;
      cur = cur.parent;
    }
    return null;
  }
  querySelectorAll(sel) {
    const out = [];
    const walk = (el) => {
      for (const ch of el.children) {
        if (ch.matchesSelector(sel)) out.push(ch);
        walk(ch);
      }
    };
    walk(this);
    return out;
  }
  querySelector(sel) {
    return this.querySelectorAll(sel)[0] || null;
  }
  getBoundingClientRect() {
    return this.onGetRect ? this.onGetRect(this) : { ...this.rect };
  }
}

const byId = {};
const register = (el) => {
  if (el.attrs.id) byId[el.attrs.id] = el;
  return el;
};

const popup = register(new FakeEl('div', { id: 'anchor-popup' }, ['anchor-popup']));
popup.hidden = true;
let popupHeight = 160;
let popupWidth = 360;
popup.onGetRect = () => {
  if (popup.hidden) return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 };
  const maxW = popup.style.maxWidth ? parseFloat(popup.style.maxWidth) : popupWidth;
  const w = Math.min(popupWidth, maxW);
  return { top: 0, bottom: popupHeight, left: 0, right: w, width: w, height: popupHeight };
};
const numEl = register(new FakeEl('span', { id: 'anchor-popup-num' }));
const jumpEl = register(new FakeEl('a', { id: 'anchor-popup-jump', href: '#' }));
const closeBtn = register(new FakeEl('button', { id: 'anchor-popup-close' }));
const bodyEl = register(new FakeEl('div', { id: 'anchor-popup-body' }, ['anchor-popup-body']));
popup.appendChild(numEl);
popup.appendChild(jumpEl);
popup.appendChild(closeBtn);
popup.appendChild(bodyEl);

const replyPopup = register(new FakeEl('div', { id: 'reply-popup' }, ['reply-popup']));
replyPopup.hidden = true;
let replyPopupShiftY = 0;

const sources = {};
const makeSource = (num, { aboon = false, innerHref = '', extHref = '', hasButton = false, hasThumb = false } = {}) => {
  const art = new FakeEl('article', { id: 'res' + num, 'data-depth': '2' }, aboon ? ['post', 'aboon', 'context'] : ['post', 'context']);
  if (aboon) {
    const toggle = new FakeEl('button', { id: 'tog' + num }, ['aboon-toggle']);
    toggle.textContent = '隠すで';
    art.appendChild(toggle);
    const ac = new FakeEl('div', { id: 'ac' + num }, ['aboon-content']);
    ac.appendChild(new FakeEl('span', { id: 'secret' + num }));
    art.appendChild(ac);
  }
  const body = new FakeEl('div', { id: 'pb' + num }, ['post-body']);
  if (innerHref) {
    const a = new FakeEl('a', { id: 'in' + num, href: innerHref });
    a.textContent = '>>' + innerHref.replace('#res', '');
    a.rect = { top: 600, bottom: 618, left: 20, right: 60, width: 40, height: 18 };
    body.appendChild(a);
  }
  if (extHref) {
    body.appendChild(new FakeEl('a', { id: 'ext' + num, href: extHref, target: '_blank', rel: 'noopener' }));
  }
  if (hasButton) {
    const b = new FakeEl('button', { id: 'btn' + num }, ['num']);
    b.textContent = String(num);
    body.appendChild(b);
  }
  if (hasThumb) {
    body.appendChild(new FakeEl('img', { id: 'img' + num, 'data-full': 'https://example.com/full.jpg' }, ['thumb']));
  }
  art.appendChild(body);
  sources[String(num)] = art;
  return art;
};

makeSource(1, { extHref: 'https://example.com/', hasButton: true, hasThumb: true });
makeSource(2, { innerHref: '#res1' });
makeSource(3, { aboon: true });
makeSource(4, {});

const docListeners = {};
const winListeners = {};
const docEl = { clientWidth: 800, clientHeight: 600 };
global.window = {
  innerWidth: 800,
  innerHeight: 600,
  scrollX: 0,
  scrollY: 100,
  addEventListener(type, fn) {
    if (!winListeners[type]) winListeners[type] = [];
    winListeners[type].push(fn);
  },
  dispatch(type, ev = {}) {
    for (const fn of (winListeners[type] || [])) fn(ev);
  },
};
global.document = {
  documentElement: docEl,
  getElementById(id) { return byId[id] || null; },
  createElement(tag) { return new FakeEl(tag); },
  querySelector(sel) {
    const m = sel.match(/^main\.shell article\.post#res(\d+)$/);
    if (m) return sources[m[1]] || null;
    return null;
  },
  addEventListener(type, fn) {
    if (!docListeners[type]) docListeners[type] = [];
    docListeners[type].push(fn);
  },
  dispatch(type, ev = {}) {
    for (const fn of (docListeners[type] || [])) fn(ev);
  },
};

const makeThreadAnchor = (href, rect) => {
  const body = new FakeEl('div', {}, ['post-body']);
  const a = new FakeEl('a', { href });
  a.rect = rect;
  a.onGetRect = () => {
    const dy = replyPopup.hidden ? 0 : replyPopupShiftY;
    return {
      top: a.rect.top + dy,
      bottom: a.rect.bottom + dy,
      left: a.rect.left,
      right: a.rect.right,
      width: a.rect.width,
      height: a.rect.height,
    };
  };
  body.appendChild(a);
  return a;
};

const clickTarget = (target) => {
  let prevented = false;
  document.dispatch('click', {
    target,
    preventDefault() { prevented = true; },
  });
  return prevented;
};

` + script + `

// 1. Top anchor places directly below, aligned left, with scrollY added.
docEl.clientWidth = 800; docEl.clientHeight = 600;
window.innerWidth = 800; window.innerHeight = 600; window.scrollX = 0; window.scrollY = 100;
popupWidth = 360; popupHeight = 140;
const topAnchor = makeThreadAnchor('#res1', { top: 80, bottom: 98, left: 40, right: 80, width: 40, height: 18 });
assert.strictEqual(clickTarget(topAnchor), true);
assert.strictEqual(popup.hidden, false);
assert.strictEqual(numEl.textContent, '1');
assert.strictEqual(jumpEl.getAttribute('href'), '#res1');
assert.strictEqual(popup.style.top, '202px'); // scrollY(100) + bottom(98) + gap(4)
assert.strictEqual(popup.style.left, '40px');
assert.strictEqual(popup.style.maxWidth, '784px');

// Verify sanitizeClone preserved.
const cloned = bodyEl.children[0];
assert.strictEqual(cloned.getAttribute('id'), null);
assert.strictEqual(cloned.getAttribute('data-depth'), null);
assert.strictEqual(cloned.classList.contains('context'), false);
assert.strictEqual(cloned.querySelectorAll('[id]').length, 0);
assert.strictEqual(cloned.querySelectorAll('button').length, 0);
const disabledLink = cloned.querySelector('a');
assert.strictEqual(disabledLink.getAttribute('href'), null);
assert.strictEqual(disabledLink.getAttribute('target'), null);
assert.strictEqual(disabledLink.getAttribute('rel'), null);
assert.strictEqual(disabledLink.getAttribute('aria-disabled'), 'true');
const thumbImg = cloned.querySelector('img.thumb');
assert.strictEqual(thumbImg.getAttribute('data-full'), null);

// 2. Bottom anchor flips above.
popupHeight = 140;
const bottomAnchor = makeThreadAnchor('#res1', { top: 520, bottom: 538, left: 50, right: 90, width: 40, height: 18 });
clickTarget(bottomAnchor);
assert.strictEqual(popup.style.top, '476px'); // 100 + 520 - 4 - 140
assert.strictEqual(popup.style.left, '50px');

// 3a. Tall popup with anchor in upper half picks below and clamps to bottom margin.
popupHeight = 420;
const upperMidAnchor = makeThreadAnchor('#res4', { top: 220, bottom: 238, left: 20, right: 60, width: 40, height: 18 });
clickTarget(upperMidAnchor);
assert.strictEqual(popup.style.top, '272px'); // 100 + (600 - 8 - 420)

// 3b. Tall popup with anchor in lower half picks above and clamps to top margin.
const lowerMidAnchor = makeThreadAnchor('#res4', { top: 380, bottom: 398, left: 20, right: 60, width: 40, height: 18 });
clickTarget(lowerMidAnchor);
assert.strictEqual(popup.style.top, '108px'); // 100 + 8

// 4a. Right-side anchor clamps left so popup stays 8px inside right edge.
popupWidth = 360; popupHeight = 140;
const rightAnchor = makeThreadAnchor('#res1', { top: 80, bottom: 98, left: 700, right: 740, width: 40, height: 18 });
clickTarget(rightAnchor);
assert.strictEqual(popup.style.left, '432px'); // 800 - 8 - 360

// 4b. Left-edge anchor clamps to 8px.
const leftAnchor = makeThreadAnchor('#res1', { top: 80, bottom: 98, left: 2, right: 42, width: 40, height: 18 });
clickTarget(leftAnchor);
assert.strictEqual(popup.style.left, '8px');

// 4c. 375px mobile viewport (overlay scrollbar: clientWidth === innerWidth === 375).
docEl.clientWidth = 375; window.innerWidth = 375; window.scrollX = 0; window.scrollY = 0;
popupWidth = 359; popupHeight = 140;
const mobAnchor = makeThreadAnchor('#res1', { top: 100, bottom: 118, left: 100, right: 140, width: 40, height: 18 });
clickTarget(mobAnchor);
assert.strictEqual(popup.style.maxWidth, '359px');
assert.strictEqual(popup.style.left, '8px');

// 4d. Classic vertical scrollbar (innerWidth=375, clientWidth=360) caps maxWidth to 344px,
// and non-zero scrollX is added to document-coordinate left.
docEl.clientWidth = 360; window.innerWidth = 375; window.scrollX = 24;
popupWidth = 640;
clickTarget(mobAnchor);
assert.strictEqual(popup.style.maxWidth, '344px');
assert.strictEqual(popup.style.left, '32px'); // scrollX(24) + margin(8)
window.scrollX = 0;

// 5. Re-attaching to res2 and chained click on >>1 inside popup keeps activeAnchor at thread anchor
// and flips above when the chained target is taller than remaining bottom space.
docEl.clientWidth = 800; docEl.clientHeight = 600; window.innerWidth = 800; window.innerHeight = 600; window.scrollY = 0;
popupWidth = 360; popupHeight = 140;
const threadAnchor2 = makeThreadAnchor('#res2', { top: 380, bottom: 398, left: 60, right: 100, width: 40, height: 18 });
clickTarget(threadAnchor2);
assert.strictEqual(numEl.textContent, '2');
assert.strictEqual(popup.style.top, '402px'); // fits below (398 + 4 + 140 <= 592)
assert.strictEqual(popup.style.left, '60px');
const innerLink = bodyEl.children[0].querySelector('a');
assert.ok(innerLink && innerLink.getAttribute('href') === '#res1');
popupHeight = 220; // now bottom overflows (398 + 4 + 220 > 592), must flip above threadAnchor2
clickTarget(innerLink);
assert.strictEqual(numEl.textContent, '1');
assert.strictEqual(popup.style.top, '156px'); // 380 - 4 - 220, not anchored to innerLink.rect.top(600)
assert.strictEqual(popup.style.left, '60px');

// 6. Hiding in-flow #reply-popup before measurement uses post-collapse anchor coordinates.
replyPopup.hidden = false;
replyPopupShiftY = 90;
const shiftedAnchor = makeThreadAnchor('#res1', { top: 100, bottom: 118, left: 30, right: 70, width: 40, height: 18 });
popupHeight = 120;
clickTarget(shiftedAnchor);
assert.strictEqual(replyPopup.hidden, true);
assert.strictEqual(popup.style.top, '122px'); // post-collapse bottom(118) + 4, not 212px

// 7. Scroll and height-only resize do not close or move popup; width resize re-clamps.
const prevTop = popup.style.top;
const prevLeft = popup.style.left;
window.scrollY = 250;
window.dispatch('scroll');
assert.strictEqual(popup.hidden, false);
assert.strictEqual(popup.style.top, prevTop);
assert.strictEqual(popup.style.left, prevLeft);
docEl.clientHeight = 520; window.innerHeight = 520;
window.dispatch('resize');
assert.strictEqual(popup.hidden, false);
assert.strictEqual(popup.style.top, prevTop);
assert.strictEqual(popup.style.left, prevLeft);
// Simulate width change to 300px: popupWidth(360) capped to 284px, left clamped to 8px.
docEl.clientWidth = 300; window.innerWidth = 300;
shiftedAnchor.rect = { top: -150, bottom: -132, left: 200, right: 240, width: 40, height: 18 };
window.dispatch('resize');
assert.strictEqual(popup.style.maxWidth, '284px');
assert.strictEqual(popup.style.left, '8px');
// Off-screen anchor preserves relative vertical placement (not clamped back into viewport).
assert.strictEqual(popup.style.top, '122px'); // 250 + (-132) + 4

// 8. inView width resize re-evaluates vertical flip.
docEl.clientWidth = 700; docEl.clientHeight = 500; window.innerWidth = 700; window.innerHeight = 500; window.scrollY = 0;
popupWidth = 360; popupHeight = 160;
const inViewAnchor = makeThreadAnchor('#res1', { top: 280, bottom: 298, left: 40, right: 80, width: 40, height: 18 });
clickTarget(inViewAnchor);
assert.strictEqual(popup.style.top, '302px'); // fits below (298 + 4 + 160 <= 492)
docEl.clientWidth = 500; docEl.clientHeight = 400; window.innerWidth = 500; window.innerHeight = 400;
window.dispatch('resize');
assert.strictEqual(popup.style.top, '116px'); // flipped above (280 - 4 - 160)

// 9. Aboon clone strips .aboon-content and resets toggle label; close paths reset inline styles.
docEl.clientWidth = 800; docEl.clientHeight = 600; window.innerWidth = 800; window.innerHeight = 600; window.scrollY = 0;
const aboonAnchor = makeThreadAnchor('#res3', { top: 50, bottom: 68, left: 20, right: 60, width: 40, height: 18 });
const assertClosedReset = () => {
  assert.strictEqual(popup.hidden, true);
  assert.strictEqual(popup.style.top, '');
  assert.strictEqual(popup.style.left, '');
  assert.strictEqual(popup.style.maxWidth, '');
};
clickTarget(aboonAnchor);
assert.strictEqual(bodyEl.children[0].querySelectorAll('.aboon-content').length, 0);
assert.strictEqual(bodyEl.children[0].querySelector('.aboon-toggle').textContent, 'あぼーんやで');
document.dispatch('keydown', { key: 'Escape' });
assertClosedReset();
clickTarget(aboonAnchor);
closeBtn.dispatch('click');
assertClosedReset();
clickTarget(aboonAnchor);
jumpEl.dispatch('click');
assertClosedReset();
clickTarget(aboonAnchor);
clickTarget(new FakeEl('div')); // outside click
assertClosedReset();
clickTarget(aboonAnchor);
const missingAnchor = makeThreadAnchor('#res999', { top: 50, bottom: 68, left: 20, right: 60, width: 40, height: 18 });
clickTarget(missingAnchor);
assertClosedReset();

console.log('OK');
`

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nodePath, "-e", harness)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node positioning test failed: %v\noutput: %s", err, string(out))
	}
	if strings.TrimSpace(string(out)) != "OK" {
		t.Fatalf("unexpected node output: %q", string(out))
	}
}

func TestViewerAnchorPopupWorksInNormalAndTreeViews(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	srv.setPosterForTest(&stubPoster{})
	seedPostingThread(t, srv)

	for _, path := range []string{
		"/thread?url=" + postableThreadURL,
		"/thread?url=" + postableThreadURL + "&view=tree",
	} {
		body := getThreadView(t, srv, path)
		if !strings.Contains(body, `id="anchor-popup"`) {
			t.Errorf("%s: missing anchor popup", path)
		}
		if !strings.Contains(body, `<a href="#res1">&gt;&gt;1</a>`) {
			t.Errorf("%s: body anchor link should remain #resN for fallback", path)
		}
		if strings.Count(body, `id="res1"`) != 1 {
			t.Errorf("%s: id=\"res1\" must remain unique, got %d", path, strings.Count(body, `id="res1"`))
		}
	}
}

func TestViewerAnchorPopupHaiThemeNoTeal(t *testing.T) {
	for _, want := range []string{
		`html[data-theme="hai"] .anchor-popup-bar a { color: #000000; background: #888888; }`,
		`html[data-theme="hai"] .anchor-popup-bar a:active { background: #888888; }`,
		`.anchor-popup-bar a { border-radius: 0; }`,
	} {
		if !strings.Contains(themeStyleHTML, want) {
			t.Errorf("themeStyleHTML missing %q", want)
		}
	}
}
