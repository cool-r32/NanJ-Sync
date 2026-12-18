package app

import (
	"bytes"
	"context"
	"html/template"
	"log"

	"github.com/romtenma/monasync/pkg/store"
)

// 下部タブバーは ChMate の下部メニューを WebUI のトップ
// レベル画面へ持ってきたやつや: スレ (お気に入りリスト)、
// 未読 (未読だけのリスト。ChMate がタブの下に出す未読合計
// 付き)、板 (板一覧)、ゴミ箱 (ゴミ箱)、履歴 (読み込み履歴と
// 書き込み履歴を中で切り替える1つのタブ)、設定 (設定) や。
// ChMate は履歴と書込履歴を別タブにしとるけど、WebUI は
// WishList 18 で1つの履歴タブにまとめたんや。
// 履歴の土台が無かった頃はその2つをわざと外しとったんやで。
//
// バーは各トップレベルページへサーバー側で描き込む (スレ
// 画面は例外: あっちのフロートバーが専用ナビや)。未読合計は
// 描画時に store から計算して、リスト系ページは no-store で
// 出すから、スレから戻ったら数字は今の状態であって、ページ
// を最初に開いたときの数字やないで。
//
// バーの CSS は iOS WebKit が絡む所ではスレ画面のフロート
// バーに倣っとる: 合成レイヤーが確実に描けるよう
// position:fixed に translateZ(0)、ホームインジケータを
// 避ける safe-area-inset-bottom のパディング、ほんで
// backdrop-filter なしのほぼ不透明な背景や。タブのラベルは
// わざと折り返し可にしとる: 6 タブになって狭い画面では
// 「ゴミ箱やん」が1行に収まらへんから、nowrap やと隣の
// タブへはみ出して重なるんや。折り返したらバーが少し
// 高くなるだけやで (WishList 18 のセルフレビューで発覚)
const tabBarCSS = `
    nav.tabbar { position: fixed; left: 0; right: 0; bottom: 0; z-index: 20; display: flex; background: var(--bar-bg); -webkit-transform: translateZ(0); transform: translateZ(0); border-top: 1px solid var(--line); padding-bottom: env(safe-area-inset-bottom); box-shadow: 0 -2px 10px rgba(77, 57, 36, 0.08); }
    nav.tabbar a { flex: 1 1 0; min-width: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 1px; padding: 8px 2px 7px; color: var(--muted); font-weight: 700; font-size: 0.92rem; line-height: 1.25; text-decoration: none; }
    nav.tabbar a.active { color: var(--accent-strong); background: var(--bar-active); box-shadow: inset 0 2px 0 var(--accent); }
    nav.tabbar a:active { background: var(--bar-pressed); }
    nav.tabbar .tab-count { font-size: 0.78rem; line-height: 1.1; color: var(--accent); font-feature-settings: "tnum" 1; }
    nav.tabbar a.active .tab-count { color: var(--accent-strong); }
`

// forkCreditHTML はメイン画面の足元に出す帰属表示の行や:
// このサーバーは なんJ Sync で MonaSync のフォークや、
// という行で、上流プロジェクトとこのフォーク自身の
// リポジトリへリンクしとる。ページごとのデータを持たん固定
// 断片で、それを出すテンプレートへ、tabBarCSS が各々の
// スタイルへ連結されるのと同じ方法で連結される。色は
// ページ自身の CSS 変数 (--muted, --accent-strong) に乗る。
// 両ページともそれを定義しとるで。末尾にバージョン (v1.1.0
// みたいな) を出す — UI のバージョン表示や。
func forkCreditHTML() string {
	return `<footer style="margin-top: 22px; color: var(--muted); font-size: 0.85rem;">なんJ Sync やで — <a href="https://github.com/romtenma/monasync" target="_blank" rel="noopener" style="color: var(--accent-strong); font-weight: 700;">MonaSync</a> のフォークや · ソースは <a href="https://github.com/cool-r32/NanJ-Sync" target="_blank" rel="noopener" style="color: var(--accent-strong); font-weight: 700;">github.com/cool-r32/NanJ-Sync</a> やで · v` + Version + `</footer>`
}

// tabBarHTML の active 引数用のタブ識別子や
const (
	tabThreads  = "threads"
	tabUnread   = "unread"
	tabBoards   = "boards"
	tabTrash    = "trash"
	tabHistory  = "history"
	tabSettings = "settings"
)

type tabBarData struct {
	Active      string
	UnreadTotal int64
}

var tabBarTmpl = template.Must(template.New("tabbar").Parse(`<nav class="tabbar"><a href="/"{{if eq .Active "threads"}} class="active" aria-current="page"{{end}}>スレやん</a><a href="/unread"{{if eq .Active "unread"}} class="active" aria-current="page"{{end}}>未読やん<span class="tab-count">{{.UnreadTotal}}</span></a><a href="/boards"{{if eq .Active "boards"}} class="active" aria-current="page"{{end}}>板やん</a><a href="/trash"{{if eq .Active "trash"}} class="active" aria-current="page"{{end}}>ゴミ箱やん</a><a href="/history"{{if eq .Active "history"}} class="active" aria-current="page"{{end}}>履歴やん</a><a href="/settings"{{if eq .Active "settings"}} class="active" aria-current="page"{{end}}>設定やん</a></nav>`))

// tabBarHTML は下部タブバーを描くやつや。指定タブをアクティブ
// にして、未読合計は未読やんタブの下に出すで
func tabBarHTML(active string, unreadTotal int64) template.HTML {
	var buf bytes.Buffer
	if err := tabBarTmpl.Execute(&buf, tabBarData{Active: active, UnreadTotal: unreadTotal}); err != nil {
		log.Printf("タブバー描けんかったわ: %v", err)
		return ""
	}
	return template.HTML(buf.String())
}

// totalUnread はお気に入りリスト全体の未読数 (Count − Read、
// スレごとにゼロで切り上げ) を合計するやつや — ChMate が
// 自分の未読タブの下に出す数字やで
func totalUnread(threads []store.ThreadRecord) int64 {
	var total int64
	for _, thread := range threads {
		total += thread.Unread()
	}
	return total
}

// unreadTotal はユーザーのお気に入りを読み込んで未読数を
// 合計するやつや。リストをまだ持っとらんページ用や。store の
// エラー時は 0 に落とす (ログ付き): バーのせいでページが
// 落ちるようなことは絶対あかんで
func (s *Server) unreadTotal(ctx context.Context, username string) int64 {
	threads, err := s.store.ListThreads(ctx, username)
	if err != nil {
		log.Printf("タブバーの未読合計取れんかったわ: %v", err)
		return 0
	}
	return totalUnread(threads)
}
