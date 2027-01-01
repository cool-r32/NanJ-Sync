package app

import (
	"regexp"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/store"
)

// カード行の 2 ゾーン構成（情報ゾーン＋操作行）の回帰テスト。
// 星変更フォームの追加後も全幅帯で折り返し崩れやはみ出しを起こさず、
// ボタンの高さと縮み配分を揃える。

func cardRowPhoneMediaBlock(t *testing.T) string {
	t.Helper()
	start := strings.Index(threadCardsCSS, "@media (max-width: 760px)")
	if start < 0 {
		t.Fatalf("threadCardsCSS should contain the phone media query (@media (max-width: 760px))")
	}
	rest := threadCardsCSS[start:]
	depth := 0
	for i, r := range rest {
		switch r {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rest[:i+1]
			}
		}
	}
	t.Fatalf("phone media block should be properly closed")
	return ""
}

func TestCardRowTwoZoneBaseLayout(t *testing.T) {
	// テンプレート：.meta-info と .meta-controls に分かれ、
	// 操作系はフォルダ移動 → 星変更 → 削除/保存の順。
	html, err := renderThreadCard(store.ThreadRecord{
		URL:   "https://kizuna.5ch.io/test/read.cgi/cafe50/2001/",
		Title: "50代テストスレッド Part23",
		Dir:   "★",
		Read:  489, Now: 489, Count: 491,
		UpdatedAt: "2026-12-20 05:12:00",
	}, "csrf", nil, false)
	if err != nil {
		t.Fatalf("renderThreadCard: %v", err)
	}
	body := string(html)
	markers := []string{
		`<span class="meta-info">`,
		`<span class="meta-item meta-board">`,
		`<span class="meta-item metrics sync-time thread-updated"`,
		`<span class="meta-controls">`,
		`<span class="meta-item meta-folder">`,
		`<span class="meta-item meta-star">`,
		`<form class="star-form" method="post" action="/threads/star">`,
		`<span class="meta-item meta-actions">`,
	}
	pos := -1
	for _, marker := range markers {
		next := strings.Index(body[pos+1:], marker)
		if next < 0 {
			t.Fatalf("marker %q not found (in order) in rendered card", marker)
		}
		pos += next + 1
	}

	// ベース（タブレット帯・PC 幅）では情報ゾーンは全幅で折り返し可、
	// 操作行は右寄せ nowrap の 1 行。
	if !strings.Contains(threadCardsCSS, ".meta-info {\n      display: flex;\n      flex-wrap: wrap;\n      align-items: center;\n      gap: 6px 12px;\n      flex: 1 1 100%;\n      min-width: 0;") {
		t.Errorf("base .meta-info should be a full-width wrapping flex zone")
	}
	if !strings.Contains(threadCardsCSS, ".meta-controls {\n      display: flex;\n      flex-wrap: nowrap;\n      align-items: center;\n      justify-content: flex-end;\n      gap: 12px;\n      flex: 1 1 100%;\n      min-width: 0;") {
		t.Errorf("base .meta-controls should be a full-width right-aligned nowrap flex row")
	}
	// 旧 1 行強制・596px 固定ゾーンの media query は残さない。
	if strings.Contains(threadCardsCSS, "@media (min-width: 961px)") ||
		strings.Contains(threadCardsCSS, "@media (max-width: 960px)") {
		t.Errorf("old 1-row card media queries should be removed in favor of the unified 2-zone layout")
	}
}

func TestCardRowPhoneLayout(t *testing.T) {
	block := cardRowPhoneMediaBlock(t)
	if !strings.Contains(block, ".meta-controls {\n        flex-wrap: wrap;\n        justify-content: flex-start;\n        gap: 6px 8px;") {
		t.Errorf("phone .meta-controls should wrap with flex-start alignment")
	}
	if !strings.Contains(block, ".meta-folder {\n        flex: 1 1 100%;") {
		t.Errorf("phone .meta-folder should occupy its own full row")
	}
	if !strings.Contains(block, ".folder-form input[type=\"text\"] {\n        max-width: none;") {
		t.Errorf("phone folder input should stretch to fill its row")
	}
	if !strings.Contains(block, ".meta-actions {\n        margin-left: auto;") {
		t.Errorf("phone .meta-actions should sit flush right next to .meta-star")
	}
}

func TestCardRowStarFormUsesThemeVariablesOnly(t *testing.T) {
	hexOrRGBA := regexp.MustCompile(`(?i)(#[0-9a-f]{3,8}\b|rgba?\()`)
	for _, selector := range []string{".star-form {", ".star-form select {", ".star-form button {"} {
		idx := strings.Index(threadCardsCSS, selector)
		if idx < 0 {
			t.Fatalf("missing CSS rule %q", selector)
		}
		end := strings.Index(threadCardsCSS[idx:], "}")
		rule := threadCardsCSS[idx : idx+end+1]
		if hexOrRGBA.MatchString(rule) {
			t.Errorf("star form rule must not hardcode colors: %s", rule)
		}
	}
	for _, want := range []string{
		"background: var(--input-bg);",
		"color: var(--ink);",
		"border: 1px solid var(--line);",
		"padding: 6px 10px;",
	} {
		idx := strings.Index(threadCardsCSS, ".star-form button {")
		end := strings.Index(threadCardsCSS[idx:], "}")
		rule := threadCardsCSS[idx : idx+end+1]
		if !strings.Contains(rule, want) {
			t.Errorf(".star-form button missing %q: %s", want, rule)
		}
	}
}

// カード行内のボタンの小型化（2026-12-20、決定）の回帰テスト。
func TestCardRowButtonsMatchFormSize(t *testing.T) {
	if !lineContainingAll(".thread-card .delete-button", ".thread-card .save-button", "padding: 6px 10px; line-height: 1.5; min-height: calc(1.5em + 14px);") {
		t.Errorf("base role rules should carry the card-row exception: .thread-card .delete-button/.save-button at padding 6px 10px")
	}
	if !hasTopbarRule(".delete-button", "border-radius: 0; padding: 10px 14px; font-weight: 700;") {
		t.Errorf("base B'' rule (.delete-button) should keep padding: 10px 14px outside cards")
	}
	if !strings.Contains(threadCardsCSS, ".delete-button {\n      border: 0;\n      border-radius: 999px;\n      padding: 6px 10px;") {
		t.Errorf("card .delete-button should declare padding: 6px 10px")
	}
	if !strings.Contains(threadCardsCSS, ".thread-card .save-button {\n      border: 0;\n      border-radius: 999px;\n      padding: 6px 10px;") {
		t.Errorf("card .save-button should declare padding: 6px 10px")
	}
	if !strings.Contains(threadCardsCSS, ".edit-input {\n      display: none;\n      width: 72px;\n      padding: 6px 8px;") {
		t.Errorf("card .edit-input should use stage S vertical padding: 6px 8px")
	}
	if strings.Contains(threadCardsCSS, "padding: 10px 14px;") {
		t.Errorf("threadCardsCSS should not keep the old 10px 14px button padding")
	}
}

func TestCardRowFolderFormAbsorbsShrink(t *testing.T) {
	if !strings.Contains(threadCardsCSS, ".meta-folder {\n      flex: 0 1 auto;\n      min-width: 0;") {
		t.Errorf(".meta-folder should be the shrinkable item with min-width 0 (card row fix)")
	}
	if !strings.Contains(threadCardsCSS, ".meta-star {\n      flex: 0 1 auto;\n      min-width: 0;") {
		t.Errorf(".meta-star should be shrinkable with min-width 0")
	}
	if !strings.Contains(threadCardsCSS, ".folder-form {\n      display: flex;\n      flex-wrap: nowrap;") {
		t.Errorf(".folder-form should not wrap internally (card row fix)")
	}
	if !strings.Contains(threadCardsCSS, ".folder-form input[type=\"text\"] {\n      flex: 1 1 auto;\n      min-width: 48px;") {
		t.Errorf("folder name input should shrink first with min-width 48px (card row fix)")
	}
	if !strings.Contains(threadCardsCSS, ".folder-form select {\n      flex: 0 1 auto;\n      min-width: 64px;") {
		t.Errorf("folder select should shrink with min-width 64px (card row fix)")
	}
	if !strings.Contains(threadCardsCSS, ".meta-actions {\n      flex: 0 0 auto;") {
		t.Errorf(".meta-actions should never shrink (card row fix)")
	}
}
