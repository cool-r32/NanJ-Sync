package app

import (
	_ "embed"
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
	AppHeader template.HTML
	FontStyle template.HTML
	Theme     string
}

//go:embed templates/menu.html
var rawMenuPageTmpl string

var menuPageTmpl = template.Must(template.New("menu-page").Funcs(template.FuncMap{"urlquery": url.QueryEscape}).Parse(buildMenuPageTemplate()))

func buildMenuPageTemplate() string {
	tmpl := normalizeLF(rawMenuPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	return replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", forkCreditHTML())
}

// handleMenuPage は BBS メニューブラウザを出すやつや (GET /boards/menu)。
func (s *Server) handleMenuPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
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

	renderHTML(w, http.StatusOK, true, menuPageTmpl, menuPageData{
		Menus:     sections,
		TabBar:    tabBarHTML(tabBoards, s.unreadTotal(r.Context(), username)),
		AppHeader: s.appHeader(r),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}, "メニュー画面描けんかったわ")
}

// コンパイル時チェックや: dat.Service が menu インターフェースを満たしとること。
var _ menuFetcher = (*dat.Service)(nil)
