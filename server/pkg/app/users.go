package app

// WishList 06: ユーザー管理画面や (管理者だけや)。
//
// 管理者は通常ユーザーの権限に加えてここでユーザーの追加・
// 削除・パスワード変更・管理者フラグ付け外しができるんや。
// 通常ユーザーは 403 やで (authenticateAdmin)。
//
// フォームには CSRF トークン (double-submit cookie) を付けとる:
// Basic 認証はブラウザが勝手に送るから、他サイトのフォームから
// ユーザーを作らせるような攻撃を防ぐためや。CSRF 対策は
// csrf.go のミドルウェアで全 POST に広がっとるで (決定事項15)。
//
// 環境変数ユーザー (MONASYNC_USER) はスーパー管理者や: 管理者
// ユーザーの一覧には出えへんし、操作対象にもならへん。本人に
// だけ「スーパー管理者やで」と明示して見せるんや
// (決定事項16改訂版: 上位は下位から見えへん)。
//
// パスワードはここで受け取って store へ渡すだけや — ハッシュ化は
// store 側で、平文が保存されることはあらへん。UPLIFT・どんぐりの
// 資格情報はこの画面には出てこーへん (環境変数接尾辞方式や)。

import (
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
	// Error は失敗文言（D）や。?error= で受けて .notice-state で
	// 描く（§2.3）。成功文言の Message（E、?message=）とは分ける。
	Error     string
	Users     []userRow
	CSRFToken string
	TabBar    template.HTML
	AppHeader template.HTML
	FontStyle template.HTML
	Theme     string
}

// userRow は一覧の1行や。IsSuperAdmin は環境変数ユーザー
// (スーパー管理者) の行にだけ付くんや — その行は本人にしか
// 見えへん (決定事項16改訂版: 上位は下位から見えへん)。
type userRow struct {
	store.User
	IsSuperAdmin bool
}

//go:embed templates/users.html
var rawUsersPageTmpl string

var usersPageTmpl = template.Must(template.New("users-page").Parse(buildUsersPageTemplate()))

func buildUsersPageTemplate() string {
	tmpl := normalizeLF(rawUsersPageTmpl)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__THEME_STYLE_HTML__-->", themeStyleHTML)
	tmpl = replaceOnceOrPanic(tmpl, "/*__APP_HEADER_CSS__*/", appHeaderCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__TAB_BAR_CSS__*/", tabBarCSS)
	tmpl = replaceOnceOrPanic(tmpl, "<!--__FORK_CREDIT_HTML__-->", forkCreditHTML())
	return replaceOnceOrPanic(tmpl, "/*__NOTICE_JS__*/", autoDismissNoticeJS("users-message"))
}

// handleUsers はユーザー管理画面 (GET) と操作 (POST) や。
// 管理者だけやで。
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
	// スーパー管理者 (環境変数ユーザー) は本人にしか見せへんのや
	// (決定事項16改訂版)。管理者ユーザーから見たら一覧におらへん。
	rows := make([]userRow, 0, len(users))
	for _, u := range users {
		if u.Username == s.cfg.User && username != s.cfg.User {
			continue
		}
		rows = append(rows, userRow{User: u, IsSuperAdmin: u.Username == s.cfg.User})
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
		Username:  username,
		Message:   message,
		Error:     errorMessage,
		Users:     rows,
		CSRFToken: token,
		TabBar:    tabBarHTML(tabSettings, s.unreadTotal(r.Context(), username)),
		AppHeader: appHeaderHTML(username, token),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}, "ユーザー管理画面描けんかったわ")
}

func (s *Server) handleUsersPost(w http.ResponseWriter, r *http.Request, username string) {
	// ユーザー管理操作は直列化するんや。作成時の残存 jar 掃除と
	// 削除時の jar 消去が競合したら、前任者の jar が新ユーザーに
	// 渡りかねへんからな。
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
	// スーパー管理者 (環境変数ユーザー) は下位の管理者から操作
	// できへんのや — 一覧に出えへんだけやなく、URL 直打ちの
	// POST でも弾くで (決定事項16改訂版)。本人でも削除・降格は
	// できへん (環境変数の組が残るから意味があらへんし、画面の
	// 表示と実態が食い違う罠になる)。本人のパスワード変更だけ
	// 通すんや (DB 側パスワードは本人のもんやからな)。
	if target == s.cfg.User && action != "create" {
		switch {
		case username != s.cfg.User:
			// スーパー管理者の存在を下位管理者へ推測させんよう、
			// 不存在ユーザーと同じエラーを返すで。
			err = store.ErrUserNotFound
		case action == "delete" || action == "demote" || action == "promote":
			err = errSuperAdminProtected
		}
		if err != nil {
			// 失敗文言は D として ?error= で返す（§2.3）。
			redirectWithFlash(w, r, "/settings/users", "error", userActionErrorMessage(err))
			return
		}
	}
	switch action {
	case "create":
		if !store.ValidUsername(target) {
			err = store.ErrInvalidUsername
			break
		}
		if password == "" {
			err = errPasswordRequired
			break
		}
		// 環境変数ユーザー (スーパー管理者) と正規化後にぶつかる
		// 名前は作らせへんのや: 接尾辞と jar ファイル名が衝突して、
		// スーパー管理者の資格で投稿できてまうからな。
		if store.UsernameCollisionKey(target) == store.UsernameCollisionKey(s.cfg.User) {
			if target == s.cfg.User {
				err = store.ErrUserExists
			} else {
				err = store.ErrUsernameCollision
			}
			break
		}
		// 既存 DB ユーザーとの完全一致・大文字小文字/記号衝突を先に検証するで:
		// 検証前に removeUserJarFiles を走らせると、Windows/macOS 等の
		// 大文字小文字非区別 FS で既存ユーザーの生きた cookie jar を消してまうからな。
		existingUsers, lerr := s.store.ListUsers(r.Context())
		if lerr != nil {
			err = lerr
			break
		}
		targetKey := store.UsernameCollisionKey(target)
		for _, u := range existingUsers {
			if u.Username == target {
				err = store.ErrUserExists
				break
			}
			if store.UsernameCollisionKey(u.Username) == targetKey {
				err = store.ErrUsernameCollision
				break
			}
		}
		if err != nil {
			break
		}
		// ここまで来て初めて「新規 or 削除済み同名再作成」が確定や。
		// 前任者の残存 jar とサムネイルキャッシュを掃除してから作るで。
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
		err = s.store.CreateUser(r.Context(), target, password, r.FormValue("is_admin") == "1")
		if err == nil && s.thumbs != nil {
			// 同名再作成やったら、削除時に付けたサムネイル
			// キャッシュの無効化 (dead 印) を外すんや。世代も
			// 進むから、前任者の頃に始まった取得は保存できへんで。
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
		err = s.store.SetUserPassword(r.Context(), target, password)
		message = "ユーザー「" + target + "」のパスワード変えたで"
	case "promote":
		err = s.store.SetUserAdmin(r.Context(), target, true)
		message = "ユーザー「" + target + "」を管理者にしたで"
	case "demote":
		err = s.store.SetUserAdmin(r.Context(), target, false)
		message = "ユーザー「" + target + "」を通常に戻したで"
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
	errSuperAdminProtected  = errors.New("スーパー管理者は削除も降格もできへんのや（環境変数側の管理やで）")
	errPasswordRequired     = errors.New("パスワードを入れてや")
	errCannotDeleteSelf     = errors.New("自分は消せへんのや")
	errResidualJarCleanup   = errors.New("前任者の cookie jar ファイルが残っとって消せへんのや。手で消してから作ってや")
	errResidualThumbCleanup = errors.New("前任者のサムネイルキャッシュが残っとって消せへんのや")
	errDeleteJarCleanup     = errors.New("ユーザーは消えたけど cookie jar ファイルが消せんかったわ。手で消すまで同名ユーザーは作れへんで")
)

func userActionErrorMessage(err error) string {
	switch {
	case errors.Is(err, store.ErrUserExists):
		return "そのユーザー名はもうおるで"
	case errors.Is(err, store.ErrUserNotFound):
		return "そのユーザーおらへんで"
	case errors.Is(err, store.ErrInvalidUsername):
		return "ユーザー名の形があかんのや（英数字と _ - 、32文字まで、先頭は英数字や）"
	case errors.Is(err, store.ErrUsernameCollision):
		return "そのユーザー名は既存ユーザーとぶつかるんや（大文字小文字と - / _ の違いだけの名前は作れへんで）"
	case errors.Is(err, store.ErrLastAdmin):
		return "最後の管理者は消したり降格したりできへんのや"
	case errors.Is(err, errSuperAdminProtected),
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
// 無効化するんや (ユーザー削除時や)。キャッシュを外すだけやと、
// 削除前に始まった投稿が参照を持ち続けとって、消したはずの
// jar ファイルを書き戻して復活させてまうからな。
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
// (.tmp) を消すんや。どっちもセッション値が入っとるから、
// ユーザー削除時と同名再作成前の掃除で両方消すで。
// 無いのは正常や (エラーにせえへん)。
func removeUserJarFiles(jarPath string) error {
	var firstErr error
	for _, path := range []string{jarPath, jarPath + ".tmp"} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
