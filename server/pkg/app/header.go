package app

import (
	"bytes"
	"html/template"
	"log"
	"net/http"
)

// 共通ヘッダは WebUI の認証済み全画面（ログイン画面を除く）に
// 出す上部固定バー。どの画面からでも 1 タップでログオフ
// できるよう、アプリ名のブランドリンク（h1 にはしない）、
// ログイン中ユーザー名、ヘルプリンク、既存の POST /logout フォーム（CSRF
// トークン必須）を 1 行に並べる。幅 480px 以下ではユーザー名を非表示にする。
//
// 配置は position: sticky; top: 0; の固定表示。本文より前面
// （.thread-toolbar の 5 や nav.floatbar の 10 より上）かつ、
// 下部タブバー・アンカーポップアップ（20）と衝突しない
// z-index: 15 にしている。色はすべて既存テーマの CSS 変数だけを
// 使い、新しい色値や角丸は追加しない。
//
// セレクタは header.app-header 配下に絞って詳細度を上げる:
// theme.go のスコープなし a:link / a:visited / a:hover や、
// users.html のページ内 button { border: 0; ... } に負けないよう
// するため。
const appHeaderCSS = `
    header.app-header { position: sticky; top: 0; z-index: 15; background: var(--bar-bg); border-bottom: 1px solid var(--line); }
    header.app-header .app-header-inner { width: min(900px, 100%); margin: 0 auto; padding: 6px 8px; display: flex; align-items: center; justify-content: space-between; gap: 8px; }
    header.app-header a.app-header-brand, header.app-header a.app-header-brand:link, header.app-header a.app-header-brand:visited { color: var(--ink); font-weight: 700; font-size: 0.95rem; line-height: 1.25; text-decoration: none; white-space: nowrap; flex-shrink: 0; }
    header.app-header a.app-header-brand:hover { background: transparent; text-decoration: underline; }
    header.app-header .app-header-actions { display: flex; align-items: center; gap: 8px; min-width: 0; }
    header.app-header .app-header-user { color: var(--muted); font-size: 0.8rem; line-height: 1.25; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    header.app-header .app-header-help { font-size: 0.85rem; line-height: 1.25; font-weight: 700; color: var(--accent-strong); text-decoration: none; white-space: nowrap; flex-shrink: 0; }
    header.app-header a.app-header-help:hover { background: transparent; text-decoration: underline; }
    header.app-header .app-header-logout { margin: 0; flex-shrink: 0; }
    header.app-header .app-header-logout-btn { font: inherit; font-size: 0.85rem; line-height: 1.25; font-weight: 700; padding: 4px 10px; background: var(--input-bg); color: var(--ink); border: 1px solid var(--line); border-radius: 0; cursor: pointer; white-space: nowrap; }
    header.app-header .app-header-logout-btn:active { background: var(--bar-pressed); }
    @media (max-width: 480px) { header.app-header .app-header-user { display: none; } }
`

type appHeaderData struct {
	Username  string
	CSRFToken string
}

var appHeaderTmpl = template.Must(template.New("app-header").Parse(`<header class="app-header"><div class="app-header-inner"><a class="app-header-brand" href="/">なんJ Sync <span style="white-space: nowrap;">(´・ω・｀)</span></a><div class="app-header-actions">{{if .Username}}<span class="app-header-user" title="{{.Username}}">{{.Username}}</span>{{end}}<a class="app-header-help" href="/help">ヘルプやで</a><form class="app-header-logout" method="post" action="/logout"><input type="hidden" name="csrf" value="{{.CSRFToken}}"><button type="submit" class="app-header-logout-btn">ログオフやで</button></form></div></div></header>`))

// appHeaderHTML は共通ヘッダの HTML 断片を描く。
func appHeaderHTML(username, csrfToken string) template.HTML {
	var buf bytes.Buffer
	if err := appHeaderTmpl.Execute(&buf, appHeaderData{Username: username, CSRFToken: csrfToken}); err != nil {
		log.Printf("共通ヘッダ描けんかったわ: %v", err)
		return ""
	}
	return template.HTML(buf.String())
}

// appHeader はリクエストコンテキストの認証済みユーザー名と
// CSRF トークンだけを使って共通ヘッダを描く。
// ensureCSRFToken は呼ばない（Set-Cookie の数を変えないため）。
func (s *Server) appHeader(r *http.Request) template.HTML {
	return appHeaderHTML(usernameFromContext(r.Context()), csrfTokenFromContext(r))
}
