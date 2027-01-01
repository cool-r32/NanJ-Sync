package app

import (
	_ "embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/mailer"
	"github.com/romtenma/monasync/pkg/store"
)

const (
	errMsgWithdrawTokenInvalid = "その退会確認リンクは無効か期限切れやで。設定画面からもう一回申し込んでや"
	errMsgWithdrawWrongUser    = "別のユーザーでログイン中やから手続きできへんで。ログオフするか、正しいユーザーで開き直してや"
	msgWithdrawMailSent        = "退会確認メールを送ったで。メール内のURLから確定してや"
)

type withdrawConfirmPageData struct {
	Username  string
	Token     string
	Error     string
	Invalid   bool
	Done      bool
	CSRFToken string
}

//go:embed templates/withdraw_confirm.html
var rawWithdrawConfirmPageTmpl string

var withdrawConfirmPageTmpl = template.Must(template.New("withdraw-confirm-page").Parse(buildAuthFlowTemplate(rawWithdrawConfirmPageTmpl)))

func redirectWithdrawError(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/settings?withdraw_error="+url.QueryEscape(msg)+"#account-withdraw", http.StatusSeeOther)
}

func (s *Server) handleSettingsWithdraw(w http.ResponseWriter, r *http.Request) {
	if !s.mailEnabled() {
		s.renderFeatureDisabled(w)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	// 環境変数アカウントは DB に存在せずセルフ退会対象外のため 403。
	if s.cfg.IsEnvAccount(username) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	user, found, err := s.store.GetUser(r.Context(), username)
	if err != nil {
		log.Printf("退会申込時のユーザー取得でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if !found || user.Email == "" {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}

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
	// 発行系 POST は成功・失敗を問わず IP レート制限へカウントする。
	s.recordAuthFailure(ip)

	currentPassword := r.FormValue("current_password")
	_, verified, err := s.store.VerifyUserPassword(r.Context(), username, currentPassword)
	if err != nil {
		log.Printf("退会申込時のパスワード確認でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if !verified {
		redirectWithdrawError(w, r, errMsgCurrentPasswordWrong)
		return
	}

	rawToken, tokenID, err := s.store.IssueWithdrawToken(r.Context(), username, user.Email)
	if err != nil {
		if errors.Is(err, store.ErrWithdrawRateLimited) {
			redirectWithdrawError(w, r, errMsgCodeRateLimited)
			return
		}
		log.Printf("退会トークン発行でエラーや (ユーザー %q): %v", username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	confirmURL := mailer.WithdrawConfirmURL(r.TLS != nil, r.Host, rawToken)
	msg := mailer.BuildWithdrawConfirmMessage(user.Email, username, confirmURL)
	if err := s.mail.Send(r.Context(), msg); err != nil {
		if ierr := s.store.InvalidateWithdrawToken(r.Context(), tokenID); ierr != nil {
			log.Printf("退会トークン失効処理でエラーや (ユーザー %q): %v", username, ierr)
		}
		// メールアドレスとトークンはログに出さない。
		log.Printf("退会確認メールの送信に失敗したで (ユーザー %q): %v", username, err)
		redirectWithdrawError(w, r, errMsgMailSendFailed)
		return
	}

	log.Printf("退会確認メール送信や: ユーザー %q", username)
	http.Redirect(w, r, "/settings?message="+url.QueryEscape(msgWithdrawMailSent)+"#account-withdraw", http.StatusSeeOther)
}

func (s *Server) renderWithdrawInvalid(w http.ResponseWriter, status int, msg string) {
	renderHTML(w, status, true, withdrawConfirmPageTmpl, withdrawConfirmPageData{
		Error:   msg,
		Invalid: true,
	}, "退会確認画面描けんかったわ")
}

func (s *Server) handleWithdrawConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.mailEnabled() {
		s.renderFeatureDisabled(w)
		return
	}
	sessInfo, loggedIn, err := s.resolveSession(r)
	if err != nil {
		log.Printf("退会確認時のセッション確認でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	switch r.Method {
	case http.MethodGet:
		// メール先読み等で誤って削除されないよう、GET では削除を実行しない。
		rawToken := strings.TrimSpace(r.URL.Query().Get("token"))
		rec, found, err := s.store.LookupActiveWithdrawToken(r.Context(), rawToken)
		if err != nil {
			log.Printf("退会トークン照合でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if !found || s.cfg.IsEnvAccount(rec.Username) {
			s.renderWithdrawInvalid(w, http.StatusBadRequest, errMsgWithdrawTokenInvalid)
			return
		}
		if _, exists, err := s.store.GetUser(r.Context(), rec.Username); err != nil {
			log.Printf("退会確認時のユーザー確認でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		} else if !exists {
			s.renderWithdrawInvalid(w, http.StatusBadRequest, errMsgWithdrawTokenInvalid)
			return
		}
		if loggedIn && sessInfo.username != rec.Username {
			s.renderWithdrawInvalid(w, http.StatusForbidden, errMsgWithdrawWrongUser)
			return
		}
		token, ok := s.ensureCSRFTokenOrError(w, r)
		if !ok {
			return
		}
		renderHTML(w, http.StatusOK, true, withdrawConfirmPageTmpl, withdrawConfirmPageData{
			Username:  rec.Username,
			Token:     rawToken,
			CSRFToken: token,
		}, "退会確認画面描けんかったわ")

	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}
		rawToken := strings.TrimSpace(r.FormValue("token"))

		s.userAdminMu.Lock()
		defer s.userAdminMu.Unlock()

		rec, found, err := s.store.LookupActiveWithdrawToken(r.Context(), rawToken)
		if err != nil {
			log.Printf("退会確定時のトークン照合でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if !found {
			s.renderWithdrawInvalid(w, http.StatusBadRequest, errMsgWithdrawTokenInvalid)
			return
		}
		if s.cfg.IsEnvAccount(rec.Username) {
			s.renderWithdrawInvalid(w, http.StatusForbidden, errMsgWithdrawTokenInvalid)
			return
		}
		if loggedIn && sessInfo.username != rec.Username {
			s.renderWithdrawInvalid(w, http.StatusForbidden, errMsgWithdrawWrongUser)
			return
		}

		// セルフ退会専用処理を呼び出し、日次読み込み・書き込み DB のログは保持する。
		if err := s.store.WithdrawUser(r.Context(), rec.ID, rec.Username); err != nil {
			if errors.Is(err, store.ErrWithdrawTokenInvalid) || errors.Is(err, store.ErrUserNotFound) {
				s.renderWithdrawInvalid(w, http.StatusBadRequest, errMsgWithdrawTokenInvalid)
				return
			}
			log.Printf("セルフ退会処理でエラーや (ユーザー %q): %v", rec.Username, err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}

		s.forgetPoster(rec.Username)
		s.forgetFreshStatus(rec.Username)
		s.forgetSummarizeJobs(rec.Username)
		if s.thumbs != nil {
			if rerr := s.thumbs.DeleteUserThumbs(r.Context(), rec.Username); rerr != nil {
				log.Printf("退会ユーザー %s のサムネイルキャッシュ消せんかったわ: %v", rec.Username, rerr)
			}
		}
		if rerr := removeUserJarFiles(s.cfg.PostCookiePathFor(rec.Username)); rerr != nil {
			log.Printf("退会ユーザー %s の cookie jar 消せんかったわ: %v", rec.Username, rerr)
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
		log.Printf("セルフ退会完了や: ユーザー %q", rec.Username)

		renderHTML(w, http.StatusOK, true, withdrawConfirmPageTmpl, withdrawConfirmPageData{
			Done: true,
		}, "退会完了画面描けんかったわ")

	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}
