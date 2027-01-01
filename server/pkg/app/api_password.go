package app

import (
	_ "embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/store"
)

type apiPasswordPageData struct {
	IsEnvAccount        bool
	EnvAPIPasswordSet   bool
	PublicMode          bool
	HasAPIPassword      bool
	APIPasswordIssuedAt string
	IssuedToken         string
	Message             string
	Error               string
	TabBar              template.HTML
	AppHeader           template.HTML
	FontStyle           template.HTML
	ForkCredit          template.HTML
	Theme               string
	CSRFToken           string
}

//go:embed templates/api_password.html
var rawAPIPasswordPageTmpl string

var apiPasswordPageTmpl = template.Must(template.New("api-password-page").Parse(buildAPIPasswordPageTemplate()))

func buildAPIPasswordPageTemplate() string {
	tmpl := normalizeLF(rawAPIPasswordPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", "{{.ForkCredit}}")
	return replaceOnceOrPanic(tmpl, "/*__NOTICE_JS__*/", autoDismissNoticeJS("api-password-message"))
}

func formatAPIPasswordIssuedAt(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.In(time.Local).Format("2006/01/02 15:04:05")
	}
	return trimmed
}

func (s *Server) apiPasswordStatusFor(r *http.Request, username string) (isEnv bool, envSet bool, hasAPI bool, issuedAt string, err error) {
	if acc, ok := s.cfg.EnvAccountByUsername(username); ok {
		return true, acc.APIPassword != "", false, "", nil
	}
	u, found, gerr := s.store.GetUser(r.Context(), username)
	if gerr != nil {
		return false, false, false, "", gerr
	}
	if !found {
		return false, false, false, "", nil
	}
	return false, false, u.HasAPIPassword, formatAPIPasswordIssuedAt(u.APIPasswordIssuedAt), nil
}

func (s *Server) renderAPIPasswordPage(w http.ResponseWriter, r *http.Request, status int, username, issuedToken, msg, errMsg string) {
	isEnv, envSet, hasAPI, issuedAt, err := s.apiPasswordStatusFor(r, username)
	if err != nil {
		log.Printf("API パスワード状態取れんかったわ: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	token := csrfTokenFromContext(r)
	if token == "" {
		var terr error
		token, terr = ensureCSRFToken(w, r)
		if terr != nil {
			log.Printf("CSRF トークン作れんかったわ: %v", terr)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
	}
	ctx := r.Context()
	renderHTML(w, status, true, apiPasswordPageTmpl, apiPasswordPageData{
		IsEnvAccount:        isEnv,
		EnvAPIPasswordSet:   envSet,
		PublicMode:          s.cfg.PublicMode,
		HasAPIPassword:      hasAPI,
		APIPasswordIssuedAt: issuedAt,
		IssuedToken:         issuedToken,
		Message:             msg,
		Error:               errMsg,
		TabBar:              tabBarHTML(tabSettings, s.unreadTotal(ctx, username)),
		AppHeader:           s.appHeader(r),
		FontStyle:           s.fontStyle(ctx),
		ForkCredit:          s.forkCredit(),
		Theme:               s.themeName(ctx),
		CSRFToken:           token,
	}, "API パスワード画面描けんかったわ")
}

// handleAPIPassword は同期 API（Basic 認証）専用パスワードの管理画面と操作を扱う。
// 発行・再発行時の平文トークンは POST の 200 OK（Cache-Control: no-store）応答内でのみ 1 回表示する。
func (s *Server) handleAPIPassword(w http.ResponseWriter, r *http.Request) {
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.renderAPIPasswordPage(w, r, http.StatusOK, username, "", r.URL.Query().Get("message"), r.URL.Query().Get("error"))

	case http.MethodPost:
		if s.cfg.IsEnvAccount(username) {
			http.Error(w, "管理者の API パスワードは .env で設定するんや", http.StatusForbidden)
			return
		}
		if err := r.ParseForm(); err != nil {
			s.renderAPIPasswordPage(w, r, http.StatusBadRequest, username, "", "", "入力が読めんかったわ")
			return
		}
		ip := s.clientIPKey(r)
		if s.authRateLimited(ip) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return
		}
		action := r.FormValue("action")
		switch action {
		case "issue":
		case "rotate", "revoke":
			if r.FormValue("confirm") != "1" {
				s.renderAPIPasswordPage(w, r, http.StatusBadRequest, username, "", "", "確認チェックを入れてや")
				return
			}
		default:
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}

		currentPassword := r.FormValue("current_password")
		_, verified, err := s.store.VerifyUserPassword(r.Context(), username, currentPassword)
		if err != nil {
			log.Printf("API パスワード操作の本人確認エラーや (ユーザー %q): %v", username, err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if !verified {
			s.recordAuthFailure(ip)
			s.renderAPIPasswordPage(w, r, http.StatusUnauthorized, username, "", "", "現在のログイン用パスワードが違うで")
			return
		}

		switch action {
		case "issue":
			rawToken, _, err := s.store.IssueUserAPIPasswordIfUnset(r.Context(), username)
			if err != nil {
				if errors.Is(err, store.ErrAPIPasswordAlreadyIssued) {
					s.renderAPIPasswordPage(w, r, http.StatusBadRequest, username, "", "", "もう発行済みやで。変えるときは「再発行するで」から確認チェックを入れてや")
					return
				}
				if errors.Is(err, store.ErrUserNotFound) {
					http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
					return
				}
				log.Printf("API パスワード発行エラーや (ユーザー %q): %v", username, err)
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
			// トークン平文はログへ絶対に記録しない。
			log.Printf("API パスワード発行や: ユーザー %q", username)
			s.renderAPIPasswordPage(w, r, http.StatusOK, username, rawToken, "", "")
		case "rotate":
			rawToken, _, err := s.store.IssueUserAPIPassword(r.Context(), username)
			if err != nil {
				if errors.Is(err, store.ErrUserNotFound) {
					http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
					return
				}
				log.Printf("API パスワード発行エラーや (ユーザー %q): %v", username, err)
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
			// トークン平文はログへ絶対に記録しない。
			log.Printf("API パスワード再発行や: ユーザー %q", username)
			s.renderAPIPasswordPage(w, r, http.StatusOK, username, rawToken, "", "")
		case "revoke":
			if err := s.store.RevokeUserAPIPassword(r.Context(), username); err != nil {
				if errors.Is(err, store.ErrUserNotFound) {
					http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
					return
				}
				log.Printf("API パスワード無効化エラーや (ユーザー %q): %v", username, err)
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
			log.Printf("API パスワード無効化や: ユーザー %q", username)
			redirectWithFlash(w, r, "/settings/api-password", "message", "API パスワードを無効化したで。これからはログイン用パスワードで同期できるで")
		}

	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}
