package app

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

// 上部ボタン・メッセージ統一（§4.1）: 役割ごとのベース規則が
// themeStyleHTML 断片に入っていることを確かめる。
// 既存テスト（theme_test.go 等）と同じ流儀で、断片を文字列で
// 確かめる。ベース規則は baseSel() で 4 テーマ分に展開され、
// 1 規則 = 1 行で出るため、行単位で「セレクタと本体が同じ行に
// ある」ことを見る。

func topbarRuleLines() []string {
	return strings.Split(themeStyleHTML, "\n")
}

// hasTopbarRule は、selector と body の両方を含む行があるかを返す。
func hasTopbarRule(selector, body string) bool {
	for _, line := range topbarRuleLines() {
		if strings.Contains(line, selector) && strings.Contains(line, body) {
			return true
		}
	}
	return false
}

// findTopbarLine は needle を含む最初の行の番号（0 始まり）を返す。
// 無ければ -1。
func findTopbarLine(needle string) int {
	for i, line := range topbarRuleLines() {
		if strings.Contains(line, needle) {
			return i
		}
	}
	return -1
}

// lineContainingAll は、parts をすべて含む行があるかを返す。
func lineContainingAll(parts ...string) bool {
	for _, line := range topbarRuleLines() {
		ok := true
		for _, p := range parts {
			if !strings.Contains(line, p) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestTopbarRoleStyles(t *testing.T) {
	// B 規則（§2.2.2）: 主操作はアクセント塗り＋ --on-accent 文字。
	// セレクタ一覧はダーク／灰の列挙規則がカバーしていたものと同一。
	bSelectors := []string{
		".save-button",
		"button.add",
		"form.post button",
		"form.confirm button",
		"form.stack button",
		"table.users button:not(.delete-button):not(.sub)",
	}
	const bBody = "background: var(--accent); color: var(--on-accent); border: 1px solid var(--accent); border-radius: 0; padding: 10px 18px; font-weight: 700; cursor: pointer; line-height: 1.5; min-height: calc(1.5em + 22px);"
	if !lineContainingAll(append(append([]string{}, bSelectors...), bBody)...) {
		t.Errorf("base B rule missing or incomplete: want one rule with selectors %v and body %q", bSelectors, bBody)
	}
	// B の hover（§2.2.2）: ライト／ダーク／auto は --accent-strong、
	// 灰だけ --accent で、B 対象セレクタ全体をカバーする。
	// 灰を --accent-strong にすると #FFFFFF（白地）になるため分ける。
	for _, theme := range []string{"light", "dark", "auto"} {
		for _, sel := range bSelectors {
			want := "html[data-theme=\"" + theme + "\"] " + sel + ":hover"
			if !hasTopbarRule(want, "background: var(--accent-strong);") {
				t.Errorf("B hover (light/dark/auto) missing %q with background: var(--accent-strong)", want)
			}
		}
	}
	for _, sel := range bSelectors {
		want := "html[data-theme=\"hai\"] " + sel + ":hover"
		if !hasTopbarRule(want, "background: var(--accent);") {
			t.Errorf("B hover (hai) missing %q with background: var(--accent)", want)
		}
		// 灰 hover が --accent-strong（白）になっていないこと。
		if hasTopbarRule(want, "background: var(--accent-strong);") {
			t.Errorf("B hover (hai) %q must not use var(--accent-strong) (white on hai)", want)
		}
	}

	// B' 規則（§2.2.3）: ユーザー管理の button.sub は補助操作として
	// 入力欄色の地・本文色・罫・基準 padding をベース側で定義する。
	if !hasTopbarRule("button.sub", "background: var(--input-bg); color: var(--ink); border: 1px solid var(--line); border-radius: 0; padding: 10px 14px; font-weight: 700; cursor: pointer; line-height: 1.5; min-height: calc(1.5em + 22px);") {
		t.Errorf("base B' rule for button.sub missing")
	}

	// B'' 規則（§2.2.4）: 破壊的操作は危険 tint 地・危険文字・1px 罫。
	if !hasTopbarRule(".delete-button", "background: var(--danger-bg); color: var(--danger); border: 1px solid var(--line); border-radius: 0; padding: 10px 14px; font-weight: 700; cursor: pointer; line-height: 1.5; min-height: calc(1.5em + 22px);") {
		t.Errorf("base B'' rule for .delete-button missing")
	}
	if !hasTopbarRule(".delete-button:hover", "background: var(--danger-bg);") {
		t.Errorf("base B'' hover rule for .delete-button missing")
	}

	// B''' 規則: ゴミ箱の「戻すで」は --restore-bg と 1px 罫。
	if !hasTopbarRule("button.restore", "background: var(--restore-bg); color: var(--ink); border: 1px solid var(--line); border-radius: 0; padding: 10px 14px; font-weight: 700; cursor: pointer; line-height: 1.5; min-height: calc(1.5em + 22px);") {
		t.Errorf("base B''' rule for button.restore missing")
	}

	// 通知バナー規則（WishList 49 続編）: .notice の枠・背景を .notice-state と
	// 同じ様式（外周 1px 線・左 4px アクセント罫・パネル地）に統一する。
	// 挿入位置は .notice -> .notice-state -> .warn（同詳細度の後勝ちで .warn が勝つ）。
	const noticeUnifiedBody = "margin: 0 0 20px; padding: 10px; border: 1px solid var(--line); border-left: 4px solid var(--accent); background: var(--panel); border-radius: 0;"
	if !hasTopbarRule(".notice {", noticeUnifiedBody) {
		t.Errorf("base .notice rule missing or not unified with .notice-state")
	}
	if hasTopbarRule(".notice {", "outset") || hasTopbarRule(".notice {", "var(--panel-light)") {
		t.Errorf("base .notice rule must not keep outset border or var(--panel-light)")
	}
	if !hasTopbarRule(".notice-state", noticeUnifiedBody) {
		t.Errorf("base .notice-state rule missing or incomplete")
	}
	const warnUnifiedBody = "border: 1px solid var(--line); border-left: 4px solid var(--danger); background: var(--danger-bg); border-radius: 0;"
	if !hasTopbarRule(".warn {", warnUnifiedBody) {
		t.Errorf("base .warn rule missing outer border, danger left border, or danger background")
	}
	noticeIdx := findTopbarLine(".notice {")
	stateIdx := findTopbarLine(".notice-state {")
	warnIdx := findTopbarLine(".warn {")
	if noticeIdx < 0 || stateIdx < 0 || warnIdx < 0 {
		t.Errorf("notice/notice-state/warn lines not all found: notice=%d state=%d warn=%d", noticeIdx, stateIdx, warnIdx)
	} else if !(noticeIdx < stateIdx && stateIdx < warnIdx) {
		t.Errorf("rule order must be .notice -> .notice-state -> .warn, got notice=%d state=%d warn=%d", noticeIdx, stateIdx, warnIdx)
	}

	// .sub / .meta（§2.4.3）: .sub は div.sub, p.sub に絞る
	// （button.sub に 0.85rem / muted が漏れないため）。
	if !lineContainingAll("div.sub", "p.sub", "margin: 0; color: var(--muted); font-size: 0.85rem;") {
		t.Errorf("base .sub rule (div.sub, p.sub) missing")
	}
	if !hasTopbarRule(".meta {", "color: var(--muted); font-size: 0.85rem;") {
		t.Errorf("base .meta rule missing")
	}

	// .user-line（§2.4.1）: ヒーローのユーザーバッジの塗りをやめた
	// 地なし・太字テキスト。
	if !hasTopbarRule(".user-line", "font-weight: 700; margin-bottom: 8px;") {
		t.Errorf("base .user-line rule missing")
	}

	// nav.links（§2.4.4）: 戻るリンクは --accent-strong の太字リンク。
	if !hasTopbarRule("nav.links", "display: flex; gap: 14px; flex-wrap: wrap; margin: 10px 0; font-size: 0.95rem;") {
		t.Errorf("base nav.links rule missing")
	}
	if !hasTopbarRule("nav.links a", "color: var(--accent-strong); font-weight: 700;") {
		t.Errorf("base nav.links a rule missing")
	}

	// .empty（§2.4.6, F）: 中央寄せ・muted・罫なし（border: 0 を含む）。
	if !hasTopbarRule(".empty", "padding: 40px 24px; text-align: center; color: var(--muted); border: 0;") {
		t.Errorf("base .empty rule missing")
	}

	// .badge（§2.5）: アクセント塗りをやめ、--panel-light 地・本文色の
	// 小さいバッジ（1px 8px / 0.78rem）に変える。
	if !hasTopbarRule(".badge", "background: var(--panel-light); color: var(--ink); padding: 1px 8px; font-size: 0.78rem; font-weight: 700; white-space: nowrap; border-radius: 0;") {
		t.Errorf("base .badge rule should be panel-light small badge")
	}
	if hasTopbarRule(".badge", "background: var(--accent);") {
		t.Errorf(".badge must not keep the accent fill")
	}

	// .new-chip（§2.5）: 変えない。アクセント塗りのまま。
	if !hasTopbarRule(".new-chip", "background: var(--accent); color: var(--on-accent); border-radius: 0;") {
		t.Errorf(".new-chip should keep the accent fill")
	}
}

func TestTopbarDeadRulesRemoved(t *testing.T) {
	// §4.1 の注記通り、strings.Contains のリテラル不在確認が
	// 使えない箇所があるため、正規表現で確かめる。
	// 旧 .delete-button（theme.go 旧 :281-282）は baseSel() 経由で
	// 展開されるため、計画書の旧い期待文字列は削除前でも断片に
	// 存在しない。展開後の形で「.delete-button の本体に
	// background: var(--input-bg) が残っていない」ことを見る。
	oldDelete := regexp.MustCompile(`\.delete-button\s*\{[^}]*background:\s*var\(--input-bg\)`)
	if oldDelete.MatchString(themeStyleHTML) {
		t.Errorf("old .delete-button rule (input-bg fill) still present")
	}
	oldDeleteHover := regexp.MustCompile(`\.delete-button:hover\s*\{[^}]*background:\s*var\(--input-bg\)`)
	if oldDeleteHover.MatchString(themeStyleHTML) {
		t.Errorf("old .delete-button:hover rule (input-bg fill) still present")
	}

	// --- ステップ2で削除する規則（§2.6.1） ---
	// リテラルで有効なもの（計画書 §4.1 の注記通り）は Contains で、
	// baseSel() / テーマ別 sel で展開されるものは展開後の断片・
	// 正規表現で確かめる。

	// a.edit-toggle（§2.4.1: 使う箇所がなくなる）はリテラルで有効。
	if strings.Contains(themeStyleHTML, "a.edit-toggle") {
		t.Errorf("a.edit-toggle rule still present")
	}
	// media query（ヒーロー右ブロックの左寄せ反転）は削除する。
	// ヒーローは常に左寄せ／縦積みになるため不要。
	if strings.Contains(themeStyleHTML, "@media (max-width: 960px)") {
		t.Errorf("@media (max-width: 960px) hero rule still present")
	}
	if strings.Contains(themeStyleHTML, ".hero > div:last-child") {
		t.Errorf(".hero > div:last-child rule still present")
	}
	// ダーク／灰の列挙規則（:115 / :145）: 展開後は各セレクタの前に
	// html[data-theme="…"] が挟まるため、省略記号入りのリテラルは
	// 使えない。展開後の断片（列挙の末尾）と正規表現で確かめる。
	if strings.Contains(themeStyleHTML, "form.stack button { color: #1c1815") {
		t.Errorf("dark enumeration rule (color: #1c1815) still present")
	}
	if strings.Contains(themeStyleHTML, "form.stack button { color: #000000") {
		t.Errorf("hai enumeration rule (color: #000000) still present")
	}
	darkEnum := regexp.MustCompile(`html\[data-theme="dark"\] \.save-button, html\[data-theme="dark"\] button\.add[^\n]*\{ color: #1c1815; \}`)
	if darkEnum.MatchString(themeStyleHTML) {
		t.Errorf("dark enumeration rule still present (expanded form)")
	}
	autoEnum := regexp.MustCompile(`html\[data-theme="auto"\] \.save-button, html\[data-theme="auto"\] button\.add[^\n]*\{ color: #1c1815; \}`)
	if autoEnum.MatchString(themeStyleHTML) {
		t.Errorf("auto (dark) enumeration rule still present (expanded form)")
	}
	haiEnum := regexp.MustCompile(`html\[data-theme="hai"\] \.save-button, html\[data-theme="hai"\] button\.add[^\n]*\{ color: #000000; \}`)
	if haiEnum.MatchString(themeStyleHTML) {
		t.Errorf("hai enumeration rule still present (expanded form)")
	}
	// ダーク .save-button 背景・hover（:120-121）: 単独セレクタの形で
	// 残っていないこと。ベース B 規則／B hover は複数セレクタの
	// 規則なので、この形には一致しない。
	darkSaveBg := regexp.MustCompile(`html\[data-theme="(dark|auto)"\] \.save-button \{ background: var\(--accent\); \}`)
	if darkSaveBg.MatchString(themeStyleHTML) {
		t.Errorf("dark .save-button background rule still present")
	}
	darkSaveHover := regexp.MustCompile(`html\[data-theme="(dark|auto)"\] \.save-button:hover \{ background: var\(--accent-strong\); \}`)
	if darkSaveHover.MatchString(themeStyleHTML) {
		t.Errorf("dark .save-button:hover rule still present")
	}
	// 灰 .save-button 上書き（:139-140）はリテラルで有効。
	if strings.Contains(themeStyleHTML, ".save-button { background: var(--input-bg)") {
		t.Errorf("hai .save-button overwrite (input-bg) still present")
	}
	if strings.Contains(themeStyleHTML, ".save-button:hover { background: var(--input-bg)") {
		t.Errorf("hai .save-button:hover overwrite (input-bg) still present")
	}
	// ダーク button.sub, button.restore（:104）の button.sub 部分だけ
	// 削除する。button.restore は残す。
	if strings.Contains(themeStyleHTML, "button.sub, html[data-theme=\"dark\"] button.restore") {
		t.Errorf("dark button.sub part of button.sub/button.restore rule still present")
	}
	if strings.Contains(themeStyleHTML, "button.sub, html[data-theme=\"auto\"] button.restore") {
		t.Errorf("auto button.sub part of button.sub/button.restore rule still present")
	}
	darkSubTint := regexp.MustCompile(`button\.sub[^\n]*rgba\(45, 212, 191, 0\.12\)`)
	if darkSubTint.MatchString(themeStyleHTML) {
		t.Errorf("dark button.sub tint background still present")
	}
	if strings.Contains(themeStyleHTML, "button.restore { background: rgba(45, 212, 191, 0.12); }") {
		t.Errorf("dark button.restore standalone override should be merged into --restore-bg")
	}
	if !strings.Contains(themeStyleHTML, "--restore-bg: rgba(45, 212, 191, 0.12);") {
		t.Errorf("dark --restore-bg variable should carry existing teal tint")
	}
	// 灰の既存 hover 規則（:146）は §2.2.2 の指示通り残す。
	if !strings.Contains(themeStyleHTML, "form.post button:hover") || !strings.Contains(themeStyleHTML, "button.add:hover { background: var(--accent); }") {
		t.Errorf("hai existing hover rule (form.post/form.confirm/button.add) should remain")
	}
}

// --- TestHaiDangerContrast 用のコントラスト計算ヘルパー（§4.1） ---
// 既存コードに contrast / luminance の実装はないため、テスト内に
// WCAG の定義通り新規実装する。

func parseHexColor(t *testing.T, s string) (float64, float64, float64) {
	t.Helper()
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		t.Fatalf("hex color %q: want 6 digits", s)
	}
	var vals [3]float64
	for i := 0; i < 3; i++ {
		var v int
		for _, c := range s[i*2 : i*2+2] {
			v *= 16
			switch {
			case c >= '0' && c <= '9':
				v += int(c - '0')
			case c >= 'a' && c <= 'f':
				v += int(c-'a') + 10
			case c >= 'A' && c <= 'F':
				v += int(c-'A') + 10
			default:
				t.Fatalf("hex color %q: bad digit %q", s, c)
			}
		}
		vals[i] = float64(v) / 255.0
	}
	return vals[0], vals[1], vals[2]
}

func linearChannel(c float64) float64 {
	if c <= 0.03928 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func relativeLuminance(t *testing.T, hex string) float64 {
	t.Helper()
	r, g, b := parseHexColor(t, hex)
	return 0.2126*linearChannel(r) + 0.7152*linearChannel(g) + 0.0722*linearChannel(b)
}

func contrastRatio(t *testing.T, fg, bg string) float64 {
	t.Helper()
	l1 := relativeLuminance(t, fg)
	l2 := relativeLuminance(t, bg)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func TestHaiDangerContrast(t *testing.T) {
	// 灰のパレット行から実際の --danger / --danger-bg を取り出す。
	// 値そのもの（§2.7: #8f1d12 / #f5c6c0）と、コントラスト比
	// 4.5:1 以上（§4.1）の両方を確かめる。値が旧いまま
	// （#000000 / #888888）でも黒 on 灰は偶然 4.5 を超えるため、
	// 比だけでは赤にならない — 値の確認が要る。
	var haiLine string
	for _, line := range topbarRuleLines() {
		if strings.Contains(line, `html[data-theme="hai"] {`) && strings.Contains(line, "--danger:") {
			haiLine = line
			break
		}
	}
	if haiLine == "" {
		t.Fatalf("hai palette line not found in theme fragment")
	}
	dangerRe := regexp.MustCompile(`--danger:\s*(#[0-9a-fA-F]{6});`)
	dangerBgRe := regexp.MustCompile(`--danger-bg:\s*(#[0-9a-fA-F]{6});`)
	dm := dangerRe.FindStringSubmatch(haiLine)
	bm := dangerBgRe.FindStringSubmatch(haiLine)
	if dm == nil || bm == nil {
		t.Fatalf("hai palette does not carry --danger / --danger-bg hex values: %q", haiLine)
	}
	danger, dangerBg := dm[1], bm[1]
	if !strings.EqualFold(danger, "#8f1d12") {
		t.Errorf("hai --danger = %s, want #8f1d12 (§2.7)", danger)
	}
	if !strings.EqualFold(dangerBg, "#f5c6c0") {
		t.Errorf("hai --danger-bg = %s, want #f5c6c0 (§2.7)", dangerBg)
	}
	if ratio := contrastRatio(t, danger, dangerBg); ratio < 4.5 {
		t.Errorf("hai danger contrast = %.2f:1, want >= 4.5:1 (%s on %s)", ratio, danger, dangerBg)
	}
}

// --- ステップ3 (§7): 一覧・未読の上部順序とヒーローのゴミ箱リンク ---

// TestTopbarOrder はページごとのサブテストに分けて書く
// （後続ステップで他ページ分を足す前提。§4.1・§7 ステップ3）。
// 一覧・未読の順序は §2.1 の実際の DOM 順序そのまま：
// ヒーロー → E 通知 (#admin-message) → 同期ログ → ソートバー。
// DOM の並べ替えはしない（§2.1 の注記）。
// E 通知の位置は .notice の出現位置ではなく id 付き要素で
// 特定する（§4.1 の注記）：id なしの「新着チェック中」表示も
// .notice に一致して区別が付かないため。
func TestTopbarOrder(t *testing.T) {
	assertOrder := func(t *testing.T, body string, markers []string) {
		t.Helper()
		pos := -1
		for _, marker := range markers {
			next := strings.Index(body[pos+1:], marker)
			if next < 0 {
				t.Fatalf("marker %q not found (in order) in page", marker)
			}
			pos += next + 1
		}
	}

	// 一覧・未読で共通のランドマーク。ヒーローとソートバーには
	// id がないため一意なマークアップで、同期ログは見出し文言で
	// 特定する。E 通知だけは上の注記の通り id で特定する。
	markers := []string{
		`<section class="hero">`,
		`id="admin-message"`,
		`最近の同期やで`,
		`<div class="sort-bar"`,
	}

	t.Run("list", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		code, _, body := doGet(t, srv, "/?message="+url.QueryEscape("保存したで"), srv.handleAdminPage)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		assertOrder(t, body, markers)
	})

	t.Run("unread", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		code, _, body := doGet(t, srv, "/?unread=1&message="+url.QueryEscape("保存したで"), srv.handleAdminPage)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		assertOrder(t, body, markers)
	})

	// ゴミ箱分（§4.1・§7 ステップ5）：nav.links → h1 → .sub →
	// .notice の順序。最後の .notice は、themeStyleHTML の CSS
	// 規則（.notice { … }）と区別するため、id 付き要素の
	// マークアップ全体で特定する（一覧分と同じ注記）。
	t.Run("trash", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		code, _, body := doGet(t, srv, "/trash?message="+url.QueryEscape("戻したで"), srv.handleTrashPage)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		assertOrder(t, body, []string{
			`<nav class="links">`,
			`<h1>ゴミ箱やで</h1>`,
			`<p class="sub">`,
			`<p class="notice" id="trash-message">`,
		})
	})
}

// TestFooterOnAllTabPages（§4.1・§2.4.5 D-8 (a)）：
// 全タブバーページに forkCreditHTML() の帰属表示＋バージョンを
// 付ける。判定は forkCreditHTML() が含む
// `MonaSync</a> のフォークや` と `v`＋Version で行う。
// サブテスト形式で、ゴミ箱・板ページ・ユーザー管理分は
// ステップ5で、履歴・板一覧・メニュー分はステップ6で足した。
// ユーザー管理は管理者権限が要るため、users_test.go の
// TestUsersPageAdminOnly のパターンで管理者（bob）として要求する（§4.1 の注記）。
func TestFooterOnAllTabPages(t *testing.T) {
	assertFooter := func(t *testing.T, body string) {
		t.Helper()
		if !strings.Contains(body, `MonaSync</a> のフォークや`) {
			t.Errorf("page should contain the fork credit (MonaSync のフォーク)")
		}
		if !strings.Contains(body, `· v`+Version+` · <a href="/about" style="color: var(--accent-strong); font-weight: 700;">このサイトについてやで</a></footer>`) {
			t.Errorf("page should contain the footer version v%s and about link", Version)
		}
	}

	t.Run("trash", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		code, _, body := doGet(t, srv, "/trash", srv.handleTrashPage)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		assertFooter(t, body)
	})

	t.Run("board", func(t *testing.T) {
		srv := newBoardTestServer(t)
		code, _, body := doGet(t, srv, "/board?from="+url.QueryEscape(viewerThreadURL), srv.handleBoardPage)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		assertFooter(t, body)
	})

	t.Run("users", func(t *testing.T) {
		srv := multiUserServer(t)
		req := usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "bob", "bob-pass", nil)
		rec := httptest.NewRecorder()
		srv.handleUsers(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		assertFooter(t, rec.Body.String())
	})

	// ステップ6（§7）: 履歴・板一覧・メニュー分。
	t.Run("history", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		code, _, body := doGet(t, srv, "/history", srv.handleHistoryPage)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		assertFooter(t, body)
	})

	t.Run("boards", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		code, _, body := doGet(t, srv, "/boards", srv.handleBoardsPage)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		assertFooter(t, body)
	})

	t.Run("menu", func(t *testing.T) {
		srv := newTabBarTestServer(t)
		// メニューハンドラは menu フェッチャが無いとエラー画面に
		// なるため、menu_test.go の stubMenuFetcher で 1 件だけ
		// 読み込めたメニューを返す（全滅すると 502 のエラー画面で
		// フッター対象外になる）。
		srv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
			{URL: "https://menu.example/bbsmenu.html", Categories: []dat.MenuCategory{
				{Name: "コンピュータ", Boards: []dat.MenuBoard{
					{Name: "ソフトウェア", Location: dat.Location{Scheme: "https", Host: "egg.5ch.io", Board: "software"}},
				}},
			}},
		}}
		code, _, body := doGet(t, srv, "/boards/menu", srv.handleMenuPage)
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		assertFooter(t, body)
	})
}

// --- ステップ6 (§7): 設定・履歴・板一覧・メニューの上部統一 ---

// TestSettingsNGDeleteButtonIsDeleteButton (§4.1 対象外・§2.2.4・§3.4):
// 設定の NG「消すで」はインライン style の地なし・下線ボタンをやめ、
// ベースの破壊的操作の規則を使う class="delete-button" に変える。
// フォームの送信先・動作は変えない（action は従来通り）。
// あわせてユーザー管理リンク（§2.4.4・§3.4）が
// <nav class="links"> になっていることも確かめる
// （設定の "user" は環境変数の管理者のためリンクが出る）。
func TestSettingsNGDeleteButtonIsDeleteButton(t *testing.T) {
	srv := newTabBarTestServer(t)
	if err := srv.store.AddNGRule(context.Background(), "user", store.NGRuleKindWord, "荒らし"); err != nil {
		t.Fatalf("AddNGRule: %v", err)
	}
	code, _, body := doGet(t, srv, "/settings", srv.handleSettings)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if !strings.Contains(body, `<button type="submit" class="delete-button btn-s">消すで</button>`) {
		t.Errorf("settings NG delete button should be class=\"delete-button btn-s\" (destructive stage S)")
	}
	if strings.Contains(body, `<button type="submit" style="border: 0; background: none;`) {
		t.Errorf("settings NG delete button should not keep the inline style")
	}
	if !strings.Contains(body, `<nav class="links"><a href="/settings/users">ユーザー管理やで（管理者だけや） →</a><a href="/help">ヘルプやで →</a></nav>`) {
		t.Errorf("settings users and help links should be wrapped in <nav class=\"links\"> with →")
	}
}

// TestHistoryEmptyUsesDiv (§2.4.6・§3.5): 履歴の空表示は
// 他ページと揃えて <div class="empty"> にする（<p> ではない）。
func TestHistoryEmptyUsesDiv(t *testing.T) {
	srv := newTabBarTestServer(t)
	code, _, body := doGet(t, srv, "/history", srv.handleHistoryPage)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if !strings.Contains(body, `<div class="empty">読み込み履歴あらへんわ</div>`) {
		t.Errorf("history empty state should be a <div class=\"empty\">")
	}
	if strings.Contains(body, `<p class="empty">`) {
		t.Errorf("history empty state should not be a <p class=\"empty\">")
	}
}

// TestBoardsAndMenuUseSubAndNavLinks (§2.4.3・§2.4.4・§3.7・§3.8):
// 板一覧・メニューの説明文は .meta から .sub に変え、
// 板一覧の誘導リンクはインライン style をやめて
// <nav class="links"> にする。
func TestBoardsAndMenuUseSubAndNavLinks(t *testing.T) {
	srv := newTabBarTestServer(t)
	code, _, body := doGet(t, srv, "/boards", srv.handleBoardsPage)
	if code != http.StatusOK {
		t.Fatalf("boards status = %d, want 200", code)
	}
	if !strings.Contains(body, `<div class="sub">お気に入りのスレがある板やで`) {
		t.Errorf("boards description should use class=\"sub\", not .meta")
	}
	if !strings.Contains(body, `<nav class="links"><a href="/boards/menu">メニューから板を探すで →</a></nav>`) {
		t.Errorf("boards guide link should be a <nav class=\"links\"> without inline style")
	}

	srv.menu = &stubMenuFetcher{sections: []dat.MenuSource{
		{URL: "https://menu.example/bbsmenu.html", Categories: []dat.MenuCategory{
			{Name: "コンピュータ", Boards: []dat.MenuBoard{
				{Name: "ソフトウェア", Location: dat.Location{Scheme: "https", Host: "egg.5ch.io", Board: "software"}},
			}},
		}},
	}}
	code, _, body = doGet(t, srv, "/boards/menu", srv.handleMenuPage)
	if code != http.StatusOK {
		t.Fatalf("menu status = %d, want 200", code)
	}
	if !strings.Contains(body, `<div class="sub">bbsmenu の板一覧やで`) {
		t.Errorf("menu description should use class=\"sub\", not .meta")
	}
}

// TestHeroTrashLinkIsTextLink: 一覧・未読のヒーロー上部の重複していた
// 「ゴミ箱やん」リンクは削除され、下部タブバーのリンクへ一本化されている
// ことを確かめる。
func TestHeroTrashLinkIsTextLink(t *testing.T) {
	aEditToggle := regexp.MustCompile(`<a[^>]*class="edit-toggle"`)
	for _, tc := range []struct {
		name string
		path string
	}{
		{"list", "/"},
		{"unread", "/?unread=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTabBarTestServer(t)
			code, _, body := doGet(t, srv, tc.path, srv.handleAdminPage)
			if code != http.StatusOK {
				t.Fatalf("status = %d, want 200", code)
			}
			heroStart := strings.Index(body, `<section class="hero">`)
			heroEnd := strings.Index(body[heroStart:], `</section>`)
			if heroStart < 0 || heroEnd < 0 {
				t.Fatalf("hero section not found")
			}
			hero := body[heroStart : heroStart+heroEnd]
			if strings.Contains(hero, `/trash`) || strings.Contains(hero, `ゴミ箱やん`) {
				t.Errorf("hero section should no longer contain duplicate trash link: %s", hero)
			}
			tabStart := strings.Index(body, `<nav class="tabbar"`)
			if tabStart < 0 || !strings.Contains(body[tabStart:], `<a href="/trash">ゴミ箱やん</a>`) {
				t.Errorf("tabbar should keep <a href=\"/trash\">ゴミ箱やん</a>")
			}
			if aEditToggle.MatchString(body) {
				t.Errorf("page should not contain an <a> with class=\"edit-toggle\"")
			}
		})
	}
}

// TestFreshCheckButtonStaysVisible: ヒーローの「新着チェックやで」は
// §2.4.2 で save-button（B）になったが、カード内の保存ボタンを
// 編集モードまで隠す display: none 規則（§3.3 で残すもの）が
// ページ全体に効くと、ヒーローのボタンまで隠れてしまう。
// 表示規則がカード内にスコープされていることを確かめる
// （計画書 §2.4.2 と §3.3 の両立のための対処。最終判断は保留）。
func TestFreshCheckButtonStaysVisible(t *testing.T) {
	if !strings.Contains(threadCardsCSS, ".thread-card .save-button") {
		t.Errorf("card save-button display rule should be scoped to .thread-card")
	}
	if !strings.Contains(threadCardsCSS, "body.edit-mode .thread-card .save-button") {
		t.Errorf("edit-mode save-button display rule should be scoped to .thread-card")
	}
	unscoped := regexp.MustCompile(`(?m)^\s*\.save-button\s*\{[^}]*display:\s*none`)
	if unscoped.MatchString(threadCardsCSS) {
		t.Errorf("unscoped .save-button { display: none } would hide the hero fresh-check button")
	}
}

// --- ステップ4 (§7): スレ画面のフロートバーと表示モード表示 ---

// TestFloatbarMatchesTabbar (§4.1・§2.4.7 D-11 (a)):
// フロートバーのフォントサイズをタブバー（0.92rem 固定）に揃える。
// 0.92rem は .notice や .reply-popup にも出るため、ページ全体の
// Contains では赤にならない。nav.floatbar 規則の中身で見る。
// clamp(...) の不在はページ全体で確かめる（この文字列は
// フロートバー規則にしか出ない）。
func TestFloatbarMatchesTabbar(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	barRule := body[strings.Index(body, "nav.floatbar {"):]
	barRule = barRule[:strings.Index(barRule, "}")]
	if !strings.Contains(barRule, "font-size: 0.92rem") {
		t.Errorf("floatbar rule should use font-size: 0.92rem (same as tabbar); rule = %s", barRule)
	}
	if strings.Contains(body, "clamp(0.5rem, 2.2vw, 0.9rem)") {
		t.Errorf("floatbar should not keep the viewport-scaled clamp() font size")
	}
}

// TestViewerModeIndicator (§4.1・§2.4.8 D-6 (b)):
// h1 直下（バナー群の前）に表示モード表示（.sub）を足す。
// フロートバーの切替リンクにも同じ文言（「ツリー表示やで」／
// 「通常表示やで」）が出るため、素の Contains では実装前でも
// 通ってしまう。<p class="sub">…</p> の形で見る。
// 抽出中は表示モード表示を出さない（§2.4.8: .Tree が false に
// 倒れて「通常表示やで」と誤表示されるため）。
func TestViewerModeIndicator(t *testing.T) {
	newSrv := func(t *testing.T) *Server {
		t.Helper()
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		seedViewerThread(t, srv)
		return srv
	}

	t.Run("normal", func(t *testing.T) {
		body := getThreadView(t, newSrv(t), "/thread?url="+viewerThreadURL)
		indicator := `<p class="sub">通常表示やで</p>`
		if !strings.Contains(body, indicator) {
			t.Fatalf("normal view should show the mode indicator %q", indicator)
		}
		// 位置は h1 の直下で、検索バー（＝バナー群の後）より前。
		h1Idx := strings.Index(body, `<h1 id="top">`)
		indIdx := strings.Index(body, indicator)
		searchIdx := strings.Index(body, `<div class="search-bar">`)
		if !(h1Idx >= 0 && h1Idx < indIdx && indIdx < searchIdx) {
			t.Errorf("mode indicator should sit between h1 and the search bar (h1=%d indicator=%d search=%d)", h1Idx, indIdx, searchIdx)
		}
	})

	t.Run("tree", func(t *testing.T) {
		body := getThreadView(t, newSrv(t), "/thread?url="+viewerThreadURL+"&view=tree")
		if !strings.Contains(body, `<p class="sub">ツリー表示やで</p>`) {
			t.Errorf("tree view should show the mode indicator ツリー表示やで")
		}
	})

	t.Run("filter", func(t *testing.T) {
		body := getThreadView(t, newSrv(t), "/thread?url="+viewerThreadURL+"&filter=name&fv="+url.QueryEscape("名無しさん"))
		if strings.Contains(body, `<p class="sub">`) {
			t.Errorf("filtered view should not show the mode indicator")
		}
	})
}

// TestUsersSubDangerPadding: ユーザー管理の表行内ボタンは
// ベースの B' / B'' 規則＋段階修飾クラス (.btn-s) に統一し、
// ページ独自の button.sub / button.danger padding 規則を廃止する。
func TestUsersSubDangerPadding(t *testing.T) {
	srv := multiUserServer(t)
	req := usersAuthedRequest(t, srv, http.MethodGet, "/settings/users", "bob", "bob-pass", nil)
	rec := httptest.NewRecorder()
	srv.handleUsers(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings/users = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "button.sub { padding: 6px 14px; }") {
		t.Errorf("users page should drop page-local padding rule for button.sub")
	}
	if strings.Contains(body, "button.danger { padding: 10px 14px; }") {
		t.Errorf("users page should drop page-local button.danger rule")
	}
	if !strings.Contains(body, `class="sub btn-s"`) {
		t.Errorf("users page row sub buttons should use class=\"sub btn-s\"")
	}
	if !strings.Contains(body, `class="delete-button btn-s"`) {
		t.Errorf("users page row destructive buttons should use class=\"delete-button btn-s\"")
	}
	if strings.Contains(body, `class="danger"`) {
		t.Errorf("users page should not keep class=\"danger\"")
	}
}
