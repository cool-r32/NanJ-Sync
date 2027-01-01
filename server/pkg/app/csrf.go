package app

// WishList 06 決定事項15: CSRF 対策はすべて塞ぐ。
//
// Basic 認証はブラウザが自動送信するため、他サイトのフォームや
// <img> から状態を変更させる攻撃が成立してしまう。対策は
// double-submit cookie 方式:
//
//   - 全ページで nanjsync_csrf cookie を発行する (Path=/、
//     SameSite=Strict)。JS (fetch / sendBeacon) が読んで
//     ヘッダやフォーム値に載せるため HttpOnly にはしない。
//     トークン自体は秘密ではない — 守るのは「他サイトは cookie
//     の中身を読めない」ことである。
//   - POST (状態を変えるメソッドすべて) は、フォーム欄 csrf か
//     X-CSRF-Token ヘッダが cookie と一致しなければ 403。
//   - 同期 API (/api/sync 系) は専ブラ用のため対象外
//     (ChMate / Siki は cookie を持たない)。
//   - GET の副作用 (スレ閲覧の既読進行・表示モード保存、
//     サムネイル取得) は sameOriginRequest で防ぐ
//     (viewer.go / thumb.go)。

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log"
	"net/http"
	"net/url"
	"strings"
)

const (
	csrfCookieName   = "nanjsync_csrf"
	csrfHeaderName   = "X-CSRF-Token"
	csrfFormField    = "csrf"
	maxFormBodyBytes = 2 << 20 // WebUI フォーム送信の上限 (2 MiB)
)

type csrfContextKey struct{}

// csrfTokenFromContext はミドルウェアが発行/確認したトークンを
// 返す (テンプレートの hidden 欄埋め込み用)。ミドルウェア
// を通らない経路 (テストの直接呼び出し等) では空を返す。
func csrfTokenFromContext(r *http.Request) string {
	if token, ok := r.Context().Value(csrfContextKey{}).(string); ok {
		return token
	}
	if cookie, err := r.Cookie(csrfCookieName); err == nil {
		return cookie.Value
	}
	return ""
}

// ensureCSRFToken は CSRF cookie が無ければ発行して、
// トークンを返す (double-submit 方式)。
func ensureCSRFToken(w http.ResponseWriter, r *http.Request) (string, error) {
	if cookie, err := r.Cookie(csrfCookieName); err == nil && cookie.Value != "" {
		return cookie.Value, nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    token,
		Path:     "/",
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
	return token, nil
}

// validCSRFToken は提示されたトークン (ヘッダ優先、次に
// フォーム欄) が cookie と一致するか確認する。
func validCSRFToken(r *http.Request) bool {
	cookie, err := r.Cookie(csrfCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	presented := r.Header.Get(csrfHeaderName)
	if presented == "" {
		presented = r.FormValue(csrfFormField)
	}
	return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(presented)) == 1
}

// csrfExemptPath は CSRF 対象外のパス: 同期 API は専ブラが
// cookie 無しで呼び出し、healthz と静的アイコンは状態を変えない。
func csrfExemptPath(path string) bool {
	switch path {
	case "/api/sync", "/api/sync1", "/api/sync3", "/healthz", "/favicon.ico", "/favicon-512.png":
		return true
	}
	return false
}

// csrfProtect は全 POST に CSRF トークンを要求する
// ミドルウェア。GET 等ではトークン cookie の発行だけ行う
// (次のフォーム送信に間に合うようにするため)。
func (s *Server) csrfProtect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if csrfExemptPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		token, err := ensureCSRFToken(w, r)
		if err != nil {
			log.Printf("CSRF トークン作れんかったわ: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			// 副作用のある GET はハンドラ側で sameOriginRequest
			// を確認する (viewer の既読進行・表示モード保存、
			// thumb の外部取得・キャッシュ書き込み)。
		default:
			// WebUI はファイルアップロードを受け付けない。未認証の
			// multipart/form-data でメモリ・一時ファイルを枯渇させる攻撃を
			// 防ぐため先に弾き、通常フォームもサイズ上限をかける。
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))), "multipart/") {
				http.Error(w, http.StatusText(http.StatusUnsupportedMediaType), http.StatusUnsupportedMediaType)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
			if !validCSRFToken(r) {
				http.Error(w, "CSRF トークンが合わへんのや。画面を開き直してや", http.StatusForbidden)
				return
			}
		}
		ctx := context.WithValue(r.Context(), csrfContextKey{}, token)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// sameOriginRequest は GET の副作用 (既読進行・表示モード保存・
// サムネイル取得)
// を許可してよいリクエストか判定する。判定材料は
// Fetch Metadata (Sec-Fetch-Site) を主とし、無い古いブラウザ
// 向けに Referer のホスト一致を予備とする:
//
//   - Sec-Fetch-Site が same-origin / same-site / none
//     (ブックマークやアドレス直接入力) → 許可
//   - cross-site → 拒否 (<img> 攻撃はこれに該当)
//   - ヘッダが無い場合、Referer が他ホストなら拒否、
//     Referer 無し・同ホストなら許可 (直接入力を壊さないため)
//   - csrf クエリが cookie と一致したら許可 (将来のリンク用)
//
// 残る穴: Fetch Metadata 非対応 + Referer 抑制の古いブラウザ
// からは <img> が通る。現代のブラウザはすべて Sec-Fetch-Site を
// 送るため、実質的に塞がれている。
func sameOriginRequest(r *http.Request) bool {
	if cookie, err := r.Cookie(csrfCookieName); err == nil && cookie.Value != "" {
		if presented := r.URL.Query().Get(csrfFormField); presented != "" &&
			subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(presented)) == 1 {
			return true
		}
	}
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Site")) {
	case "same-origin", "same-site", "none":
		return true
	case "cross-site":
		return false
	}
	referer := r.Header.Get("Referer")
	if referer == "" {
		return true
	}
	parsed, err := url.Parse(referer)
	if err != nil || parsed.Host == "" {
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host)
}
