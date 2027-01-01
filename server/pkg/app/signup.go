package app

import (
	_ "embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"strings"

	"github.com/romtenma/monasync/pkg/mailer"
	"github.com/romtenma/monasync/pkg/store"
)

const (
	errMsgUsernameUnavailable = "そのユーザー名は使えんで"
	errMsgEmailAlreadyUsed    = "そのメールアドレスは既に登録されとるで"
	errMsgCodeInvalid         = "コードが違うで"
	errMsgCodeExpired         = "コードの期限が切れとるで。もう一回請求してや"
	errMsgIPMismatch          = "コードを請求したのと同じ端末・回線からアクセスしてや"
	errMsgPasswordMismatch    = "パスワードが一致せんで"
	errMsgPasswordEmpty       = "パスワードを入れてや"
	errMsgEmailInvalid        = "メールアドレスの形があかんのや"
	errMsgCodeRateLimited     = "ちょっと待ってからもう一回試してや"
	errMsgFeatureDisabled     = "この機能は無効や"
	errMsgMailSendFailed      = "メールの送信に失敗したで。時間をおいてもう一回試してや"
)

type signupPageData struct {
	Username  string
	Email     string
	Error     string
	CSRFToken string
	Full      bool
	Agreed    bool
	TermsText string
}

type signupVerifyPageData struct {
	Username  string
	Email     string
	Error     string
	IPBlocked bool
	CSRFToken string
}

type signupPasswordPageData struct {
	Username  string
	Email     string
	Error     string
	Done      bool
	CSRFToken string
}

type featureDisabledPageData struct {
	Message string
}

//go:embed templates/signup.html
var rawSignupPageTmpl string

//go:embed templates/signup_verify.html
var rawSignupVerifyPageTmpl string

//go:embed templates/signup_password.html
var rawSignupPasswordPageTmpl string

//go:embed templates/feature_disabled.html
var rawFeatureDisabledPageTmpl string

var (
	signupPageTmpl          = template.Must(template.New("signup-page").Parse(buildAuthFlowTemplate(rawSignupPageTmpl)))
	signupVerifyPageTmpl    = template.Must(template.New("signup-verify-page").Parse(buildAuthFlowTemplate(rawSignupVerifyPageTmpl)))
	signupPasswordPageTmpl  = buildAuthFlowWithMeterTemplate(rawSignupPasswordPageTmpl)
	featureDisabledPageTmpl = template.Must(template.New("feature-disabled-page").Parse(buildAuthFlowTemplate(rawFeatureDisabledPageTmpl)))
)

func (s *Server) isEnvCollision(username string) bool {
	_, collides := s.cfg.CollidesWithEnvAccount(username)
	return collides
}

func (s *Server) isSignupFull(r *http.Request) (bool, error) {
	count, err := s.store.CountRegisteredUsers(r.Context(), s.isEnvCollision)
	if err != nil {
		return false, err
	}
	return count >= store.MaxRegisteredUsers, nil
}

func (s *Server) renderSignupFull(w http.ResponseWriter, status int) {
	renderHTML(w, status, true, signupPageTmpl, signupPageData{
		Full: true,
	}, "サインアップ満員画面描けんかったわ")
}

func buildAuthFlowTemplate(raw string) string {
	tmpl := normalizeLF(raw)
	return replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
}

func (s *Server) ensureCSRFTokenOrError(w http.ResponseWriter, r *http.Request) (string, bool) {
	token := csrfTokenFromContext(r)
	if token != "" {
		return token, true
	}
	token, err := ensureCSRFToken(w, r)
	if err != nil {
		log.Printf("CSRF トークン作れんかったわ: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return "", false
	}
	return token, true
}

func (s *Server) renderFeatureDisabled(w http.ResponseWriter) {
	renderHTML(w, http.StatusServiceUnavailable, true, featureDisabledPageTmpl, featureDisabledPageData{
		Message: errMsgFeatureDisabled,
	}, "無効画面描けんかったわ")
}

func (s *Server) redirectIfLoggedIn(w http.ResponseWriter, r *http.Request) bool {
	_, ok, err := s.resolveSession(r)
	if err != nil {
		log.Printf("セッション確認でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return true
	}
	if ok {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return true
	}
	return false
}

func (s *Server) handleSignup(w http.ResponseWriter, r *http.Request) {
	if !s.mailEnabled() {
		s.renderFeatureDisabled(w)
		return
	}
	if s.redirectIfLoggedIn(w, r) {
		return
	}

	switch r.Method {
	case http.MethodGet:
		full, err := s.isSignupFull(r)
		if err != nil {
			log.Printf("サインアップ人数確認でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if full {
			s.renderSignupFull(w, http.StatusOK)
			return
		}
		token, ok := s.ensureCSRFTokenOrError(w, r)
		if !ok {
			return
		}
		agreed := r.URL.Query().Get("agreed") == "1"
		renderHTML(w, http.StatusOK, true, signupPageTmpl, signupPageData{
			CSRFToken: token,
			Agreed:    agreed,
			TermsText: signupTermsText,
		}, "サインアップ画面描けんかったわ")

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
		full, ferr := s.isSignupFull(r)
		if ferr != nil {
			log.Printf("サインアップ人数確認でエラーや: %v", ferr)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if full {
			s.renderSignupFull(w, http.StatusConflict)
			return
		}
		// 発行系 POST は成功・失敗を問わず IP レート制限へカウントする（決定）。
		s.recordAuthFailure(ip)

		token, ok := s.ensureCSRFTokenOrError(w, r)
		if !ok {
			return
		}
		if r.FormValue("agreed_terms") != "1" {
			renderHTML(w, http.StatusBadRequest, true, signupPageTmpl, signupPageData{
				Error:     errMsgTermsRequired,
				CSRFToken: token,
				Agreed:    false,
				TermsText: signupTermsText,
			}, "サインアップ画面描けんかったわ")
			return
		}
		username := strings.TrimSpace(r.FormValue("username"))
		rawEmail := r.FormValue("email")
		renderErr := func(status int, msg string) {
			renderHTML(w, status, true, signupPageTmpl, signupPageData{
				Username:  username,
				Email:     strings.TrimSpace(rawEmail),
				Error:     msg,
				CSRFToken: token,
				Agreed:    true,
				TermsText: signupTermsText,
			}, "サインアップ画面描けんかったわ")
		}

		if err := s.checkUsernameAvailable(r.Context(), username); err != nil {
			if errors.Is(err, store.ErrInvalidUsername) ||
				errors.Is(err, errUsernameReserved) ||
				errors.Is(err, store.ErrUserExists) ||
				errors.Is(err, store.ErrUsernameCollision) ||
				errors.Is(err, store.ErrUsernameWithdrawn) {
				renderErr(http.StatusBadRequest, errMsgUsernameUnavailable)
				return
			}
			log.Printf("サインアップ時のユーザー名確認でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}

		normEmail, err := store.NormalizeEmail(rawEmail)
		if err != nil {
			renderErr(http.StatusBadRequest, errMsgEmailInvalid)
			return
		}

		if _, found, err := s.store.GetUserByEmail(r.Context(), normEmail); err != nil {
			log.Printf("サインアップ時のメール確認でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		} else if found {
			renderErr(http.StatusBadRequest, errMsgEmailAlreadyUsed)
			return
		}

		code, err := s.store.IssueEmailCode(r.Context(), normEmail, username, store.EmailCodePurposeSignup, ip)
		if err != nil {
			if errors.Is(err, store.ErrCodeRateLimited) {
				renderErr(http.StatusTooManyRequests, errMsgCodeRateLimited)
				return
			}
			log.Printf("招待コード発行でエラーや (ユーザー %q): %v", username, err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}

		verifyURL := mailer.GuideURL(r.TLS != nil, r.Host, "/signup/verify")
		msg := mailer.BuildSignupCodeMessage(normEmail, code, verifyURL)
		if err := s.mail.Send(r.Context(), msg); err != nil {
			// メールアドレスはログに出さない（決定）。
			log.Printf("招待コードメール送信に失敗したで (ユーザー %q): %v", username, err)
			renderErr(http.StatusBadGateway, errMsgMailSendFailed)
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/signup/verify", http.StatusSeeOther)

	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSignupVerify(w http.ResponseWriter, r *http.Request) {
	if !s.mailEnabled() {
		s.renderFeatureDisabled(w)
		return
	}
	if s.redirectIfLoggedIn(w, r) {
		return
	}

	ip := s.clientIPKey(r)
	switch r.Method {
	case http.MethodGet:
		token, ok := s.ensureCSRFTokenOrError(w, r)
		if !ok {
			return
		}
		rec, found, err := s.store.LatestActiveSignupCodeByIP(r.Context(), ip)
		if err != nil {
			log.Printf("招待コード取得でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if !found {
			renderHTML(w, http.StatusOK, true, signupVerifyPageTmpl, signupVerifyPageData{
				Error:     errMsgIPMismatch,
				IPBlocked: true,
				CSRFToken: token,
			}, "招待コード入力画面描けんかったわ")
			return
		}
		renderHTML(w, http.StatusOK, true, signupVerifyPageTmpl, signupVerifyPageData{
			Username:  rec.Username,
			Email:     rec.Email,
			CSRFToken: token,
		}, "招待コード入力画面描けんかったわ")

	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}
		token, ok := s.ensureCSRFTokenOrError(w, r)
		if !ok {
			return
		}
		rec, found, err := s.store.LatestActiveSignupCodeByIP(r.Context(), ip)
		if err != nil {
			log.Printf("招待コード確認でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if !found {
			renderHTML(w, http.StatusForbidden, true, signupVerifyPageTmpl, signupVerifyPageData{
				Error:     errMsgIPMismatch,
				IPBlocked: true,
				CSRFToken: token,
			}, "招待コード入力画面描けんかったわ")
			return
		}
		formEmail := strings.TrimSpace(r.FormValue("email"))
		if formEmail != "" {
			normFormEmail, nerr := store.NormalizeEmail(formEmail)
			if nerr != nil || normFormEmail != rec.Email {
				renderHTML(w, http.StatusForbidden, true, signupVerifyPageTmpl, signupVerifyPageData{
					Error:     errMsgIPMismatch,
					IPBlocked: true,
					CSRFToken: token,
				}, "招待コード入力画面描けんかったわ")
				return
			}
		}

		code := r.FormValue("code")
		verified, err := s.store.VerifyEmailCode(r.Context(), rec.Email, store.EmailCodePurposeSignup, code)
		if err != nil {
			if errors.Is(err, store.ErrCodeInvalid) {
				renderHTML(w, http.StatusBadRequest, true, signupVerifyPageTmpl, signupVerifyPageData{
					Username:  rec.Username,
					Email:     rec.Email,
					Error:     errMsgCodeInvalid,
					CSRFToken: token,
				}, "招待コード入力画面描けんかったわ")
				return
			}
			if errors.Is(err, store.ErrCodeExpired) {
				renderHTML(w, http.StatusBadRequest, true, signupVerifyPageTmpl, signupVerifyPageData{
					Error:     errMsgCodeExpired,
					IPBlocked: true,
					CSRFToken: token,
				}, "招待コード入力画面描けんかったわ")
				return
			}
			log.Printf("招待コード照合でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}

		renderHTML(w, http.StatusOK, true, signupPasswordPageTmpl, signupPasswordPageData{
			Username:  verified.Username,
			Email:     verified.Email,
			CSRFToken: token,
		}, "パスワード作成画面描けんかったわ")

	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSignupPassword(w http.ResponseWriter, r *http.Request) {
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

	ip := s.clientIPKey(r)
	username := strings.TrimSpace(r.FormValue("username"))
	email := strings.TrimSpace(r.FormValue("email"))
	password := r.FormValue("password")
	passwordConfirm := r.FormValue("password_confirm")

	verified, found, err := s.store.LatestVerifiedSignupCode(r.Context(), email, username, ip)
	if err != nil {
		log.Printf("サインアップ検証済みコード確認でエラーや: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if !found {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/signup/verify", http.StatusSeeOther)
		return
	}

	renderErr := func(status int, msg string) {
		renderHTML(w, status, true, signupPasswordPageTmpl, signupPasswordPageData{
			Username:  verified.Username,
			Email:     verified.Email,
			Error:     msg,
			CSRFToken: token,
		}, "パスワード作成画面描けんかったわ")
	}

	if password == "" {
		renderErr(http.StatusBadRequest, errMsgPasswordEmpty)
		return
	}
	if password != passwordConfirm {
		renderErr(http.StatusBadRequest, errMsgPasswordMismatch)
		return
	}
	if msg, ok := validateStrongPassword(verified.Username, verified.Email, password); !ok {
		renderErr(http.StatusBadRequest, msg)
		return
	}

	s.userAdminMu.Lock()
	defer s.userAdminMu.Unlock()

	if full, ferr := s.isSignupFull(r); ferr != nil {
		log.Printf("サインアップ完了時の人数確認でエラーや: %v", ferr)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	} else if full {
		s.renderSignupFull(w, http.StatusConflict)
		return
	}

	if cerr := s.checkUsernameAvailable(r.Context(), verified.Username); cerr != nil {
		if errors.Is(cerr, store.ErrInvalidUsername) ||
			errors.Is(cerr, errUsernameReserved) ||
			errors.Is(cerr, store.ErrUserExists) ||
			errors.Is(cerr, store.ErrUsernameCollision) ||
			errors.Is(cerr, store.ErrUsernameWithdrawn) {
			renderErr(http.StatusBadRequest, errMsgUsernameUnavailable)
			return
		}
		log.Printf("サインアップ完了時のユーザー名確認でエラーや: %v", cerr)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	if rerr := removeUserJarFiles(s.cfg.PostCookiePathFor(verified.Username)); rerr != nil {
		log.Printf("ユーザー %s の残存 cookie jar 消せんかったわ: %v", verified.Username, rerr)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if s.thumbs != nil {
		if rerr := s.thumbs.DeleteUserThumbs(r.Context(), verified.Username); rerr != nil {
			log.Printf("ユーザー %s の残存サムネイルキャッシュ消せんかったわ: %v", verified.Username, rerr)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
	}

	if err := s.store.CompleteSignupWithLimit(r.Context(), verified.ID, verified.Username, password, verified.Email, ip, store.MaxRegisteredUsers, s.isEnvCollision); err != nil {
		if errors.Is(err, store.ErrCodeExpired) {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/signup/verify", http.StatusSeeOther)
			return
		}
		if errors.Is(err, store.ErrUserLimitReached) {
			s.renderSignupFull(w, http.StatusConflict)
			return
		}
		if errors.Is(err, store.ErrUserExists) || errors.Is(err, store.ErrUsernameCollision) ||
			errors.Is(err, store.ErrUsernameWithdrawn) || errors.Is(err, store.ErrInvalidUsername) {
			renderErr(http.StatusBadRequest, errMsgUsernameUnavailable)
			return
		}
		if errors.Is(err, store.ErrEmailExists) {
			renderErr(http.StatusBadRequest, errMsgEmailAlreadyUsed)
			return
		}
		log.Printf("サインアップ完了のユーザー作成でエラーや (ユーザー %q): %v", verified.Username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	if s.thumbs != nil {
		s.thumbs.ReviveUserThumbs(verified.Username)
	}
	// ユーザー作成ログにはユーザー名と IP アドレスだけを残し、メールアドレスは書かない（決定）。
	log.Printf("サインアップ完了や: ユーザー %q（IP %s）", verified.Username, ip)

	renderHTML(w, http.StatusOK, true, signupPasswordPageTmpl, signupPasswordPageData{
		Username:  verified.Username,
		Email:     verified.Email,
		Done:      true,
		CSRFToken: token,
	}, "パスワード作成完了画面描けんかったわ")
}
