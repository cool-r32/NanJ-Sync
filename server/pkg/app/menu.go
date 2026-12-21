package app

import (
	"html/template"
	"log"
	"net/http"
	"net/url"

	"github.com/romtenma/monasync/pkg/dat"
)

// BBS メニューブラウザ (WishList 05) や: 設定済みの bbsmenu
// (WishList 04 の設定; WishList 10 から最大5件) を、設定順に
// メニューごとにグループ化した板のカテゴリ一覧として描く。
// まだお気に入りの無い板を見つけるためや。板を選んだら
// 既存の板ページに着く — お気に入りのスレ URL やなく板
// トップ URL で指す形や — そこでスレをいつもの方法
// (Dir=★) で追加できるで。メニュー自体は DAT フェッチャの
// メニューキャッシュから来る。板の引っ越し解決が維持しとる
// のと同じ取得やから、ブラウズが増やすリクエストはメニュー
// 自身の TTL 分だけや。読み込みに失敗したメニューは自分の
// セクションに注記が出るだけで、ページ全体が失敗するのは
// 全メニュー失敗のときだけや。単一メニュー時代のページと
// 同じやで

type menuBoardLink struct {
	Name string
	Host string
	URL  string // この板の /board URL や
}

type menuCategorySection struct {
	Name   string
	Boards []menuBoardLink
}

type menuSourceSection struct {
	URL        string
	Failed     bool
	Categories []menuCategorySection
}

type menuPageData struct {
	Menus     []menuSourceSection
	TabBar    template.HTML
	FontStyle template.HTML
	Theme     string
}

var menuPageTmpl = template.Must(template.New("menu-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>なんJ Sync — メニューから板を探すで</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; --accent-strong: #115e59; }
    * { box-sizing: border-box; }
    body { margin: 0; padding-bottom: 88px; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    /* h1・nav.links・.menu-failed のページ規則は削除した
       （§2.6.2・§2.4.4・§2.3）：h1 と nav.links はベース
       （theme.go）が同じ項目を決めており（nav.links の色は
       --accent から --accent-strong に揃う）、取得失敗表示は
       .menu-failed から notice notice-state（ベースの D 規則）
       に変えたためや。h2・h3 は色だけ削除し（ベースが本文色に
       決める）、サイズ・margin は残す。説明文は .meta から
       .sub に変えた（§2.4.3）ため .meta 規則も削除した。
       ul.boards は角・背景を削除し罫だけ残す。.empty は
       ベースの F 規則に移し、ページ規則は同一内容のため
       削除した。h2.menu-src はベースの
       h2 規則から除外されとるため残す。 */
    h2 { font-size: 1.05rem; margin: 22px 0 8px; }
    h2.menu-src { font-size: 0.95rem; margin: 26px 0 4px; color: var(--ink); word-break: break-all; }
    h3 { font-size: 1.0rem; margin: 18px 0 8px; }
    ul.boards { list-style: none; margin: 0; padding: 0; border: 1px solid var(--line); overflow: hidden; }
    ul.boards li { border-bottom: 1px solid var(--line); }
    ul.boards li:last-child { border-bottom: 0; }
    ul.boards a { display: block; padding: 9px 12px; color: var(--accent-strong); font-weight: 700; text-decoration: none; }
    ul.boards a:active { background: var(--bar-active); }
    .host { color: var(--muted); font-size: 0.85rem; font-weight: 400; }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/boards">← 板一覧やで</a></nav>
    <h1>メニューから板を探すで</h1>
    <div class="sub">bbsmenu の板一覧やで。板を選んだらスレ一覧が開いて、そのままお気に入りに追加できるで</div>
    {{range .Menus}}
    <h2 class="menu-src">{{.URL}}</h2>
    {{if .Failed}}
    <div class="notice notice-state">このメニュー取れんかったわ…</div>
    {{else}}
    {{range .Categories}}
    {{if .Name}}<h3>{{.Name}}</h3>{{end}}
    <ul class="boards">
      {{range .Boards}}
      <li><a href="{{.URL}}">{{.Name}} <span class="host">({{.Host}})</span></a></li>
      {{end}}
    </ul>
    {{else}}
    <div class="empty">板あらへんわ</div>
    {{end}}
    {{end}}
    {{end}}
` + forkCreditHTML() + `
  </main>
  {{.TabBar}}
</body>
</html>`))

// handleMenuPage は BBS メニューブラウザを出すやつや (GET /boards/menu)。
func (s *Server) handleMenuPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !sameOriginRequest(r) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}

	if s.menu == nil {
		s.renderBoardError(w, r, http.StatusServiceUnavailable, "メニューの表示はこのサーバーでは使えんのや")
		return
	}

	// メニューの場所はリクエストユーザーの設定や (WishList 06)。
	// 設定が取れんかったら空で渡して、デフォルトメニューに
	// フォールバックさせるんやで
	menuURLs, err := s.store.BBSMenuURLs(r.Context(), username)
	if err != nil {
		log.Printf("bbsmenu URL 設定取れんかったわ: %v", err)
	}
	sources := s.menu.FetchMenus(r.Context(), menuURLs)
	sections := make([]menuSourceSection, 0, len(sources))
	anyLoaded := false
	for _, source := range sources {
		section := menuSourceSection{URL: source.URL, Failed: source.Failed}
		if !source.Failed {
			anyLoaded = true
		}
		for _, category := range source.Categories {
			cat := menuCategorySection{Name: category.Name}
			for _, board := range category.Boards {
				cat.Boards = append(cat.Boards, menuBoardLink{
					Name: board.Name,
					Host: board.Location.Host,
					URL:  "/board?boardurl=" + url.QueryEscape(board.Location.BoardURL()),
				})
			}
			section.Categories = append(section.Categories, cat)
		}
		sections = append(sections, section)
	}
	if !anyLoaded {
		// 設定済みメニューが全部失敗した: WishList 10 より前の
		// 全滅パスや
		log.Printf("メニュー全滅や: 設定済み %d 件ぜんぶ取れんかったわ", len(sources))
		s.renderBoardError(w, r, http.StatusBadGateway, "BBSメニュー取れんかったわ… 時間おいてもう一回やってや")
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := menuPageTmpl.Execute(w, menuPageData{
		Menus:     sections,
		TabBar:    tabBarHTML(tabBoards, s.unreadTotal(r.Context(), username)),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}); err != nil {
		log.Printf("メニュー画面描けんかったわ: %v", err)
	}
}

// コンパイル時チェックや: dat.Service が menu インターフェースを満たしとること。
var _ menuFetcher = (*dat.Service)(nil)
