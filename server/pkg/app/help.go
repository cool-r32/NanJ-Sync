package app

import (
	_ "embed"
	"html/template"
	"log"
	"net/http"

	"github.com/romtenma/monasync/pkg/store"
)

type helpPageData struct {
	TabBar             template.HTML
	AppHeader          template.HTML
	FontStyle          template.HTML
	ForkCredit         template.HTML
	Theme              string
	PublicMode         bool
	SyncDailyLimit     int64
	UnlockedPostLimit  int
	PostAllowed        bool
	PostUnavailable    bool
	MailAccountEnabled bool
}

//go:embed templates/help.html
var rawHelpPageTmpl string

var helpPageTmpl = template.Must(template.New("help-page").Parse(buildHelpPageTemplate()))

func buildHelpPageTemplate() string {
	tmpl := normalizeLF(rawHelpPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	return replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", "{{.ForkCredit}}")
}

// handleHelpPage はログイン中ユーザー向けの機能ガイドを描く (GET /help)。
func (s *Server) handleHelpPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	_, postAllowed, postUnavailable, err := s.postAccess(ctx, username)
	if err != nil {
		log.Printf("書き込み権限の確認に失敗: user=%s err=%v", username, err)
		postUnavailable = true
		postAllowed = false
	}
	mailAccountEnabled := false
	if s.mailEnabled() && !s.cfg.IsEnvAccount(username) && s.store != nil {
		if u, found, uerr := s.store.GetUser(ctx, username); uerr != nil {
			log.Printf("ユーザー情報の取得に失敗: user=%s err=%v", username, uerr)
		} else if found && u.Email != "" {
			mailAccountEnabled = true
		}
	}
	renderHTML(w, http.StatusOK, true, helpPageTmpl, helpPageData{
		TabBar:             tabBarHTML("", s.unreadTotal(ctx, username)),
		AppHeader:          s.appHeader(r),
		FontStyle:          s.fontStyle(ctx),
		ForkCredit:         s.forkCredit(),
		Theme:              s.themeName(ctx),
		PublicMode:         s.cfg.PublicMode,
		SyncDailyLimit:     s.cfg.DailyLimit,
		UnlockedPostLimit:  store.UnlockedUserDailyPostLimit,
		PostAllowed:        postAllowed,
		PostUnavailable:    postUnavailable,
		MailAccountEnabled: mailAccountEnabled,
	}, "ヘルプ画面描けんかったわ")
}
