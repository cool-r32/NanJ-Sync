package app

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/romtenma/monasync/pkg/mailer"
	"github.com/romtenma/monasync/pkg/store"
)

const errMsgCurrentPasswordWrong = "パスワードが違うで"

func redirectEmailChangeError(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/settings?email_error="+url.QueryEscape(msg)+"#email-change", http.StatusSeeOther)
}

func (s *Server) handleSettingsEmail(w http.ResponseWriter, r *http.Request) {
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
	// 環境変数アカウントは DB に存在せずメールアドレス変更対象外のため 403（決定）。
	if s.cfg.IsEnvAccount(username) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	user, found, err := s.store.GetUser(r.Context(), username)
	if err != nil {
		log.Printf("メール変更時のユーザー取得でエラーや: %v", err)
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
	ip := clientIPKey(r.RemoteAddr)
	if s.authRateLimited(ip) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
		return
	}
	// 発行系 POST は成功・失敗を問わず IP レート制限へカウントするで（決定）。
	s.recordAuthFailure(ip)

	currentPassword := r.FormValue("current_password")
	_, verified, err := s.store.VerifyUserPassword(r.Context(), username, currentPassword)
	if err != nil {
		log.Printf("メール変更時のパスワード確認でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if !verified {
		redirectEmailChangeError(w, r, errMsgCurrentPasswordWrong)
		return
	}

	normNewEmail, err := store.NormalizeEmail(r.FormValue("new_email"))
	if err != nil {
		redirectEmailChangeError(w, r, errMsgEmailInvalid)
		return
	}

	if _, exists, err := s.store.GetUserByEmail(r.Context(), normNewEmail); err != nil {
		log.Printf("メール変更時の重複確認でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	} else if exists {
		redirectEmailChangeError(w, r, errMsgEmailAlreadyUsed)
		return
	}

	code, err := s.store.IssueEmailCode(r.Context(), normNewEmail, username, store.EmailCodePurposeChange, ip)
	if err != nil {
		if errors.Is(err, store.ErrCodeRateLimited) {
			redirectEmailChangeError(w, r, errMsgCodeRateLimited)
			return
		}
		log.Printf("メール変更コード発行でエラーや (ユーザー %q): %v", username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	msg := mailer.BuildEmailChangeCodeMessage(normNewEmail, code)
	if err := s.mail.Send(r.Context(), msg); err != nil {
		log.Printf("メール変更確認メールの送信に失敗したで (ユーザー %q): %v", username, err)
		redirectEmailChangeError(w, r, errMsgMailSendFailed)
		return
	}

	http.Redirect(w, r, "/settings?message="+url.QueryEscape("確認コードを送ったで")+"#email-change", http.StatusSeeOther)
}

func (s *Server) handleSettingsEmailVerify(w http.ResponseWriter, r *http.Request) {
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
	if s.cfg.IsEnvAccount(username) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	user, found, err := s.store.GetUser(r.Context(), username)
	if err != nil {
		log.Printf("メール変更照合時のユーザー取得でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if !found || user.Email == "" {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	oldEmail := user.Email

	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	pending, hasPending, err := s.store.LatestActiveEmailChangeCode(r.Context(), username)
	if err != nil {
		log.Printf("メール変更コード取得でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if !hasPending {
		redirectEmailChangeError(w, r, errMsgCodeExpired)
		return
	}
	if rawTarget := strings.TrimSpace(r.FormValue("new_email")); rawTarget != "" {
		normTarget, nerr := store.NormalizeEmail(rawTarget)
		if nerr != nil || normTarget != pending.Email {
			redirectEmailChangeError(w, r, errMsgCodeExpired)
			return
		}
	}

	code := r.FormValue("code")
	verified, err := s.store.VerifyEmailCodeForUser(r.Context(), username, pending.Email, store.EmailCodePurposeChange, code)
	if err != nil {
		if errors.Is(err, store.ErrCodeInvalid) {
			redirectEmailChangeError(w, r, errMsgCodeInvalid)
			return
		}
		if errors.Is(err, store.ErrCodeExpired) {
			redirectEmailChangeError(w, r, errMsgCodeExpired)
			return
		}
		log.Printf("メール変更コード照合でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	if err := s.store.CompleteEmailChange(r.Context(), verified.ID, username, pending.Email); err != nil {
		if errors.Is(err, store.ErrEmailExists) {
			redirectEmailChangeError(w, r, errMsgEmailAlreadyUsed)
			return
		}
		if errors.Is(err, store.ErrCodeExpired) {
			redirectEmailChangeError(w, r, errMsgCodeExpired)
			return
		}
		log.Printf("メールアドレス変更完了でエラーや (ユーザー %q): %v", username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	// 旧メールアドレスへ変更通知（コードなし）を送るで。
	notice := mailer.BuildEmailChangedNoticeMessage(oldEmail)
	if err := s.mail.Send(r.Context(), notice); err != nil {
		log.Printf("旧メールアドレスへの変更通知送信に失敗したで (ユーザー %q): %v", username, err)
	}

	redirectWithFlash(w, r, "/settings", "message", "メールアドレスを変更したで")
}
