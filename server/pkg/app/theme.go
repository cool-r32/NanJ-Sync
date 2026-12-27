package app

import (
	"context"
	"log"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
)

// WishList 20: WebUI のテーマ（ライト/ダーク/自動/灰）や。フォントサイズ
// (fontsize.go) と同じ形や: 設定はユーザーごとに1つだけ (store の theme)、
// そのユーザーへ描く全ページに効く。ページごとの別値はあらへん。
// 灰は 2005 年の旧サイト風の見た目で、色もフォントも一緒に
// 変わる — テーマだけで決まる決まりや（色とフォントを別々の
// 設定にはせえへん）。自動は今まで通りライト/ダークだけで、
// 灰は手動で選ぶテーマや。
//
// 仕組み: 各ページの <html> に data-theme="{{.Theme}}" を出し、
// このファイルの themeStyleHTML 断片を各ページの <head> へ差し込む。
// ページ自身の <style> より先に差し込まれるから、断片のルールは
// html[data-theme="..."] 付きで詳細度を上げて勝たせるで。
// ただしリンクの既定色 (a:link / a:visited / a:hover) だけは
// スコープなしで書く — ページ固有のリンク色 (.post-body a の青
// など) が勝つようにするためや。
//
// 見た目は 2 層や：
//   - baseThemeRules が全テーマ共通の「構造」を決める (試作
//     nanjsync-redesign/style.css の構造そのまま：角なし、
//     ヒーローは常に縦積み、h1 は左10px+上2pxのアクセント罫、
//     シェルは 900px・影なし、カード・ボタン・入力欄は角なし、
//     下部バーはパネル色)。色はすべて変数 (--accent / --panel /
//     --card-bg 等) で書いてあって、直書きはせえへん。
//   - 各テーマのルール (darkThemeRules / haiThemeRules と、
//     :root に置いたライト既定) は「パレット変数」とフォント
//     ファミリー (--font-family) だけを決める。灰だけ Tahoma、
//     ライト/ダーク/自動は汎用システムスタックや。
//   フォントのサイズはどのテーマも触らへん：ルートの font-size は
//   サイズ設定の断片 (fontsize.go の html { font-size: N% })
//   だけが決めて、全テーマで効くんや。
//   ラジオボタンだけは 50% のままや (丸いのが正しい形やからな)。
//   ベースもテーマのルールも、ラジオの角は触らへん。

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
	{Value: store.ThemeHai, Label: "灰"},
}

// themeLabel はテーマ値の表示名や。保存確認メッセージ用やで。
func themeLabel(theme string) string {
	switch store.NormalizeTheme(theme) {
	case store.ThemeDark:
		return "ダーク"
	case store.ThemeAuto:
		return "自動"
	case store.ThemeHai:
		return "灰"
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

// darkThemeRules はダーク用のパレット変数と、ベースでは決められへん
// ダーク固有の色を返すやつや。sel は html[data-theme="dark"] か
// html[data-theme="auto"] のいずれかで、同じ中身を2回出す (dark 直指定と、
// auto 時の prefers-color-scheme: dark) ために引数にしとる。
// 構造 (角・配置・パネル背景) は baseThemeRules が決めるから、
// ここには色の指定だけが残っとる。フォントファミリーも
// --font-family 変数で決めるで：Mac/Win/iPhone/Android
// どれでも一般的なフォントになるシステムスタックや。
// サイズは触らへん (ルートの font-size はサイズ設定の断片だけが
// 決めるんや)。
func darkThemeRules(sel string) string {
	var b strings.Builder
	// パレット変数の差し替え (決まったダーク配色や) と、
	// ベースが使う新しい変数 (試作の値を写すで)。
	b.WriteString(sel + " { color-scheme: dark; --ink: #ede6da; --muted: #a89d8d; --line: rgba(237, 230, 218, 0.18); --accent: #14b8a6; --accent-strong: #2dd4bf; --paper: rgba(42, 36, 31, 0.92); --shadow: 0 24px 60px rgba(0, 0, 0, 0.45); --danger: #fca5a5; --danger-bg: rgba(252, 165, 165, 0.12); --input-bg: #2a241f; --bar-bg: #2a241f; --bar-active: rgba(45, 212, 191, 0.16); --bar-pressed: rgba(45, 212, 191, 0.16); --page-bg: radial-gradient(circle at top left, rgba(20, 184, 166, 0.20), transparent 26%), linear-gradient(160deg, #1c1815 0%, #2a241f 52%, #1c1815 100%); --page: #1c1815; --panel: #2a241f; --panel-light: #453b32; --on-accent: #1c1815; --visited: #a89d8d; --card-bg: #1c1815; --card-unread-bg: #322c27; --h1-size: clamp(1.5rem, 4vw, 2rem); --font-family: -apple-system, BlinkMacSystemFont, \"Segoe UI\", \"Hiragino Sans\", \"Hiragino Kaku Gothic ProN\", \"Yu Gothic UI\", \"Yu Gothic\", \"Noto Sans JP\", \"Noto Sans CJK JP\", Roboto, sans-serif; }\n")
	// 新しいレスのハイライト (黄色系の tint) は、ベースが角だけ
	// 丸め直すから色はここに残すで。
	b.WriteString(sel + " article.post.new { background: rgba(250, 204, 21, 0.12); border-color: rgba(250, 204, 21, 0.4); }\n")
	// 戻すでボタンはティール tint のままや。button.sub は
	// ベースの B' 規則 (入力欄色の地) に統一したからここには
	// 入れへん (§2.2.3・§2.6.1)。
	b.WriteString(sel + " button.restore { background: rgba(45, 212, 191, 0.12); }\n")
	// 主操作の濃色文字はベースの B 規則が --on-accent で決める
	// ようになったため、ダーク固有の列挙規則と .save-button の
	// 背景・hover は削除した (§2.2.2・§2.6.1)。塗りつぶしやない
	// ボタンまで拾う catch-all を作らへん方針は B 規則でも同じや。
	return b.String()
}

// haiThemeRules は灰テーマ用のパレット変数と、ベースでは決められへん
// 灰固有の色を返すやつや。2005年の旧サイト風の見た目
// (試作 nanjsync-redesign で検証済み) を本番の変数名に写したもんや。
// フォントファミリーも 2005 年そのまま (Tahoma) になる —
// --font-family 変数で決めるで。サイズはここでは決めへん：
// ルートの font-size はサイズ設定の断片 (fontsize.go) だけが決めて、
// 灰の下でも効くんや。せやから灰はサイズ 100% やと 16px Tahoma に
// なって、2005 年の 12px 相当にするにはサイズ 75% を選ぶんや。
// sel は html[data-theme="hai"] や (自動には入らへん)。
func haiThemeRules(sel string) string {
	var b strings.Builder
	// パレット変数の差し替え (2005年の8色だけ。試作の値を写すで)。
	b.WriteString(sel + " { color-scheme: light; --ink: #000000; --muted: #000000; --line: #808080; --accent: #FF9900; --accent-strong: #FFFFFF; --paper: #999999; --shadow: none; --danger: #8f1d12; --danger-bg: #f5c6c0; --input-bg: #888888; --bar-bg: #999999; --bar-active: #FF9900; --bar-pressed: #FF9900; --page-bg: #808080; --page: #808080; --panel: #999999; --panel-light: #C0C0C0; --on-accent: #000000; --visited: #995522; --card-bg: #666666; --card-unread-bg: #a3a3a3; --h1-size: 2em; --font-family: \"Tahoma\", \"MS UI Gothic\", sans-serif; }\n")
	// 主操作の色はベースの B 規則が --on-accent (灰では #000000)
	// で決めるようになったため、灰の .save-button 上書きと
	// 列挙規則は削除した (§2.2.2・§2.6.1)。灰の保存ボタンは
	// B 規則でオレンジ塗り・黒文字になる。
	// この hover 規則は残す (§2.2.2)。
	b.WriteString(sel + " form.post button:hover, " + sel + " form.confirm button:hover, " + sel + " button.add:hover { background: var(--accent); }\n")
	// 履歴の行タイトルは白文字のままや (ベースはリンク色の
	// --accent-strong にしとるけど、行タイトルはページ CSS の
	// --ink の黒やったのを、白にしとかんと 2005 年の見た目に
	// ならへんからな)。
	b.WriteString(sel + " .row a.title { color: #FFFFFF; }\n")
	// 新しいレス・文脈コピー・あぼーんは 2005 年の灰色地や。
	// ベースは角だけ丸め直すから、色はここに残すで。
	b.WriteString(sel + " article.post.new { background: #C0C0C0; border-color: #808080; }\n")
	b.WriteString(sel + " article.post.context, " + sel + " article.post.aboon { background: #888888; }\n")
	b.WriteString(sel + " article.post:target { box-shadow: 0 0 0 2px rgba(255, 153, 0, 0.35); }\n")
	b.WriteString(sel + " .post-head button.num:active { background: rgba(255, 153, 0, 0.16); }\n")
	// 名前・トリップ・ID リンクの :active も、レス番号ボタンと
	// 同じ押下フィードバックやから同じオレンジにする
	// （統一性レビュー F3：ページ CSS のティールが漏れとった）。
	b.WriteString(sel + " .post-head a.name-link:active, " + sel + " .post-head a.trip-link:active, " + sel + " .post-head a.filter-link:active { background: rgba(255, 153, 0, 0.16); }\n")
	// 「戻すで」（B'''）の地は灰パレットのグレーにする
	// （統一性レビュー F2：灰テーマはグレー系だけという原則で、
	// ページ CSS のティール tint がそのまま出とった）。
	// light/dark の B''' はティール tint のまま変えへん。
	b.WriteString(sel + " button.restore { background: var(--panel-light); }\n")
	// 返信ポップアップのリンクと NG ボタンは灰色地に黒文字や。
	// 角はベースが 0 にするで。
	b.WriteString(sel + " .reply-popup a, " + sel + " .reply-popup .ng-btn { color: #000000; background: #888888; }\n")
	b.WriteString(sel + " .reply-popup a:active, " + sel + " .reply-popup .ng-btn:active { background: #888888; }\n")
	b.WriteString(sel + " .anchor-popup-bar a { color: #000000; background: #888888; }\n")
	b.WriteString(sel + " .anchor-popup-bar a:active { background: #888888; }\n")
	// スレ内検索のボタンも灰色地に黒文字や (入力欄の方は
	// ベースの入力欄ルールが同じ色にするで)。
	b.WriteString(sel + " .search-bar button { background: #888888; color: #000000; }\n")
	return b.String()
}

// baseSel は共有ベースのルール用に、4 つのテーマのセレクタを
// カンマで並べたもんを返すやつや。例えば baseSel("body") は
// `html[data-theme="light"] body, html[data-theme="dark"] body,
//
//	html[data-theme="hai"] body, html[data-theme="auto"] body` や。
//
// 複数渡したら総当たりで並べるで (baseSel("button", "input") は
// 8 個のセレクタになる)。
func baseSel(targets ...string) string {
	themes := []string{"light", "dark", "hai", "auto"}
	parts := make([]string, 0, len(themes)*len(targets))
	for _, theme := range themes {
		for _, target := range targets {
			parts = append(parts, "html[data-theme=\""+theme+"\"] "+target)
		}
	}
	return strings.Join(parts, ", ")
}

// baseThemeRules は全テーマ共通の「構造」を返すやつや。試作
// nanjsync-redesign/style.css の構造をそのまま写したもんや：
// 角なし、ヒーローは常に縦積み、h1 は左10px+上2pxのアクセント罫、
// シェルは 900px・影なし、カード・ボタン・入力欄は角なし、
// 下部バーはパネル色や。色はすべて変数で書いてあって、直書きは
// せえへんから、テーマを変えたら色だけが変わるで。
// ページ自身の <style> より先に差し込まれるから、
// html[data-theme="..."] 付きで詳細度を上げて勝たせるで。
// ただしリンクの既定色だけはスコープなしで書く — ページ固有の
// リンク色 (.post-body a の青など) が勝つようにするためや。
// .reply-popup の箱と nav.tabbar / nav.floatbar の箱はここには
// 書かへん：テストが描画 HTML の中で最初に見つけたその規則を
// 拾う (幅上限・下部固定の確認) から、断片に書いたらテストの
// 拾う規則が変わってまうんや。そっちは元の場所 (viewer.go /
// tabbar.go) で直しとる。
func baseThemeRules() string {
	var b strings.Builder
	// リンクの既定や (2005 年の a:link / a:visited / a:hover)。
	// ページ固有のリンク色が勝つよう、スコープなしで書くで。
	b.WriteString("a { text-decoration: none; }\n")
	b.WriteString("a:link { color: var(--accent-strong); }\n")
	b.WriteString("a:visited { color: var(--visited); }\n")
	b.WriteString("a:hover { background-color: var(--accent); }\n")
	// 戻るリンク・誘導リンク (A) は nav.links に統一するで：
	// 地なし・太字のテキストリンク、色はタブバー非選択や
	// フロートバーと同じ --accent-strong や (§2.2.1・§2.4.4)。
	b.WriteString(baseSel("nav.links") + " { display: flex; gap: 14px; flex-wrap: wrap; margin: 10px 0; font-size: 0.95rem; }\n")
	b.WriteString(baseSel("nav.links a") + " { color: var(--accent-strong); font-weight: 700; }\n")
	// ページの土台や：行間 150%、フォントはテーマの変数で決める。
	b.WriteString(baseSel("body") + " { margin: 0; min-height: 100vh; padding-bottom: 88px; line-height: 150%; font-family: var(--font-family); color: var(--ink); background: var(--page-bg); }\n")
	// ボタンや入力欄は UA 既定のフォントになるから、こっちも
	// テーマのフォントにするで。
	b.WriteString(baseSel("button", "input", "select", "textarea") + " { font-family: var(--font-family); }\n")
	// ラジオボタン・チェックボックスの選択色はテーマの
	// アクセントにする（統一性レビュー F5：未指定やとブラウザ
	// 既定の青になり、灰テーマでも青だけ浮いてまう）。
	b.WriteString(baseSel("input") + " { accent-color: var(--accent); }\n")
	// ボタンは全部角なしや (ラジオボタンはボタンやないから触らへん)。
	b.WriteString(baseSel("button") + " { border-radius: 0; }\n")
	// 入力欄・セレクト・テキストエリアは 2005 年の入力欄の扱いや
	// (角なし・テーマの入力欄色・罫・本文色)。ラジオとチェック
	// ボックスはここに入れへん (UA 既定の形のままや)。
	b.WriteString(baseSel("input[type=\"text\"]", "input[type=\"password\"]", "input[type=\"url\"]", "input[type=\"search\"]", "select", "textarea") + " { background: var(--input-bg); border: 1px solid var(--line); color: var(--ink); border-radius: 0; }\n")
	// フォントサイズのスライダーも 2005 年の入力欄の言葉遣いや：
	// 角なし・灰色系のバーに、本文色の四角いツマミや。
	// ブラウザ既定の青くて丸い見た目は appearance: none で消すで。
	// input 自体にも appearance: none が要る (無いと
	// ::-webkit-slider-thumb 等の指定が効かへんからな)。
	b.WriteString(baseSel("input[type=\"range\"]") + " { -webkit-appearance: none; appearance: none; background: transparent; height: 20px; border-radius: 0; }\n")
	b.WriteString(baseSel("input[type=\"range\"]::-webkit-slider-runnable-track") + " { background: var(--input-bg); border: 1px solid var(--line); height: 8px; border-radius: 0; }\n")
	b.WriteString(baseSel("input[type=\"range\"]::-webkit-slider-thumb") + " { -webkit-appearance: none; appearance: none; width: 12px; height: 20px; background: var(--ink); border: 1px solid var(--line); border-radius: 0; margin-top: -7px; cursor: pointer; }\n")
	b.WriteString(baseSel("input[type=\"range\"]::-moz-range-track") + " { background: var(--input-bg); border: 1px solid var(--line); height: 8px; border-radius: 0; }\n")
	b.WriteString(baseSel("input[type=\"range\"]::-moz-range-thumb") + " { width: 12px; height: 20px; background: var(--ink); border: 1px solid var(--line); border-radius: 0; cursor: pointer; }\n")
	// 枠 (シェル) は 2005 年の 900px テーブル相当や：角なし、
	// 影なし、ぼかしなし、背景なし (ページの色がそのまま出る)。
	b.WriteString(baseSel(".shell") + " { width: min(900px, 100%); margin: 0 auto; padding: 5px; border: 0; border-radius: 0; background: transparent; box-shadow: none; backdrop-filter: none; }\n")
	// ヒーローと h1 は 2005 年の形や：ヒーローは常に縦積みで
	// h1 を全幅にし、h1 は中央寄せ・左10px+上2pxのアクセント罫・
	// padding 上/左 5px・margin は UA 既定 (0.67em) に戻す。
	// 本番の h1 は margin: 0 やから、戻さへんと詰まってまう。
	// サイズはテーマごとの --h1-size で決めるで。
	b.WriteString(baseSel(".hero") + " { display: block; margin-bottom: 20px; }\n")
	b.WriteString(baseSel(".hero .sub") + " { margin: 0; }\n")
	// 説明文 (.sub) と対象情報 (.meta) の整理や (§2.4.3)。
	// .sub は div.sub, p.sub に絞る：素の .sub やとユーザー管理の
	// button.sub に 0.85rem・muted が漏れてまうからな。
	b.WriteString(baseSel("div.sub", "p.sub") + " { margin: 0; color: var(--muted); font-size: 0.85rem; }\n")
	b.WriteString(baseSel(".meta") + " { color: var(--muted); font-size: 0.85rem; }\n")
	b.WriteString(baseSel("h1") + " { font-size: var(--h1-size); font-weight: 700; text-align: center; border-left: 10px solid var(--accent); border-top: 2px solid var(--accent); padding-top: 5px; padding-left: 5px; margin: 0.67em 0; line-height: 150%; letter-spacing: normal; }\n")
	// 板・メニューの見出し (h2/h3) も 2005 年の形や：本文色＋
	// 左10pxのアクセント罫。h2.menu-src は --ink で正しい挙動やから、
	// :not で外すで。
	b.WriteString(baseSel("h2:not(.menu-src)", "h3") + " { color: var(--ink); border-left: 10px solid var(--accent); padding-left: 5px; }\n")
	// バッジは小さいものに統一するで (§2.5)：--panel-light 地・
	// 本文色・1px 8px・0.78rem や。ヒーローのユーザーバッジは
	// 塗りをやめて .user-line (地なし・太字) にする (§2.4.1)。
	b.WriteString(baseSel(".badge") + " { background: var(--panel-light); color: var(--ink); padding: 1px 8px; font-size: 0.78rem; font-weight: 700; white-space: nowrap; border-radius: 0; }\n")
	b.WriteString(baseSel(".user-line") + " { font-weight: 700; margin-bottom: 8px; }\n")
	b.WriteString(baseSel(".notice") + " { margin: 0 0 20px; padding: 10px; border: 1px solid var(--line); border-left: 4px solid var(--accent); background: var(--panel); border-radius: 0; }\n")
	// D (恒常バナー) は .notice-state や。WishList 49 続編で .notice と
	// 枠・背景を同じ様式に揃えたが、クラス分けとフェード挙動は維持しとる。
	// .warn より前に置くこと：詳細度が同じ (0,2,1) の後勝ちで .notice.warn が
	// 危険色の左罫・危険背景に上書きできるようにするためや。
	b.WriteString(baseSel(".notice-state") + " { margin: 0 0 20px; padding: 10px; border: 1px solid var(--line); border-left: 4px solid var(--accent); background: var(--panel); border-radius: 0; }\n")
	// 警告は .notice / .notice-state の後や：外周 1px 罫を足したうえで
	// 左罫を危険色・背景を危険色にする（エラー画面の .warn 単体でも
	// 外周罫が付き、.notice.warn でも後勝ちで危険色上書きが効くで）。
	b.WriteString(baseSel(".warn") + " { border: 1px solid var(--line); border-left: 4px solid var(--danger); background: var(--danger-bg); border-radius: 0; }\n")
	// 白ベタの面はパネルにするで。
	b.WriteString(baseSel("table", ".empty", "ul.boards", "form.post", "section.card", "article.post", ".panel", ".table-wrap", ".relay") + " { background: var(--panel); border-radius: 0; }\n")
	// 空表示 (F) は中央寄せ・muted・罫なしや (§2.4.6)。
	// 背景 --panel と角 0 は上の規則が決めとる。
	b.WriteString(baseSel(".empty") + " { padding: 40px 24px; text-align: center; color: var(--muted); border: 0; }\n")
	b.WriteString(baseSel("th") + " { background: var(--panel); }\n")
	// ソートバー・編集・保存・削除ボタンは 2005 年の input の扱いや
	// (テーマの入力欄色・罫・本文色・角なし)。オレンジ/ティール塗りの
	// ボタン (選択中) はアクセント背景の上の文字色にするで。
	b.WriteString(baseSel(".sort-bar button") + " { border: 1px solid var(--line); border-radius: 0; padding: 6px 14px; background: var(--input-bg); color: var(--ink); font-weight: 700; cursor: pointer; }\n")
	b.WriteString(baseSel(".sort-bar button.active") + " { background: var(--accent); color: var(--on-accent); border-color: var(--accent); }\n")
	// B: 主操作はアクセント塗り＋ --on-accent 文字で統一する (§2.2.2)。
	// セレクタ一覧はダーク／灰の列挙規則がカバーしとったものと同一や。
	// .edit-toggle.active と .sort-bar button.active は A' の規則が
	// カバーするからここには入れへん。
	// font: inherit は統一性レビュー F6：役割規則が font-size を
	// 決めとらんと、ページ側に font: inherit があるかどうかで
	// UA 既定の 13.3333px 固定と rem 連動に分かれてまうため、
	// B／B'／B'' の役割規則側で明示して全ボタンを rem 連動に
	// 統一する。font-weight 等の個別指定は font より後に置く
	// （shorthand が後勝ちで太さを消してまうため）。
	bTargets := []string{".save-button", "button.add", "form.post button", "form.confirm button", "form.stack button", "table.users button:not(.danger):not(.sub)"}
	b.WriteString(baseSel(bTargets...) + " { font: inherit; background: var(--accent); color: var(--on-accent); border: 1px solid var(--accent); border-radius: 0; padding: 10px 18px; font-weight: 700; cursor: pointer; }\n")
	// B の hover はテーマ別に分ける：ライト／ダーク／auto は
	// --accent-strong、灰だけ --accent や。灰の --accent-strong は
	// #FFFFFF で、共通にすると灰の主操作の hover 地が白になってまう。
	// 灰の既存 hover 規則 (haiThemeRules) は残し、こっちは B 対象
	// セレクタ全体をカバーする。
	var bHoverParts []string
	for _, theme := range []string{"light", "dark", "auto"} {
		for _, tgt := range bTargets {
			bHoverParts = append(bHoverParts, "html[data-theme=\""+theme+"\"] "+tgt+":hover")
		}
	}
	b.WriteString(strings.Join(bHoverParts, ", ") + " { background: var(--accent-strong); }\n")
	var bHaiHoverParts []string
	for _, tgt := range bTargets {
		bHaiHoverParts = append(bHaiHoverParts, "html[data-theme=\"hai\"] "+tgt+":hover")
	}
	b.WriteString(strings.Join(bHaiHoverParts, ", ") + " { background: var(--accent); }\n")
	// フォルダ/日付グループの見出しは h2 の扱いや：中央寄せ・
	// 左10pxのアクセント罫・パネル背景・padding 5px。試作で測ったら
	// font: bold 150% はファミリー無しで無効やったから、
	// 見た目は本文と同じ大きさ・通常太さや (それに合わせるで)。
	b.WriteString(baseSel(".dir-group-header", ".folder-group-header") + " { background: var(--panel); color: var(--ink); text-align: center; border-left: 10px solid var(--accent); border-radius: 0; padding: 5px; font-size: 1rem; font-weight: 400; letter-spacing: normal; }\n")
	// スレカード：既読・未読で分け、角なし・padding 5px は
	// .contents の扱いや。タイトルはリンク色のまま
	// (未読数字だけアクセント色や)。
	b.WriteString(baseSel(".thread-card") + " { background: var(--card-bg); border: 0; border-radius: 0; padding: 5px; }\n")
	b.WriteString(baseSel(".thread-card.has-unread") + " { background: var(--card-unread-bg); }\n")
	b.WriteString(baseSel("tr.has-unread td") + " { background: var(--card-unread-bg); }\n")
	b.WriteString(baseSel(".thread-card:not(.has-unread) .card-title") + " { color: var(--accent-strong); }\n")
	b.WriteString(baseSel(".meta-dir") + " { color: var(--ink); }\n")
	// 未読数字はアクセント色の文字で付ける (バッジの背景はなし)。
	b.WriteString(baseSel(".unread-badge") + " { background: transparent; color: var(--accent); border-radius: 0; }\n")
	// DAT落ちバッジは .arr の扱いや。
	b.WriteString(baseSel(".archived-badge") + " { background: var(--panel-light); border-color: var(--line); color: var(--ink); border-radius: 0; }\n")
	// フォルダ操作と削除ボタンも 2005 年の input の扱いや。
	b.WriteString(baseSel(".folder-delete-button") + " { background: var(--input-bg); color: var(--ink); border-radius: 0; font-size: 1rem; }\n")
	b.WriteString(baseSel(".folder-form button") + " { background: var(--input-bg); color: var(--ink); border: 1px solid var(--line); border-radius: 0; }\n")
	// B': ユーザー管理の button.sub (補助操作) は入力欄色の地・
	// 本文色・罫や (§2.2.3)。
	// 意味づけの定義（統一性レビュー F8）：表の行内ボタンは
	// 「その行の対象への補助操作」やから B' に置き、B はページの
	// 主操作（ユーザー管理やと「追加するで」）だけに使う。
	// 行内ボタンを B に寄せへんのは意図的な格の区別や。
	b.WriteString(baseSel("button.sub") + " { font: inherit; background: var(--input-bg); color: var(--ink); border: 1px solid var(--line); border-radius: 0; font-weight: 700; }\n")
	// B'': 破壊的操作は危険 tint 地・危険文字や (§2.2.4)。
	// padding は 10px 14px が基準で、ページ側の同役割ボタン
	// （ゴミ箱の button.purge、ユーザー管理の button.danger）も
	// 同じ値に揃える（統一性レビュー F7）。例外はスレカード
	// 行内だけ（§10.8、下の例外規則）。
	b.WriteString(baseSel(".delete-button") + " { font: inherit; background: var(--danger-bg); color: var(--danger); border: 1px solid var(--line); border-radius: 0; padding: 10px 14px; font-weight: 700; }\n")
	b.WriteString(baseSel(".delete-button:hover") + " { background: var(--danger-bg); }\n")
	// カード行内のボタンの例外（§10.8、決定 2026-12-20）：
	// スレカードの行では「消すで」（B''）と「保存するで」（B）も、
	// 行の他の操作（フォルダ移動フォームのボタン：6px 10px）と
	// 高さを揃えるため、padding だけ 6px 10px にする。色・役割の
	// 基準は変えへん。カード以外の B／B'' は基準どおり。
	// ページ CSS（threadcards.go）の同名規則は詳細度でこの
	// 役割規則に負けるため、例外も役割規則側に置く（値は
	// threadcards.go 側の宣言と一致させてある）。
	b.WriteString(baseSel(".thread-card .delete-button", ".thread-card .save-button") + " { padding: 6px 10px; }\n")
	b.WriteString(baseSel(".edit-toggle") + " { background: var(--input-bg); color: var(--ink); border-radius: 0; font-weight: 700; }\n")
	b.WriteString(baseSel(".edit-toggle.active") + " { background: var(--accent); color: var(--on-accent); border-color: var(--accent); }\n")
	// a.edit-toggle は削除した (§2.4.1・§2.6.1)：「ゴミ箱やん」は
	// 素のテキストリンクになり、a.edit-toggle を使う箇所が
	// なくなったためや。
	// 履歴ページの行とページャー、スレ画面の細部も揃えるで。
	b.WriteString(baseSel(".row") + " { background: var(--panel); border-radius: 0; }\n")
	b.WriteString(baseSel(".pager a", ".kind-switch a") + " { border-radius: 0; }\n")
	b.WriteString(baseSel(".kind-switch a.active") + " { color: var(--on-accent); background: var(--accent); border-color: var(--accent); }\n")
	b.WriteString(baseSel(".new-chip") + " { background: var(--accent); color: var(--on-accent); border-radius: 0; }\n")
	b.WriteString(baseSel("article.post.new") + " { border-radius: 0; }\n")
	b.WriteString(baseSel(".reply-popup a", ".reply-popup .ng-btn") + " { border-radius: 0; }\n")
	b.WriteString(baseSel(".anchor-popup-bar a") + " { border-radius: 0; }\n")
	b.WriteString(baseSel("mark") + " { border-radius: 0; }\n")
	b.WriteString(baseSel(".thumb-wrap") + " { border-radius: 0; }\n")
	b.WriteString(baseSel(".post-head a.name-link", ".post-head a.trip-link", ".post-head a.filter-link") + " { border-radius: 0; }\n")
	// ヒーロー右ブロックは常に左寄せになったため、960px の
	// media query (左寄せ反転) は削除した (§2.4.1・§2.6.1)。
	return b.String()
}

// themeStyleHTML はテーマ断片や。各ページの <head> へ
// フォント断片と並べて差し込む。--input-bg のライト既定も
// ここで決める (設定画面の bbsmenu 入力欄がインラインで
// var(--input-bg) を使うとるからな)。:root にはライト既定の
// パレット変数も置いとるで (ページ自身の :root より先に
// 差し込まれるけど、ページ側が持っとらん変数だけやから
// 競合はせえへん)。
var themeStyleHTML = "<style>\n" +
	":root { --ink: #1f1b16; --muted: #5d534a; --line: #d8c8b6; --accent: #0f766e; --accent-strong: #115e59; --danger: #b42318; --danger-bg: #fef3f2; --paper: #fffdf8; --input-bg: #fff; --bar-bg: #fffbf5; --bar-active: rgba(15, 118, 110, 0.10); --bar-pressed: rgba(15, 118, 110, 0.16); --page-bg: radial-gradient(circle at top left, rgba(15, 118, 110, 0.18), transparent 26%), radial-gradient(circle at bottom right, rgba(180, 35, 24, 0.14), transparent 22%), linear-gradient(160deg, #fbf6ee 0%, #f3e6d6 52%, #efe3d7 100%); --page: #f6efe3; --panel: #fffbf5; --panel-light: #f3e6d6; --on-accent: #ffffff; --visited: #6b6258; --card-bg: #e8dcc9; --card-unread-bg: #ffffff; --h1-size: clamp(1.5rem, 4vw, 2rem); --font-family: -apple-system, BlinkMacSystemFont, \"Segoe UI\", \"Hiragino Sans\", \"Hiragino Kaku Gothic ProN\", \"Yu Gothic UI\", \"Yu Gothic\", \"Noto Sans JP\", \"Noto Sans CJK JP\", Roboto, sans-serif; }\n" +
	darkThemeRules(`html[data-theme="dark"]`) +
	haiThemeRules(`html[data-theme="hai"]`) +
	baseThemeRules() +
	"@media (prefers-color-scheme: dark) {\n" +
	darkThemeRules(`html[data-theme="auto"]`) +
	"}\n</style>"
