package app

import (
	_ "embed"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/romtenma/monasync/pkg/mailer"
	"github.com/romtenma/monasync/pkg/store"
)

const msgPasswordResetRequested = "登録があればコードを送ったで"

type passwordResetPageData struct {
	Email        string
	Notice       string
	Error        string
	ShowComplete bool
	Done         bool
	CSRFToken    string
}

//go:embed templates/password_reset.html
var rawPasswordResetPageTmpl string

var passwordResetPageTmpl = buildAuthFlowWithMeterTemplate(rawPasswordResetPageTmpl)

func (s *Server) handlePasswordReset(w http.ResponseWriter, r *http.Request) {
	if !s.mailEnabled() {
		s.renderFeatureDisabled(w)
		return
	}
	if s.redirectIfLoggedIn(w, r) {
		return
	}

	switch r.Method {
	case http.MethodGet:
		token, ok := s.ensureCSRFTokenOrError(w, r)
		if !ok {
			return
		}
		renderHTML(w, http.StatusOK, true, passwordResetPageTmpl, passwordResetPageData{
			ShowComplete: r.URL.Query().Get("step") == "complete",
			CSRFToken:    token,
		}, "パスワード再設定画面描けんかったわ")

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
		// 発行系 POST は成功・失敗を問わず IP レート制限へカウントする（決定）。
		s.recordAuthFailure(ip)

		token, ok := s.ensureCSRFTokenOrError(w, r)
		if !ok {
			return
		}
		rawEmail := r.FormValue("email")
		normEmail, err := store.NormalizeEmail(rawEmail)
		if err != nil {
			renderHTML(w, http.StatusBadRequest, true, passwordResetPageTmpl, passwordResetPageData{
				Email:     strings.TrimSpace(rawEmail),
				Error:     errMsgEmailInvalid,
				CSRFToken: token,
			}, "パスワード再設定画面描けんかったわ")
			return
		}

		// 登録ユーザーがいればコード発行・送信する。不在・60秒制限・送信失敗のいずれも
		// 応答文面は完全に同一にしてユーザーの存在有無を漏らさない（決定）。
		user, found, err := s.store.GetUserByEmail(r.Context(), normEmail)
		if err != nil {
			log.Printf("パスワード再設定のユーザー検索でエラーや: %v", err)
		} else if found && !s.cfg.IsEnvAccount(user.Username) {
			code, ierr := s.store.IssueEmailCode(r.Context(), normEmail, "", store.EmailCodePurposeReset, ip)
			if ierr != nil {
				if !errors.Is(ierr, store.ErrCodeRateLimited) {
					log.Printf("パスワード再設定コード発行でエラーや (ユーザー %q): %v", user.Username, ierr)
				}
			} else {
				msg := mailer.BuildPasswordResetCodeMessage(normEmail, code)
				if serr := s.mail.Send(r.Context(), msg); serr != nil {
					log.Printf("パスワード再設定メールの送信に失敗したで (ユーザー %q): %v", user.Username, serr)
				}
			}
		}

		renderHTML(w, http.StatusOK, true, passwordResetPageTmpl, passwordResetPageData{
			Email:        normEmail,
			Notice:       msgPasswordResetRequested,
			ShowComplete: true,
			CSRFToken:    token,
		}, "パスワード再設定画面描けんかったわ")

	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func (s *Server) handlePasswordResetComplete(w http.ResponseWriter, r *http.Request) {
	if !s.mailEnabled() {
		s.renderFeatureDisabled(w)
		return
	}
	if s.redirectIfLoggedIn(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	token, ok := s.ensureCSRFTokenOrError(w, r)
	if !ok {
		return
	}

	rawEmail := r.FormValue("email")
	code := r.FormValue("code")
	password := r.FormValue("password")
	passwordConfirm := r.FormValue("password_confirm")

	renderErr := func(status int, emailVal, msg string) {
		renderHTML(w, status, true, passwordResetPageTmpl, passwordResetPageData{
			Email:        emailVal,
			Error:        msg,
			ShowComplete: true,
			CSRFToken:    token,
		}, "パスワード再設定画面描けんかったわ")
	}

	normEmail, err := store.NormalizeEmail(rawEmail)
	if err != nil {
		renderErr(http.StatusBadRequest, strings.TrimSpace(rawEmail), errMsgEmailInvalid)
		return
	}
	if password == "" {
		renderErr(http.StatusBadRequest, normEmail, errMsgPasswordEmpty)
		return
	}
	if password != passwordConfirm {
		renderErr(http.StatusBadRequest, normEmail, errMsgPasswordMismatch)
		return
	}
	if msg, ok := validateStrongPassword("", normEmail, password); !ok {
		renderErr(http.StatusBadRequest, normEmail, msg)
		return
	}

	verified, err := s.store.VerifyEmailCode(r.Context(), normEmail, store.EmailCodePurposeReset, code)
	if err != nil {
		if errors.Is(err, store.ErrCodeInvalid) {
			renderErr(http.StatusBadRequest, normEmail, errMsgCodeInvalid)
			return
		}
		if errors.Is(err, store.ErrCodeExpired) {
			renderErr(http.StatusBadRequest, normEmail, errMsgCodeExpired)
			return
		}
		log.Printf("パスワード再設定コード照合でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	user, found, err := s.store.GetUserByEmail(r.Context(), normEmail)
	if err != nil {
		log.Printf("パスワード再設定のユーザー取得でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if !found || s.cfg.IsEnvAccount(user.Username) {
		renderErr(http.StatusBadRequest, normEmail, errMsgCodeExpired)
		return
	}
	if msg, ok := validateStrongPassword(user.Username, normEmail, password); !ok {
		renderErr(http.StatusBadRequest, normEmail, msg)
		return
	}

	if err := s.store.CompletePasswordReset(r.Context(), verified.ID, user.Username, password); err != nil {
		if errors.Is(err, store.ErrCodeExpired) {
			renderErr(http.StatusBadRequest, normEmail, errMsgCodeExpired)
			return
		}
		log.Printf("パスワード再設定完了でエラーや (ユーザー %q): %v", user.Username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	renderHTML(w, http.StatusOK, true, passwordResetPageTmpl, passwordResetPageData{
		Done:      true,
		CSRFToken: token,
	}, "パスワード再設定完了画面描けんかったわ")
}
