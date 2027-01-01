package app

import (
	"context"
	_ "embed"
	"html/template"
	"log"
	"net/http"

	"github.com/romtenma/monasync/pkg/store"
)

type aboutPageData struct {
	FontStyle         template.HTML
	PublicMode        bool
	ContactEmail      string
	Version           string
	SyncDailyLimit    int64
	UnlockedPostLimit int
}

//go:embed templates/about.html
var rawAboutPageTmpl string

var aboutPageTmpl = template.Must(template.New("about-page").Parse(buildAboutPageTemplate()))

func buildAboutPageTemplate() string {
	tmpl := normalizeLF(rawAboutPageTmpl)
	return replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
}

// handleAboutPage は未ログインでも開ける「このサイトについて」を描く (GET /about)。
// 問い合わせ先は環境変数で設定された場合だけ表示する。
// セッション Cookie が有効な場合だけユーザー名をコンテキストへ載せ、フォントサイズ設定を反映する。
func (s *Server) handleAboutPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	if info, ok, err := s.resolveSession(r); err != nil {
		log.Printf("About 画面のセッション確認でエラーや: %v", err)
	} else if ok {
		ctx = context.WithValue(ctx, authContextKey{}, info)
	}
	renderHTML(w, http.StatusOK, true, aboutPageTmpl, aboutPageData{
		FontStyle:         s.fontStyle(ctx),
		PublicMode:        s.cfg.PublicMode,
		ContactEmail:      s.cfg.ContactEmail,
		Version:           Version,
		SyncDailyLimit:    s.cfg.DailyLimit,
		UnlockedPostLimit: store.UnlockedUserDailyPostLimit,
	}, "About 画面描けんかったわ")
}
