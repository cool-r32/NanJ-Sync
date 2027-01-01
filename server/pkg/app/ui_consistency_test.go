package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUIConsistencyDeleteButtonUnified は B'' の危険操作が .delete-button に一本化され、
// テンプレートに旧 button.danger / button.purge が残っていないことを確認する。
func TestUIConsistencyDeleteButtonUnified(t *testing.T) {
	entries, err := os.ReadDir("templates")
	if err != nil {
		t.Fatalf("ReadDir templates: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".html") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("templates", e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		s := string(raw)
		for _, old := range []string{`class="danger"`, `class="purge"`, `button.danger {`, `button.purge {`} {
			if strings.Contains(s, old) {
				t.Errorf("template %s still contains legacy destructive selector %q", e.Name(), old)
			}
		}
		if strings.Contains(s, `>お気に入り一覧やで<`) || strings.Contains(s, `>← お気に入り一覧やで<`) {
			t.Errorf("template %s still contains legacy home link text", e.Name())
		}
		if strings.Contains(s, `>← 設定に戻るで<`) {
			t.Errorf("template %s still contains legacy settings back link text", e.Name())
		}
		if strings.Contains(s, `--danger-bg:`) || strings.Contains(s, `--restore-bg:`) {
			t.Errorf("template %s must not override --danger-bg or --restore-bg locally", e.Name())
		}
	}

	if !strings.Contains(themeStyleHTML, "table.users button:not(.delete-button):not(.sub)") {
		t.Errorf("themeStyleHTML bTargets must exclude .delete-button")
	}
	if strings.Contains(themeStyleHTML, "table.users button:not(.danger):not(.sub)") {
		t.Errorf("themeStyleHTML bTargets must not keep :not(.danger)")
	}
}

// TestUIConsistencyInputSelectorsAndTierOrder は入力欄ベース規則の補完と、
// 段階修飾クラス（.btn-m / .btn-s）が役割規則より後ろにあることを確認する。
func TestUIConsistencyInputSelectorsAndTierOrder(t *testing.T) {
	for _, sel := range []string{`input[type="email"]`, `input[type="number"]`} {
		if !strings.Contains(themeStyleHTML, sel) {
			t.Errorf("base input selector missing %s", sel)
		}
	}
	bIdx := findTopbarLine(".save-button")
	subIdx := findTopbarLine("button.sub {")
	delIdx := findTopbarLine(".delete-button {")
	resIdx := findTopbarLine("button.restore {")
	btnMIdx := findTopbarLine("button.btn-m")
	btnSIdx := findTopbarLine("button.btn-s")
	if bIdx < 0 || subIdx < 0 || delIdx < 0 || resIdx < 0 || btnMIdx < 0 || btnSIdx < 0 {
		t.Fatalf("missing role/modifier lines: b=%d sub=%d del=%d res=%d m=%d s=%d", bIdx, subIdx, delIdx, resIdx, btnMIdx, btnSIdx)
	}
	for _, roleIdx := range []int{bIdx, subIdx, delIdx, resIdx} {
		if !(roleIdx < btnMIdx && roleIdx < btnSIdx) {
			t.Errorf("tier modifiers (m=%d, s=%d) must appear after role rule at line %d", btnMIdx, btnSIdx, roleIdx)
		}
	}
	if !strings.Contains(themeStyleHTML, "a.btn-link:visited") || !strings.Contains(themeStyleHTML, "display: inline-flex; align-items: center;") {
		t.Errorf("themeStyleHTML missing a.btn-link inline-flex rule")
	}
	for _, want := range []string{`a.btn-m { display: inline-flex; align-items: center; }`, `a.btn-s { display: inline-flex; align-items: center; }`} {
		if !strings.Contains(themeStyleHTML, want) {
			t.Errorf("themeStyleHTML missing %q", want)
		}
	}
}

// TestUIConsistencyErrorAndResultHeadings は h1 のなかった 3 画面の h1 と
// ホームリンク（F15 維持: ← なし）および文言統一を確認する。
func TestUIConsistencyErrorAndResultHeadings(t *testing.T) {
	var buf bytes.Buffer
	if err := postResultTmpl.Execute(&buf, postResultData{URL: "https://example.com/test/read.cgi/board/1/", Message: "あかんかったわ", Theme: "light"}); err != nil {
		t.Fatalf("postResultTmpl: %v", err)
	}
	if !strings.Contains(buf.String(), `<h1>書き込み結果やで</h1>`) {
		t.Errorf("post_result missing h1")
	}
	if !strings.Contains(buf.String(), `<a href="/">スレ一覧やで</a>`) {
		t.Errorf("post_result missing unified home link text")
	}

	buf.Reset()
	if err := boardErrorTmpl.Execute(&buf, boardErrorData{Message: "あかんかったわ", Theme: "light"}); err != nil {
		t.Fatalf("boardErrorTmpl: %v", err)
	}
	if !strings.Contains(buf.String(), `<h1>板出せんかったわ</h1>`) {
		t.Errorf("board_error missing h1")
	}

	buf.Reset()
	if err := viewerErrorTmpl.Execute(&buf, viewerErrorData{URL: "https://example.com/test/read.cgi/board/1/", Message: "あかんかったわ", Theme: "light"}); err != nil {
		t.Fatalf("viewerErrorTmpl: %v", err)
	}
	if !strings.Contains(buf.String(), `<h1>スレ出せんかったわ</h1>`) {
		t.Errorf("viewer_error missing h1")
	}
}

// TestUIConsistencySettingsStructure は設定ページのメイン h2・4 グループ化・
// 1 フォーム 1 保存・猛虎弁見出しを確認する。
func TestUIConsistencySettingsStructure(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("templates", "settings.html"))
	if err != nil {
		t.Fatalf("read settings.html: %v", err)
	}
	s := string(raw)
	for _, want := range []string{
		`<h2>基本設定やで</h2>`,
		`<div class="settings-group-title">表示</div>`,
		`<div class="settings-group-title">同期とスレ</div>`,
		`<div class="settings-group-title">あぼーん</div>`,
		`<div class="settings-group-title">接続</div>`,
		`メールアドレス変更やで`,
		`退会やで（セルフ退会）`,
		`class="btn-link btn-m">テキストファイルで保存するで</a>`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("settings.html missing %q", want)
		}
	}
	if got := strings.Count(s, `<form method="post" action="/settings">`); got != 1 {
		t.Errorf("settings.html main form count = %d, want 1", got)
	}
	if got := strings.Count(s, `>保存するで</button>`); got != 1 {
		t.Errorf("settings.html main save button count = %d, want 1", got)
	}
	if strings.Contains(s, `退会確認メールを送るで</button>`) && !strings.Contains(s, `class="delete-button">退会確認メールを送るで</button>`) {
		t.Errorf("settings.html withdraw button should use class=\"delete-button\"")
	}
}

// TestUIConsistencyForwardLinksAndBoardRowButton は前進リンクの → と
// 板ページ表行内ボタンの S 段階適用を確認する。
func TestUIConsistencyForwardLinksAndBoardRowButton(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("templates", "board.html"))
	if err != nil {
		t.Fatalf("read board.html: %v", err)
	}
	s := string(raw)
	if !strings.Contains(s, `新規スレを立てるで →</a>`) {
		t.Errorf("board.html new thread forward link missing →")
	}
	if !strings.Contains(s, `class="add btn-s"`) {
		t.Errorf("board.html row button should use class=\"add btn-s\"")
	}
}
