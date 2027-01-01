package app

import (
	"bytes"
	"context"
	"html/template"
	"log"

	"github.com/romtenma/monasync/pkg/store"
)

// 下部タブバーは ChMate の下部メニューを WebUI のトップ
// レベル画面へ持ってきたもの: スレ (お気に入りリスト)、
// 未読 (未読だけのリスト。ChMate がタブの下に出す未読合計
// 付き)、板 (板一覧)、ゴミ箱 (ゴミ箱)、履歴 (読み込み履歴と
// 書き込み履歴を中で切り替える1つのタブ)、設定 (設定)。
// ChMate は履歴と書込履歴を別タブにしているが、WebUI は
// WishList 18 で1つの履歴タブにまとめた。
// 履歴の土台が無かった頃はその2つをあえて外していた。
//
// バーは各トップレベルページへサーバー側で描き込む (スレ
// 画面は例外: そちらのフロートバーが専用ナビ)。未読合計は
// 描画時に store から計算して、リスト系ページは no-store で
// 出すため、スレから戻ると数字は今の状態であり、ページ
// を最初に開いたときの数字ではない。
//
// バーの CSS は iOS WebKit が絡む所ではスレ画面のフロート
// バーに倣っている: 合成レイヤーが確実に描けるよう
// position:fixed に translateZ(0)、ホームインジケータを
// 避ける safe-area-inset-bottom のパディング、そして
// backdrop-filter なしのパネル背景。タブのラベルは
// あえて折り返し可にしている: 6 タブになって狭い画面では
// 「ゴミ箱やん」が1行に収まらないため、nowrap だと隣の
// タブへはみ出して重なる。折り返すとバーが少し
// 高くなるだけ (WishList 18 のセルフレビューで発覚)
// 形は 2005 年の .menu 扱い (パネル色・padding 5px・影なし・
// 角なし) で、選択中のタブだけアクセント塗り。
const tabBarCSS = `
    nav.tabbar { position: fixed; left: 0; right: 0; bottom: 0; z-index: 20; display: flex; background: var(--bar-bg); -webkit-transform: translateZ(0); transform: translateZ(0); padding: 5px; padding-bottom: env(safe-area-inset-bottom); }
    nav.tabbar a { flex: 1 1 0; min-width: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 1px; padding: 8px 2px 7px; color: var(--accent-strong); font-weight: 700; font-size: 0.92rem; line-height: 1.25; text-decoration: none; }
    nav.tabbar a.active { color: var(--on-accent); background: var(--accent); }
    nav.tabbar a:active { background: var(--bar-pressed); }
    nav.tabbar .tab-count { font-size: 0.78rem; line-height: 1.1; font-feature-settings: "tnum" 1; }
`

// forkCreditHTML はメイン画面の足元に出す帰属表示の行:
// このサーバーは なんJ Sync で MonaSync のフォーク、
// という行で、上流プロジェクトとこのフォーク自身の
// リポジトリへリンクしている。ページごとのデータを持たない固定
// 断片で、それを出すテンプレートへ、tabBarCSS が各々の
// スタイルへ連結されるのと同じ方法で連結される。色は
// ページ自身の CSS 変数 (--muted, --accent-strong) に乗る。
// 両ページともそれを定義している。末尾にバージョン (v1.9.0
// のようなもの) を出す — UI のバージョン表示。
// forkCreditHTML は通常モード（ローカル運用）向けの帰属表示を返す。
func forkCreditHTML() string {
	return string(forkCreditHTMLForMode(false))
}

// forkCreditHTMLForMode は運用モードに応じたフッターの帰属表示とバージョンを返す。
// 外部公開モード（publicMode=true）では、公開版のソース自体が GitHub にあるように
// 読めないよう「自分で立てるローカル版」の表記へ切り替える。
func forkCreditHTMLForMode(publicMode bool) template.HTML {
	linkText := `ソースは <a href="https://github.com/cool-r32/NanJ-Sync" target="_blank" rel="noopener" style="color: var(--accent-strong); font-weight: 700;">github.com/cool-r32/NanJ-Sync</a> やで`
	if publicMode {
		linkText = `自分で立てるローカル版は <a href="https://github.com/cool-r32/NanJ-Sync" target="_blank" rel="noopener" style="color: var(--accent-strong); font-weight: 700;">github.com/cool-r32/NanJ-Sync</a> にあるで`
	}
	return template.HTML(`<footer style="margin-top: 22px; color: var(--muted); font-size: 0.85rem;">なんJ Sync やで — <a href="https://github.com/romtenma/monasync" target="_blank" rel="noopener" style="color: var(--accent-strong); font-weight: 700;">MonaSync</a> のフォークや · ` + linkText + ` · v` + Version + ` · <a href="/about" style="color: var(--accent-strong); font-weight: 700;">このサイトについてやで</a></footer>`)
}

// forkCredit はサーバー設定の PublicMode に応じたフッター HTML を返す。
func (s *Server) forkCredit() template.HTML {
	return forkCreditHTMLForMode(s.cfg.PublicMode)
}

// tabBarHTML の active 引数用のタブ識別子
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

var tabBarTmpl = template.Must(template.New("tabbar").Parse(`<nav class="tabbar"><a href="/"{{if eq .Active "threads"}} class="active" aria-current="page"{{end}}>スレやん</a><a href="/?unread=1"{{if eq .Active "unread"}} class="active" aria-current="page"{{end}}>未読やん<span class="tab-count" data-total-unread="{{.UnreadTotal}}">{{.UnreadTotal}}</span></a><a href="/boards"{{if eq .Active "boards"}} class="active" aria-current="page"{{end}}>板やん</a><a href="/trash"{{if eq .Active "trash"}} class="active" aria-current="page"{{end}}>ゴミ箱やん</a><a href="/history"{{if eq .Active "history"}} class="active" aria-current="page"{{end}}>履歴やん</a><a href="/settings"{{if eq .Active "settings"}} class="active" aria-current="page"{{end}}>設定やん</a></nav>`))

// tabBarHTML は下部タブバーを描く。指定タブをアクティブ
// にして、未読合計は「未読やん」タブの下に出す
func tabBarHTML(active string, unreadTotal int64) template.HTML {
	var buf bytes.Buffer
	if err := tabBarTmpl.Execute(&buf, tabBarData{Active: active, UnreadTotal: unreadTotal}); err != nil {
		log.Printf("タブバー描けんかったわ: %v", err)
		return ""
	}
	return template.HTML(buf.String())
}

// totalUnread はお気に入りリスト全体の未読数 (Count − Read、
// スレごとにゼロで切り上げ) を合計する — ChMate が
// 自分の未読タブの下に出す数字
func totalUnread(threads []store.ThreadRecord) int64 {
	var total int64
	for _, thread := range threads {
		total += thread.Unread()
	}
	return total
}

// unreadTotal はユーザーのお気に入りを読み込んで未読数を
// 合計する。リストをまだ持っていないページ用。store の
// エラー時は 0 に落とす (ログ付き): バーのせいでページが
// 落ちるようなことは絶対に避ける
func (s *Server) unreadTotal(ctx context.Context, username string) int64 {
	threads, err := s.store.ListThreads(ctx, username)
	if err != nil {
		log.Printf("タブバーの未読合計取れんかったわ: %v", err)
		return 0
	}
	return totalUnread(threads)
}
