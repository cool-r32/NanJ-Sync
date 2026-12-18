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
	Username  string
	Message   string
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
    body { margin: 0; padding-bottom: 88px; font-family: "Yu Gothic UI", "Hiragino Sans", sans-serif; color: var(--ink); background: #fbf6ee; }
    .shell { width: min(880px, calc(100% - 20px)); margin: 16px auto 48px; }
    h1 { font-size: 1.25rem; line-height: 1.4; margin: 8px 0 4px; }
    h2 { font-size: 1.05rem; margin: 22px 0 8px; color: var(--accent-strong); }
    .meta { color: var(--muted); font-size: 0.85rem; margin-bottom: 12px; }
    .notice { padding: 10px 14px; border-left: 4px solid var(--accent); background: rgba(15,118,110,0.08); border-radius: 10px; margin: 10px 0; font-size: 0.92rem; }
    nav.links { display: flex; gap: 14px; flex-wrap: wrap; margin: 10px 0; font-size: 0.95rem; }
    nav.links a { color: var(--accent); font-weight: 700; }
    section.card { background: rgba(255,255,255,0.8); border: 1px solid var(--line); border-radius: 12px; padding: 14px; margin: 12px 0; }
    table.users { width: 100%; border-collapse: collapse; }
    table.users th, table.users td { text-align: left; padding: 8px 6px; border-bottom: 1px solid var(--line); vertical-align: top; }
    table.users tr:last-child td { border-bottom: 0; }
    .badge { display: inline-block; padding: 1px 8px; border-radius: 999px; background: rgba(15,118,110,0.12); color: var(--accent-strong); font-size: 0.8rem; font-weight: 700; }
    form.inline { display: inline; }
    form.stack label { display: block; font-size: 0.85rem; font-weight: 700; color: var(--muted); margin: 10px 0 4px; }
    form.stack input[type="text"], form.stack input[type="password"] { width: 100%; font: inherit; padding: 8px 10px; border: 1px solid var(--line); border-radius: 8px; background: #fff; color: var(--ink); }
    form.stack label.check { display: flex; align-items: center; gap: 8px; font-weight: 400; color: var(--ink); }
    button { border: 0; border-radius: 999px; padding: 6px 14px; background: var(--accent); color: #fff; font: inherit; font-weight: 700; cursor: pointer; }
    button.danger { background: #b42318; }
    button.sub { background: rgba(15,118,110,0.12); color: var(--accent-strong); }
    .row-actions { display: flex; gap: 6px; flex-wrap: wrap; align-items: center; }
    .row-actions input[type="password"] { font: inherit; padding: 5px 8px; border: 1px solid var(--line); border-radius: 8px; background: #fff; color: var(--ink); }
` + tabBarCSS + `  </style>
</head>
<body>
  <main class="shell">
    <nav class="links"><a href="/settings">← 設定に戻るで</a></nav>
    <h1>ユーザー管理やで</h1>
    <div class="meta">管理者だけが見れる画面や。お気に入り・既読・設定・書き込みの資格はユーザーごとに分かれとるで</div>
    {{if .Message}}<div class="notice">{{.Message}}</div>{{end}}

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
      <p class="meta">最後の管理者は削除も降格もできへんのや。環境変数 (MONASYNC_USER / MONASYNC_PASSWORD) の組でも管理者としてログインできるで（復旧用や）。</p>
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
      <p class="meta">UPLIFT・どんぐりの資格はこの画面では設定できへんのや。.env に UPLIFT_EMAIL_&lt;ユーザー名の大文字&gt; みたいに書いて再起動やで。</p>
    </section>
  </main>
  {{.TabBar}}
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
		s.renderUsersPage(w, r, username, r.URL.Query().Get("message"))
	case http.MethodPost:
		s.handleUsersPost(w, r, username)
	default:
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func (s *Server) renderUsersPage(w http.ResponseWriter, r *http.Request, username string, message string) {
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
	token, err := ensureCSRFToken(w, r)
	if err != nil {
		log.Printf("CSRF トークン作れんかったわ: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := usersPageTmpl.Execute(w, usersPageData{
		Username:  username,
		Message:   message,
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
			err = errors.New("そのユーザーは操作できへんのや")
		case action == "delete" || action == "demote" || action == "promote":
			err = errors.New("スーパー管理者は削除も降格もできへんのや（環境変数側の管理やで）")
		}
		if err != nil {
			http.Redirect(w, r, "/settings/users?message="+url.QueryEscape(userActionErrorMessage(err)), http.StatusSeeOther)
			return
		}
	}
	switch action {
	case "create":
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
		// 前任者の残存 jar があったら掃除してから作るんや。
		// 削除時に jar が消せんかった場合 (ファイルロック等) に、
		// そのまま同名再作成して前任者の UPLIFT sid・MonaTicket・
		// どんぐりを継承させたらあかんからな。消せへんかったら
		// 作成自体を拒否するで。既存ユーザーの jar は触らへん
		// (存在確認してからや。形の悪い名前もパスに使わへん)。
		if store.ValidUsername(target) {
			if _, found, gerr := s.store.GetUser(r.Context(), target); gerr != nil {
				err = gerr
				break
			} else if !found {
				if rerr := removeUserJarFiles(s.cfg.PostCookiePathFor(target)); rerr != nil {
					log.Printf("ユーザー %s の残存 cookie jar 消せんかったわ: %v", target, rerr)
					err = errors.New("前任者の cookie jar ファイルが残っとって消せへんのや。手で消してから作ってや")
					break
				}
				// 前任者のサムネイルキャッシュも掃除するんや
				// (WishList 13)。何を見たかを引き継いだら
				// あかんからな。消せへんかったら jar と同じく
				// 作成自体を拒否するで。
				if s.thumbs != nil {
					if rerr := s.thumbs.DeleteUserThumbs(r.Context(), target); rerr != nil {
						log.Printf("ユーザー %s の残存サムネイルキャッシュ消せんかったわ: %v", target, rerr)
						err = errors.New("前任者のサムネイルキャッシュが残っとって消せへんのや")
						break
					}
				}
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
			err = errors.New("自分は消せへんのや")
			break
		}
		err = s.store.DeleteUser(r.Context(), target)
		if err == nil {
			// 消えたユーザーの書き込みサービス・新着チェック状態・
			// cookie jar ファイルも全部消すんや。同名で作り直した
			// ときに前任者の投稿アイデンティティ (UPLIFT sid・
			// MonaTicket・どんぐり) や新着結果を引き継いだら
			// あかんからな (WishList 06 二周目レビュー指摘3)。
			s.forgetPoster(target)
			s.forgetFreshStatus(target)
			// サムネイルキャッシュも消すんや (WishList 13)。
			// 消せへんかった場合でも同名再作成前の掃除で
			// もう1回消しにいくから、ここではログ止まりやで。
			if s.thumbs != nil {
				if rerr := s.thumbs.DeleteUserThumbs(r.Context(), target); rerr != nil {
					log.Printf("ユーザー %s のサムネイルキャッシュ消せんかったわ: %v", target, rerr)
				}
			}
			if rerr := removeUserJarFiles(s.cfg.PostCookiePathFor(target)); rerr != nil {
				log.Printf("ユーザー %s の cookie jar 消せんかったわ: %v", target, rerr)
				err = errors.New("ユーザーは消えたけど cookie jar ファイルが消せんかったわ。手で消すまで同名ユーザーは作れへんで")
			}
		}
		message = "ユーザー「" + target + "」消したで"
	case "password":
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
		message = userActionErrorMessage(err)
		log.Printf("ユーザー管理の操作あかんかったわ (%s %s): %v", action, target, err)
	}
	http.Redirect(w, r, "/settings/users?message="+url.QueryEscape(message), http.StatusSeeOther)
}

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
	default:
		return "あかんかったわ: " + err.Error()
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
