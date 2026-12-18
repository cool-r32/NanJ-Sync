package app

import (
	"context"
	"log"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
)

// WishList 20: WebUI のテーマ（ライト/ダーク/自動）や。フォントサイズ
// (fontsize.go) と同じ形や: 設定はユーザーごとに1つだけ (store の theme)、
// そのユーザーへ描く全ページに効く。ページごとの別値はあらへん。
//
// 仕組み: 各ページの <html> に data-theme="{{.Theme}}" を出し、
// このファイルの themeStyleHTML 断片を各ページの <head> へ差し込む。
// ダーク用のルールは html[data-theme="dark"] にぶら下がっとるから、
// ページ自身の :root より詳細度が高くて、差し込み位置に関係なく勝つ。
// auto は prefers-color-scheme: dark のメディアクエリの中で同じ
// ルールを html[data-theme="auto"] にぶら下げる。light は何もせん
// (ページの既定がライトやからな)。
//
// ページ側の色はほぼ CSS 変数 (--ink/--muted/--line/--accent/
// --accent-strong) に乗っとるから、変数を差し替えるだけで
// 大半がダークになる。変数に乗ってへん白ベタの面 (表・パネル・
// 入力欄) と薄いティール/赤のアクセントだけ、セレクタ指定で
// 上書きしとる。下部バー (タブバー/フロートバー) の背景と
// 押下時の色は --bar-bg/--bar-active/--bar-pressed に
// 乗せてある (この断片の :root でライト既定を決めとる)。
// ライト側の CSS は値だけ変えて見た目は変えてへんから、
// ライトの見た目は変わらへん。

// ThemeChoice は設定フォームのテーマ選択肢や。
type ThemeChoice struct {
	Value string
	Label string
}

// ThemeChoices は設定フォームが出す選択肢や。
var ThemeChoices = []ThemeChoice{
	{Value: store.ThemeLight, Label: "ライト"},
	{Value: store.ThemeDark, Label: "ダーク"},
	{Value: store.ThemeAuto, Label: "自動（端末に合わせる）"},
}

// themeLabel はテーマ値の表示名や。保存確認メッセージ用やで。
func themeLabel(theme string) string {
	switch store.NormalizeTheme(theme) {
	case store.ThemeDark:
		return "ダーク"
	case store.ThemeAuto:
		return "自動"
	default:
		return "ライト"
	}
}

// themeName は認証済みユーザー (コンテキストに載っとるやつや)
// の保存済みテーマを返すやつや。ハンドラがこれから描く
// ページ用やで。認証前やったらユーザー名は空で、
// デフォルト (light) が返るんや。
func (s *Server) themeName(ctx context.Context) string {
	theme, err := s.store.Theme(ctx, usernameFromContext(ctx))
	if err != nil {
		log.Printf("テーマ設定取れんかったわ: %v", err)
		theme = store.ThemeDefault
	}
	return theme
}

// darkThemeRules はダーク用の上書きルールを返すやつや。sel は
// html[data-theme="dark"] か html[data-theme="auto"] の
// いずれかで、同じ中身を2回出す (dark 直指定と、auto 時の
// prefers-color-scheme: dark) ために引数にしとる。
func darkThemeRules(sel string) string {
	var b strings.Builder
	// パレット変数の差し替え (決まったダーク配色や)
	b.WriteString(sel + " { color-scheme: dark; --ink: #ede6da; --muted: #a89d8d; --line: rgba(237, 230, 218, 0.18); --accent: #14b8a6; --accent-strong: #2dd4bf; --paper: rgba(42, 36, 31, 0.92); --shadow: 0 24px 60px rgba(0, 0, 0, 0.45); --danger: #fca5a5; --danger-bg: rgba(252, 165, 165, 0.12); --input-bg: #2a241f; --bar-bg: rgba(28, 24, 21, 0.97); --bar-active: rgba(45, 212, 191, 0.16); --bar-pressed: rgba(45, 212, 191, 0.16); }\n")
	// 背景グラデーション
	b.WriteString(sel + " body { background: radial-gradient(circle at top left, rgba(20, 184, 166, 0.20), transparent 26%), linear-gradient(160deg, #1c1815 0%, #2a241f 52%, #1c1815 100%); }\n")
	// 白ベタの面
	b.WriteString(sel + " table, " + sel + " .empty, " + sel + " ul.boards, " + sel + " .menu-failed, " + sel + " form.post, " + sel + " section.card, " + sel + " article.post { background: rgba(42, 36, 31, 0.8); }\n")
	b.WriteString(sel + " .panel, " + sel + " .table-wrap { background: rgba(42, 36, 31, 0.72); }\n")
	b.WriteString(sel + " .relay { background: rgba(42, 36, 31, 0.85); }\n")
	b.WriteString(sel + " th { background: rgba(42, 36, 31, 0.9); }\n")
	b.WriteString(sel + " .shell { border-color: rgba(237, 230, 218, 0.18); box-shadow: 0 24px 60px rgba(0, 0, 0, 0.45); }\n")
	// 薄いティール/赤のアクセント
	b.WriteString(sel + " .notice { background: rgba(45, 212, 191, 0.08); }\n")
	b.WriteString(sel + " tr.has-unread td { background: rgba(45, 212, 191, 0.08); }\n")
	b.WriteString(sel + " .badge { background: rgba(45, 212, 191, 0.12); }\n")
	b.WriteString(sel + " .warn { border-left-color: #fca5a5; background: rgba(252, 165, 165, 0.12); }\n")
	b.WriteString(sel + " .delete-button:hover { background: rgba(252, 165, 165, 0.16); }\n")
	b.WriteString(sel + " article.post.new { background: rgba(250, 204, 21, 0.12); border-color: rgba(250, 204, 21, 0.4); }\n")
	// 下部バー類の背景と押下時の色は --bar-bg/--bar-active/
	// --bar-pressed に乗せてあるから、ここでの上書きは要らん。
	// (バー自身のルールを断片に書くと、フロートバーの描画テストが
	// 最初に見つけた nav.floatbar 規則を拾ってまうんや)
	b.WriteString(sel + " .save-button:hover { background: rgba(45, 212, 191, 0.16); }\n")
	// ティール塗りのボタンは文字を濃色に (白文字やとコントラストが足りへん)。
	// 塗りつぶしやないボタンまで拾う catch-all はあかん —
	// .edit-toggle (編集やで/新着チェックやで) や .delete-button
	// (消すで)、.restore、.purge、button.num、#reply-popup-close は
	// 背景が濃い/透明やから、濃色文字が 1.1:1 になって読めへん
	// (編集やで 1.10:1、消すで 1.27:1)。ティール塗りのやつだけ
	// 列挙するで。ユーザー管理ページのボタンはページ CSS が
	// button 全体をティール塗りにしとるから、table.users /
	// form.stack で絞る。
	b.WriteString(sel + " .save-button, " + sel + " .unread-badge, " + sel + " button.add, " + sel + " form.post button, " + sel + " form.confirm button, " + sel + " .edit-toggle.active, " + sel + " table.users button:not(.danger):not(.sub), " + sel + " form.stack button { color: #1c1815; }\n")
	// お気に入りページの .save-button はライトでティール tint や
	// (設定ページのはティール塗り) — ダークでは両方とも
	// ティール塗りにして、上の濃色文字を正しくするで。
	// ライトの見た目は触らへん。
	b.WriteString(sel + " .save-button { background: var(--accent); }\n")
	b.WriteString(sel + " .save-button:hover { background: var(--accent-strong); }\n")
	// トグル系・サブボタン
	b.WriteString(sel + " .edit-toggle { background: rgba(42, 36, 31, 0.7); }\n")
	b.WriteString(sel + " button.sub, " + sel + " button.restore { background: rgba(45, 212, 191, 0.12); }\n")
	// 白ベタの入力欄
	b.WriteString(sel + " .edit-input, " + sel + " form.post input[type=\"text\"], " + sel + " form.post textarea, " + sel + " form.stack input[type=\"text\"], " + sel + " form.stack input[type=\"password\"], " + sel + " .row-actions input[type=\"password\"] { background: var(--input-bg); }\n")
	return b.String()
}

// themeStyleHTML はテーマ断片や。各ページの <head> へ
// フォント断片と並べて差し込む。--input-bg のライト既定も
// ここで決める (設定画面の bbsmenu 入力欄がインラインで
// var(--input-bg) を使うとるからな)。
var themeStyleHTML = "<style>\n" +
	":root { --input-bg: #fff; --bar-bg: rgba(251, 246, 238, 0.97); --bar-active: rgba(15, 118, 110, 0.10); --bar-pressed: rgba(15, 118, 110, 0.16); }\n" +
	darkThemeRules(`html[data-theme="dark"]`) +
	"@media (prefers-color-scheme: dark) {\n" +
	darkThemeRules(`html[data-theme="auto"]`) +
	"}\n</style>"
