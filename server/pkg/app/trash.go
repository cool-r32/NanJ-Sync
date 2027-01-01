package app

import (
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
)

type trashPageData struct {
	Username string
	Message  string
	// Error は失敗文言（D）。?error= で受けて .notice-state で
	// 描く（§2.3）。成功文言の Message（E、?message=）とは分ける。
	Error           string
	ConfirmPurgeURL string
	Trashed         []store.DeletedThreadRecord
	TabBar          template.HTML
	AppHeader       template.HTML
	FontStyle       template.HTML
	ForkCredit      template.HTML
	Theme           string
	CSRFToken       string
}

//go:embed templates/trash.html
var rawTrashPageTmpl string

var trashPageTmpl = template.Must(template.New("trash-page").Parse(buildTrashPageTemplate()))

func buildTrashPageTemplate() string {
	tmpl := normalizeLF(rawTrashPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", "{{.ForkCredit}}")
	return replaceOnceOrPanic(tmpl, "/*__NOTICE_JS__*/", autoDismissNoticeJS("trash-message"))
}

func (s *Server) handleTrashPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	trashed, err := s.store.ListTrashedThreads(r.Context(), username)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("ゴミ箱一覧取れんかったわ: %v", err)
		return
	}

	// 他のタブバー画面と同じく no-store: 戻る/進むで復元されたら
	// 再リクエストが走るため、ゴミ箱の中身もタブバーの未読合計も
	// 今の状態が出る
	renderHTML(w, http.StatusOK, true, trashPageTmpl, trashPageData{
		Username:        username,
		Message:         r.URL.Query().Get("message"),
		Error:           r.URL.Query().Get("error"),
		ConfirmPurgeURL: strings.TrimSpace(r.URL.Query().Get("confirm_purge")),
		Trashed:         trashed,
		TabBar:          tabBarHTML(tabTrash, s.unreadTotal(r.Context(), username)),
		AppHeader:       s.appHeader(r),
		FontStyle:       s.fontStyle(r.Context()),
		ForkCredit:      s.forkCredit(),
		Theme:           s.themeName(r.Context()),
		CSRFToken:       csrfTokenFromContext(r),
	}, "ゴミ箱画面描けんかったわ")
}

func (s *Server) handleRestoreThread(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	threadURL := strings.TrimSpace(r.FormValue("url"))
	if threadURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	restored, err := s.store.RestoreThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("スレ戻せんかったわ: %v", err)
		return
	}

	if restored {
		redirectWithFlash(w, r, "/trash", "message", "戻したで。次の同期で端末にも戻るで")
		return
	}
	redirectWithFlash(w, r, "/trash", "error", "戻せんかったわ")
}

func (s *Server) handlePurgeThread(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	threadURL := strings.TrimSpace(r.FormValue("url"))
	if threadURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	// confirm=1 が無い POST では絶対に削除せず、対象行の確認状態へ戻す。
	if r.FormValue("confirm") != "1" {
		http.Redirect(w, r, "/trash?confirm_purge="+url.QueryEscape(threadURL), http.StatusSeeOther)
		return
	}

	purged, err := s.store.PurgeTrashedThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("スレ完全削除できんかったわ: %v", err)
		return
	}

	if purged {
		redirectWithFlash(w, r, "/trash", "message", "完全に消したで。もう戻らへんで")
		return
	}
	redirectWithFlash(w, r, "/trash", "error", "ゴミ箱にあらへんかったわ")
}
