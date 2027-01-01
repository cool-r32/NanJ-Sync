package app

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/store"
)

const (
	sessionCookieName = "nanjsync_session"
	loginErrorMessage = "ID かパスワードが違うで"
)

type loginPageData struct {
	Username    string
	Error       string
	Next        string
	CSRFToken   string
	MailEnabled bool
}

//go:embed templates/login.html
var rawLoginPageTmpl string

var loginPageTmpl = template.Must(template.New("login-page").Parse(buildLoginPageTemplate()))

func buildLoginPageTemplate() string {
	tmpl := normalizeLF(rawLoginPageTmpl)
	return replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
}

// sanitizeNext はログイン後の遷移先を安全な相対パスのみに限定する。
// 「/ で始まり // で始まらない」相対パス以外は "/" に倒す。
// http.Redirect の path.Clean 後に /\host へ化けるドットセグメント＋バックスラッシュや、
// ログイン直後に 405 / 余分な往復になる /logout・/login も "/" に倒す。
func sanitizeNext(raw string) string {
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\\\r\n") {
		return "/"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" {
		return "/"
	}
	if strings.Contains(u.Path, "\\") {
		return "/"
	}
	cleaned := path.Clean(u.Path)
	if !strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "//") || strings.HasPrefix(cleaned, "/\\") {
		return "/"
	}
	switch cleaned {
	case "/login", "/logout", "/signup", "/signup/verify", "/signup/password", "/password-reset", "/password-reset/complete", "/withdraw/confirm", "/favicon.ico", "/favicon-512.png":
		return "/"
	}
	return raw
}

func (s *Server) resolveSession(r *http.Request) (authInfo, bool, error) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return authInfo{}, false, nil
	}
	sess, found, err := s.store.GetSession(r.Context(), cookie.Value)
	if err != nil {
		return authInfo{}, false, err
	}
	if !found {
		return authInfo{}, false, nil
	}
	// 特権判定は環境変数アカウントかどうかだけで決める（DB の is_admin は使わない）。
	if s.cfg.IsEnvAccount(sess.Username) {
		return authInfo{username: sess.Username, isAdmin: true}, true, nil
	}
	user, found, err := s.store.GetUser(r.Context(), sess.Username)
	if err != nil {
		return authInfo{}, false, err
	}
	if !found {
		return authInfo{}, false, nil
	}
	return authInfo{username: user.Username, isAdmin: false}, true, nil
}

// isNavigationRequest は未ログイン時に /login へリダイレクトすべき
// 画面遷移 GET かを判定する。非 HTTPS の LAN 環境などではブラウザが
// Sec-Fetch-Mode を送らないことがあるため（実機確認）、Accept に
// text/html を含む GET も画面遷移として扱う。
func isNavigationRequest(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")), "navigate") {
		return true
	}
	for _, v := range r.Header.Values("Accept") {
		if strings.Contains(strings.ToLower(v), "text/html") {
			return true
		}
	}
	return false
}

// authenticateSession は WebUI 専用のセッション Cookie 認証ガード。
// Basic 認証は一切受け付けず、WWW-Authenticate も返さない。
func (s *Server) authenticateSession(w http.ResponseWriter, r *http.Request) (string, bool) {
	info, ok, err := s.resolveSession(r)
	if err != nil {
		log.Printf("セッションの照合でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return "", false
	}
	if ok {
		*r = *r.WithContext(context.WithValue(r.Context(), authContextKey{}, info))
		return info.username, true
	}
	w.Header().Set("Cache-Control", "no-store")
	if isNavigationRequest(r) {
		next := sanitizeNext(r.URL.RequestURI())
		http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusSeeOther)
		return "", false
	}
	http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
	return "", false
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		_, ok, err := s.resolveSession(r)
		if err != nil {
			log.Printf("ログイン画面のセッション確認でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if ok {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		token := csrfTokenFromContext(r)
		if token == "" {
			token, err = ensureCSRFToken(w, r)
			if err != nil {
				log.Printf("CSRF トークン作れんかったわ: %v", err)
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
		}
		renderHTML(w, http.StatusOK, true, loginPageTmpl, loginPageData{
			Next:        sanitizeNext(r.URL.Query().Get("next")),
			CSRFToken:   token,
			MailEnabled: s.mailEnabled(),
		}, "ログイン画面描けんかったわ")
	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}
		ip := s.clientIPKey(r)
		if s.authRateLimited(ip) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return
		}
		username := r.FormValue("username")
		password := r.FormValue("password")
		next := sanitizeNext(r.FormValue("next"))

		info, verified, err := s.verifyCredentials(r.Context(), username, password)
		if err != nil {
			log.Printf("ログイン認証の照合でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if !verified {
			s.recordAuthFailure(ip)
			logIP := ip
			if logIP == "" {
				logIP = r.RemoteAddr
			}
			log.Printf("ログイン失敗や: ユーザー %q（接続元 %s）", username, logIP)
			token := csrfTokenFromContext(r)
			if token == "" {
				token, err = ensureCSRFToken(w, r)
				if err != nil {
					log.Printf("CSRF トークン作れんかったわ: %v", err)
					http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
					return
				}
			}
			renderHTML(w, http.StatusUnauthorized, true, loginPageTmpl, loginPageData{
				Username:    username,
				Error:       loginErrorMessage,
				Next:        next,
				CSRFToken:   token,
				MailEnabled: s.mailEnabled(),
			}, "ログイン画面描けんかったわ")
			return
		}

		if old, err := r.Cookie(sessionCookieName); err == nil && old.Value != "" {
			if derr := s.store.DeleteSession(r.Context(), old.Value); derr != nil {
				log.Printf("旧セッションの削除でエラーや: %v", derr)
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
		}

		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			log.Printf("セッショントークン生成でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		token := hex.EncodeToString(raw)
		if err := s.store.CreateSession(r.Context(), token, info.username, store.SessionTTL); err != nil {
			log.Printf("セッション保存でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    token,
			Path:     "/",
			HttpOnly: true,
			Secure:   r.TLS != nil,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   int(store.SessionTTL / time.Second),
		})
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, next, http.StatusSeeOther)
	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		if err := s.store.DeleteSession(r.Context(), cookie.Value); err != nil {
			log.Printf("ログオフ時のセッション削除でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
