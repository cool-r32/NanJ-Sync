package app

// WishList 06: ユーザー管理画面 (管理者だけ)。
//
// 管理者は通常ユーザーの権限に加えてここでユーザーの追加・
// 削除・パスワード変更・管理者フラグ付け外しができる。
// 通常ユーザーは 403 (authenticateAdmin)。
//
// フォームには CSRF トークン (double-submit cookie) を付けている:
// Basic 認証はブラウザが勝手に送るため、他サイトのフォームから
// ユーザーを作らせるような攻撃を防ぐため。CSRF 対策は
// csrf.go のミドルウェアで全 POST に広がっている (決定事項15)。
//
// 環境変数ユーザー (MONASYNC_USER) はスーパー管理者: 管理者
// ユーザーの一覧には出ず、操作対象にもならない。本人に
// だけ「スーパー管理者やで」と明示して見せる
// (決定事項16改訂版: 上位は下位から見えない)。
//
// パスワードはここで受け取って store へ渡すだけ — ハッシュ化は
// store 側で、平文が保存されることはない。UPLIFT・どんぐりの
// 資格情報はこの画面には出てこない (環境変数接尾辞方式)。

import (
	"context"
	_ "embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"os"

	"github.com/romtenma/monasync/pkg/store"
)

type usersPageData struct {
	Username string
	Message  string
	// Error は失敗文言（D）。?error= で受けて .notice-state で
	// 描く（§2.3）。成功文言の Message（E、?message=）とは分ける。
	Error      string
	Users      []userRow
	CSRFToken  string
	TabBar     template.HTML
	AppHeader  template.HTML
	FontStyle  template.HTML
	ForkCredit template.HTML
	PublicMode bool
	Theme      string
}

// userRow は一覧の 1 行。環境変数アカウント（スーパー管理者・管理者）は
// 一覧の対象にしない（決定）。
type userRow struct {
	store.User
}

//go:embed templates/users.html
var rawUsersPageTmpl string

var usersPageTmpl = template.Must(template.New("users-page").Parse(buildUsersPageTemplate()))

func buildUsersPageTemplate() string {
	tmpl := normalizeLF(rawUsersPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", "{{.ForkCredit}}")
	return replaceOnceOrPanic(tmpl, "/*__NOTICE_JS__*/", autoDismissNoticeJS("users-message"))
}

// handleUsers はユーザー管理画面 (GET) と操作 (POST)。
// 管理者だけ。
func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	username, ok := s.authenticateAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.renderUsersPage(w, r, username, r.URL.Query().Get("message"), r.URL.Query().Get("error"))
	case http.MethodPost:
		s.handleUsersPost(w, r, username)
	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func (s *Server) renderUsersPage(w http.ResponseWriter, r *http.Request, username string, message string, errorMessage string) {
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		log.Printf("ユーザー一覧取れんかったわ: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	// 環境変数アカウント（スーパー管理者・管理者）は一覧にも操作対象にも出さない（決定）。
	rows := make([]userRow, 0, len(users))
	for _, u := range users {
		if s.cfg.IsEnvAccount(u.Username) {
			continue
		}
		rows = append(rows, userRow{User: u})
	}
	token := csrfTokenFromContext(r)
	if token == "" {
		var err error
		token, err = ensureCSRFToken(w, r)
		if err != nil {
			log.Printf("CSRF トークン作れんかったわ: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
	}
	renderHTML(w, http.StatusOK, true, usersPageTmpl, usersPageData{
		Username:   username,
		Message:    message,
		Error:      errorMessage,
		Users:      rows,
		CSRFToken:  token,
		TabBar:     tabBarHTML(tabSettings, s.unreadTotal(r.Context(), username)),
		AppHeader:  appHeaderHTML(username, token),
		FontStyle:  s.fontStyle(r.Context()),
		ForkCredit: s.forkCredit(),
		PublicMode: s.cfg.PublicMode,
		Theme:      s.themeName(r.Context()),
	}, "ユーザー管理画面描けんかったわ")
}

// checkUsernameAvailable は DB ユーザー作成の全経路（サインアップ請求・
// サインアップ完了時の再確認・管理画面での作成）が共用する利用可否チェック。
// 形式、組み込み＋環境変数予約語、環境変数アカウント、既存 DB ユーザーを
// 正規化後（大文字化・-→_）で一括検査する。
func (s *Server) checkUsernameAvailable(ctx context.Context, target string) error {
	if !store.ValidUsername(target) {
		return store.ErrInvalidUsername
	}
	if s.cfg.IsReservedUsername(target) {
		return errUsernameReserved
	}
	if acc, collides := s.cfg.CollidesWithEnvAccount(target); collides {
		if acc.Username == target {
			return store.ErrUserExists
		}
		return store.ErrUsernameCollision
	}
	if withdrawn, err := s.store.IsUsernameWithdrawn(ctx, target); err != nil {
		return err
	} else if withdrawn {
		return store.ErrUsernameWithdrawn
	}
	existingUsers, err := s.store.ListUsers(ctx)
	if err != nil {
		return err
	}
	targetKey := store.UsernameCollisionKey(target)
	for _, u := range existingUsers {
		if u.Username == target {
			return store.ErrUserExists
		}
		if store.UsernameCollisionKey(u.Username) == targetKey {
			return store.ErrUsernameCollision
		}
	}
	return nil
}

func (s *Server) handleUsersPost(w http.ResponseWriter, r *http.Request, username string) {
	// ユーザー管理操作は直列化する。作成時の残存 jar 掃除と
	// 削除時の jar 消去が競合すると、前任者の jar が新ユーザーに
	// 渡りかねないため。
	s.userAdminMu.Lock()
	defer s.userAdminMu.Unlock()
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if !validCSRFToken(r) {
		http.Error(w, "CSRF トークンが合わへんのや。画面を開き直してや", http.StatusForbidden)
		return
	}
	action := r.FormValue("action")
	target := r.FormValue("username")
	password := r.FormValue("password")

	var message string
	var err error
	// 環境変数アカウント（スーパー管理者・管理者）は操作対象にしない（決定）。
	if action != "create" && s.cfg.IsEnvAccount(target) {
		redirectWithFlash(w, r, "/settings/users", "error", userActionErrorMessage(store.ErrUserNotFound))
		return
	}
	switch action {
	case "create":
		if password == "" {
			err = errPasswordRequired
			break
		}
		if cerr := s.checkUsernameAvailable(r.Context(), target); cerr != nil {
			err = cerr
			break
		}
		if msg, ok := validateStrongPassword(target, "", password); !ok {
			err = errPasswordPolicy{msg: msg}
			break
		}
		if full, ferr := s.isSignupFull(r); ferr != nil {
			err = ferr
			break
		} else if full {
			err = store.ErrUserLimitReached
			break
		}
		// ここまで来て初めて「新規 or 削除済み同名再作成」が確定する。
		// 前任者の残存 jar とサムネイルキャッシュを掃除してから作る。
		if rerr := removeUserJarFiles(s.cfg.PostCookiePathFor(target)); rerr != nil {
			log.Printf("ユーザー %s の残存 cookie jar 消せんかったわ: %v", target, rerr)
			err = errResidualJarCleanup
			break
		}
		if s.thumbs != nil {
			if rerr := s.thumbs.DeleteUserThumbs(r.Context(), target); rerr != nil {
				log.Printf("ユーザー %s の残存サムネイルキャッシュ消せんかったわ: %v", target, rerr)
				err = errResidualThumbCleanup
				break
			}
		}
		// WebUI から管理者は作らず、常に一般ユーザーとして作成する（決定）。
		err = s.store.CreateUserWithLimit(r.Context(), target, password, false, store.MaxRegisteredUsers, s.isEnvCollision)
		if err == nil && s.thumbs != nil {
			// 同名再作成なら、削除時に付けたサムネイル
			// キャッシュの無効化 (dead 印) を外す。世代も
			// 進むため、前任者の頃に始まった取得は保存できない。
			s.thumbs.ReviveUserThumbs(target)
		}
		message = "ユーザー「" + target + "」追加したで"
	case "delete":
		if target == username {
			err = errCannotDeleteSelf
			break
		}
		err = s.store.DeleteUser(r.Context(), target)
		if err == nil {
			s.forgetPoster(target)
			s.forgetFreshStatus(target)
			s.forgetSummarizeJobs(target)
			if s.thumbs != nil {
				if rerr := s.thumbs.DeleteUserThumbs(r.Context(), target); rerr != nil {
					log.Printf("ユーザー %s のサムネイルキャッシュ消せんかったわ: %v", target, rerr)
				}
			}
			if rerr := removeUserJarFiles(s.cfg.PostCookiePathFor(target)); rerr != nil {
				log.Printf("ユーザー %s の cookie jar 消せんかったわ: %v", target, rerr)
				err = errDeleteJarCleanup
			}
		}
		message = "ユーザー「" + target + "」消したで"
	case "password":
		if password == "" {
			err = errPasswordRequired
			break
		}
		u, found, gerr := s.store.GetUser(r.Context(), target)
		if gerr != nil {
			err = gerr
			break
		}
		if !found {
			err = store.ErrUserNotFound
			break
		}
		if msg, ok := validateStrongPassword(target, u.Email, password); !ok {
			err = errPasswordPolicy{msg: msg}
			break
		}
		err = s.store.SetUserPassword(r.Context(), target, password)
		message = "ユーザー「" + target + "」のパスワード変えたで"
	case "post_enable":
		err = s.store.SetUserPostEnabled(r.Context(), target, true)
		message = "ユーザー「" + target + "」の書き込みを解禁したで"
	case "post_disable":
		err = s.store.SetUserPostEnabled(r.Context(), target, false)
		if err == nil {
			// 確認待ちトークンも含めて即時無効化する。
			s.forgetPoster(target)
		}
		message = "ユーザー「" + target + "」の書き込みを止めたで"
	default:
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if err != nil {
		// 失敗文言は D として ?error= で返す（§2.3）。
		// 成功文言だけ ?message=（E）で返す。
		log.Printf("ユーザー管理の操作あかんかったわ (%s %s): %v", action, target, err)
		redirectWithFlash(w, r, "/settings/users", "error", userActionErrorMessage(err))
		return
	}
	redirectWithFlash(w, r, "/settings/users", "message", message)
}

var (
	errUsernameReserved     = errors.New("そのユーザー名は使えんで")
	errPasswordRequired     = errors.New("パスワードを入れてや")
	errCannotDeleteSelf     = errors.New("自分は消せへんのや")
	errResidualJarCleanup   = errors.New("前任者の cookie jar ファイルが残っとって消せへんのや。手で消してから作ってや")
	errResidualThumbCleanup = errors.New("前任者のサムネイルキャッシュが残っとって消せへんのや")
	errDeleteJarCleanup     = errors.New("ユーザーは消えたけど cookie jar ファイルが消せんかったわ。手で消すまで同名ユーザーは作れへんで")
)

type errPasswordPolicy struct {
	msg string
}

func (e errPasswordPolicy) Error() string { return e.msg }

func userActionErrorMessage(err error) string {
	var policyErr errPasswordPolicy
	if errors.As(err, &policyErr) {
		return policyErr.msg
	}
	switch {
	case errors.Is(err, store.ErrUserExists):
		return "そのユーザー名はもうおるで"
	case errors.Is(err, store.ErrUserNotFound):
		return "そのユーザーおらへんで"
	case errors.Is(err, store.ErrInvalidUsername):
		return "ユーザー名の形があかんのや（英数字と _ - 、32文字まで、先頭は英数字や）"
	case errors.Is(err, store.ErrUsernameCollision):
		return "そのユーザー名は既存ユーザーとぶつかるんや（大文字小文字と - / _ の違いだけの名前は作れへんで）"
	case errors.Is(err, store.ErrUsernameWithdrawn):
		return errMsgUsernameUnavailable
	case errors.Is(err, store.ErrUserLimitReached):
		return errMsgUserLimitAdmin
	case errors.Is(err, errUsernameReserved),
		errors.Is(err, errPasswordRequired),
		errors.Is(err, errCannotDeleteSelf),
		errors.Is(err, errResidualJarCleanup),
		errors.Is(err, errResidualThumbCleanup),
		errors.Is(err, errDeleteJarCleanup):
		return err.Error()
	default:
		return "あかんかったわ"
	}
}

// forgetPoster はキャッシュ済みの書き込みサービスを外して
// 無効化する (ユーザー削除時)。キャッシュを外すだけだと、
// 削除前に始まった投稿が参照を持ち続けて、消したはずの
// jar ファイルを書き戻して復活させてしまうため。
func (s *Server) forgetPoster(username string) {
	s.poster.mu.Lock()
	poster := s.poster.byUser[username]
	delete(s.poster.byUser, username)
	s.poster.mu.Unlock()
	if poster != nil {
		poster.Invalidate()
	}
}

// removeUserJarFiles は cookie jar 本体と保存用の一時ファイル
// (.tmp) を消す。どちらもセッション値が入っているため、
// ユーザー削除時と同名再作成前の掃除で両方消す。
// 無いのは正常 (エラーにしない)。
func removeUserJarFiles(jarPath string) error {
	var firstErr error
	for _, path := range []string{jarPath, jarPath + ".tmp"} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
