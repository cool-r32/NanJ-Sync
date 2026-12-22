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
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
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

var usersPageTmpl = template.Must(template.New("users-page").Parse(`<!DOCTYPE html>
<html lang="ja" data-theme="{{.Theme}}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>なんJ Sync — ユーザー管理やで</title>
  {{.FontStyle}}` + themeStyleHTML + `
  <style>
    :root { color-scheme: light; --ink: #1d1a17; --muted: #6b6258; --line: rgba(77,57,36,0.16); --accent: #0f766e; --accent-strong: #115e59; }
    * { box-sizing: border-box; }
    body { margin: 0; padding-bottom: 88px; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Hiragino Sans", "Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Yu Gothic", "Noto Sans JP", "Noto Sans CJK JP", Roboto, sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    /* h1・.notice・nav.links・.badge・button.sub のページ規則は
       削除した（§2.6.2）：ベース（theme.go）が同じ項目を決めて
       おり、ページ側は負けていた／重なっていたためや。
       h2 は色だけ削除し、サイズ・margin は残す。.meta 規則は
       説明文を .sub に変えた（§2.4.3）ため使う箇所がなくなり、
       あわせて削除した（色・サイズはベースの .sub 規則が決める）。
       section.card は角・背景を削除し、罫・padding・margin を残す。
       button は角・背景・文字色・padding を削除し、ベースの
       B 規則に移した。button.danger は B''（§2.2.4）として
       危険 tint 地・危険文字に変えた。
       .notice の font-size（0.92rem）は統一性レビュー F16 で
       削除した：メッセージの文字サイズは全ページ本文サイズに
       統一する（viewer.go・board.go・newthread.go・posting.go の
       同規則も同時に外した）。 */
    h2 { font-size: 1.05rem; margin: 22px 0 8px; }
    section.card { border: 1px solid var(--line); padding: 14px; margin: 12px 0; }
    /* table.users は板一覧・板ページ系統に揃える（§3.12）：
       表全体の罫を足し、padding を 9px 12px に変えて
       font-size を足し、th に muted・0.8rem を足す。
       背景・角・overflow: hidden は足さない（ベースが決める／
       行内にはみ出し扱いが変わる要素があるため）。 */
    table.users { width: 100%; border-collapse: collapse; border: 1px solid var(--line); }
    table.users th, table.users td { text-align: left; padding: 9px 12px; border-bottom: 1px solid var(--line); vertical-align: top; font-size: 0.92rem; }
    table.users th { color: var(--muted); font-size: 0.8rem; }
    table.users tr:last-child td { border-bottom: 0; }
    form.inline { display: inline; }
    form.stack label { display: block; font-size: 0.85rem; font-weight: 700; color: var(--muted); margin: 10px 0 4px; }
    form.stack input[type="text"], form.stack input[type="password"] { width: 100%; font: inherit; padding: 8px 10px; border: 1px solid var(--line); border-radius: 0; background: #fff; color: var(--ink); }
    form.stack label.check { display: flex; align-items: center; gap: 8px; font-weight: 400; color: var(--ink); }
    button { border: 0; font: inherit; font-weight: 700; cursor: pointer; }
    button.danger { background: var(--danger-bg); color: var(--danger); }
    /* button.sub（B'）の padding は、ベースの B' 規則が決めて
       いないため、変更前のページ規則の値（6px 14px）を残す
       （§2.6 の原則。セルフレビュー M-1 の対処）。
       button.danger（B''）の padding は統一性レビュー F7 で
       B'' の基準（10px 14px）に揃えた（例外なし）。 */
    button.sub { padding: 6px 14px; }
    button.danger { padding: 10px 14px; }
    .row-actions { display: flex; gap: 6px; flex-wrap: wrap; align-items: center; }
    .row-actions input[type="password"] { font: inherit; padding: 5px 8px; border: 1px solid var(--line); border-radius: 8px; background: #fff; color: var(--ink); }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/settings">← 設定に戻るで</a></nav>
    <h1>ユーザー管理やで</h1>
    <div class="sub">管理者だけが見れる画面や。お気に入り・既読・設定・書き込みの資格はユーザーごとに分かれとるで</div>
    {{if .Message}}<p class="notice" id="users-message">{{.Message}}</p>{{end}}
    {{if .Error}}<p class="notice notice-state">{{.Error}}</p>{{end}}

    <section class="card">
      <h2>ユーザー一覧やで</h2>
      <table class="users">
        <tr><th>ユーザー名</th><th>種別</th><th>操作</th></tr>
        {{range .Users}}
        <tr>
          <td>{{.Username}}{{if eq .Username $.Username}}（あんたやで）{{end}}</td>
          <td>{{if .IsSuperAdmin}}<span class="badge">スーパー管理者やで（環境変数）</span>{{else if .IsAdmin}}<span class="badge">管理者やで</span>{{else}}通常やで{{end}}</td>
          <td>
            <div class="row-actions">
              <form class="inline" method="post" action="/settings/users">
                <input type="hidden" name="csrf" value="{{$.CSRFToken}}">
                <input type="hidden" name="action" value="password">
                <input type="hidden" name="username" value="{{.Username}}">
                <input type="password" name="password" placeholder="新しいパスワードやで" autocomplete="new-password" required>
                <button class="sub" type="submit">パスワード変更や</button>
              </form>
              {{if .IsSuperAdmin}}
              {{else if .IsAdmin}}
              <form class="inline" method="post" action="/settings/users">
                <input type="hidden" name="csrf" value="{{$.CSRFToken}}">
                <input type="hidden" name="action" value="demote">
                <input type="hidden" name="username" value="{{.Username}}">
                <button class="sub" type="submit">通常に戻すで</button>
              </form>
              {{else}}
              <form class="inline" method="post" action="/settings/users">
                <input type="hidden" name="csrf" value="{{$.CSRFToken}}">
                <input type="hidden" name="action" value="promote">
                <input type="hidden" name="username" value="{{.Username}}">
                <button class="sub" type="submit">管理者にするで</button>
              </form>
              {{end}}
              {{if and (ne .Username $.Username) (not .IsSuperAdmin)}}
              <form class="inline" method="post" action="/settings/users" onsubmit="return confirm('ほんまに消すんか？ お気に入りも設定も一緒に消えるで')">
                <input type="hidden" name="csrf" value="{{$.CSRFToken}}">
                <input type="hidden" name="action" value="delete">
                <input type="hidden" name="username" value="{{.Username}}">
                <button class="danger" type="submit">削除や</button>
              </form>
              {{end}}
            </div>
          </td>
        </tr>
        {{end}}
      </table>
      <p class="sub">最後の管理者は削除も降格もできへんのや。環境変数 (MONASYNC_USER / MONASYNC_PASSWORD) の組でも管理者としてログインできるで（復旧用や）。</p>
    </section>

    <section class="card">
      <h2>ユーザーを追加するで</h2>
      <form class="stack" method="post" action="/settings/users">
        <input type="hidden" name="csrf" value="{{.CSRFToken}}">
        <input type="hidden" name="action" value="create">
        <label for="f-username">ユーザー名やで（英数字と _ - 、32文字までや）</label>
        <input type="text" id="f-username" name="username" autocomplete="off" required>
        <label for="f-password">パスワードやで</label>
        <input type="password" id="f-password" name="password" autocomplete="new-password" required>
        <label class="check"><input type="checkbox" name="is_admin" value="1">管理者にするで</label>
        <div style="margin-top: 12px;"><button type="submit">追加するで</button></div>
      </form>
      <p class="sub">UPLIFT・どんぐりの資格はこの画面では設定できへんのや。.env に UPLIFT_EMAIL_&lt;ユーザー名の大文字&gt; みたいに書いて再起動やで。</p>
    </section>
` + forkCreditHTML() + `
  </main>
  {{.TabBar}}
  <script>
    // 一時的なお知らせ（ユーザー管理の成功メッセージ）は
    // 8秒たったらフェードして消えるで。一覧のメッセージと
    // おんなじ扱いや。失敗文言（.notice-state、?error=）は
    // 対象にせえへん（§2.3）。
    (() => {
      ` + stripMessageQueryJS + `
      const dismiss = (el) => {
        if (!el) { return; }
        if (el._dismissTimer) { clearTimeout(el._dismissTimer); }
        if (el._removeTimer) { clearTimeout(el._removeTimer); }
        el._dismissTimer = setTimeout(() => {
          el.style.transition = 'opacity 0.5s';
          el.style.opacity = '0';
          el._removeTimer = setTimeout(() => el.remove(), 500);
        }, 8000);
      };
      dismiss(document.getElementById('users-message'));
    })();
  </script>
</body>
</html>`))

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
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := usersPageTmpl.Execute(w, usersPageData{
		Username:  username,
		Message:   message,
		Error:     errorMessage,
		Users:     rows,
		CSRFToken: token,
		TabBar:    tabBarHTML(tabSettings, s.unreadTotal(r.Context(), username)),
		FontStyle: s.fontStyle(r.Context()),
		Theme:     s.themeName(r.Context()),
	}); err != nil {
		log.Printf("ユーザー管理画面描けんかったわ: %v", err)
	}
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
			http.Redirect(w, r, "/settings/users?error="+url.QueryEscape(userActionErrorMessage(err)), http.StatusSeeOther)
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
		http.Redirect(w, r, "/settings/users?error="+url.QueryEscape(userActionErrorMessage(err)), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings/users?message="+url.QueryEscape(message), http.StatusSeeOther)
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
	s.postersMu.Lock()
	poster := s.posters[username]
	delete(s.posters, username)
	s.postersMu.Unlock()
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
