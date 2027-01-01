package app

import (
	"context"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const (
	authFailWindow       = time.Minute
	authFailMaxPerWindow = 30
	authFailMaxBuckets   = 1024
)

// 認証済みユーザーをリクエストコンテキストに載せるキー。
// fontStyle のような「描画のたびに必要だが引数で引き回すには
// 深い」箇所が、認証済みユーザー名と管理者フラグをここから
// 読む (WishList 06)。
type authContextKey struct{}

type authInfo struct {
	username string
	isAdmin  bool
}

func usernameFromContext(ctx context.Context) string {
	if info, ok := ctx.Value(authContextKey{}).(authInfo); ok {
		return info.username
	}
	return ""
}

func isAdminFromContext(ctx context.Context) bool {
	if info, ok := ctx.Value(authContextKey{}).(authInfo); ok {
		return info.isAdmin
	}
	return false
}

func parseValidPort(port string) bool {
	if port == "" || len(port) > 5 {
		return false
	}
	n := 0
	for i := 0; i < len(port); i++ {
		c := port[i]
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	return n >= 1 && n <= 65535
}

func parseIPToken(raw string, strictXFF bool) (netip.Addr, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return netip.Addr{}, false
	}
	host := trimmed
	bracketed := false
	if h, p, err := net.SplitHostPort(trimmed); err == nil && h != "" {
		if strictXFF && !parseValidPort(p) {
			return netip.Addr{}, false
		}
		bracketed = strings.HasPrefix(trimmed, "[")
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		bracketed = true
		host = host[1 : len(host)-1]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	if strictXFF && bracketed && !addr.Is6() {
		return netip.Addr{}, false
	}
	if addr.Zone() != "" {
		if strictXFF {
			return netip.Addr{}, false
		}
		addr = addr.WithZone("")
	}
	return addr.Unmap(), true
}

func formatClientIPKey(addr netip.Addr) string {
	addr = addr.Unmap()
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

func clientIPKey(remoteAddr string) string {
	if addr, ok := parseIPToken(remoteAddr, false); ok {
		return formatClientIPKey(addr)
	}
	trimmed := strings.TrimSpace(remoteAddr)
	host, _, err := net.SplitHostPort(trimmed)
	if err != nil || host == "" {
		return trimmed
	}
	return host
}

func isTrustedProxyPeer(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsPrivate()
}

// clientIPKey はリクエストの接続元 IP キー（IPv4 フル / IPv6 /64 マスク）を返す。
// MONASYNC_TRUST_PROXY が有効かつ直接の接続元 RemoteAddr がループバックまたは
// プライベートアドレス（RFC 1918 / IPv6 ULA）のときに限り、
// X-Forwarded-For の全ヘッダ行を右から左へ走査して最初の非ループバック IP を採用する。
// 空要素・空ヘッダ行・不正 IP・不正ポート・ゾーン ID・非ルーティング特殊アドレスを検出した場合や、
// 全要素がループバックの場合は RemoteAddr に戻る。
func (s *Server) clientIPKey(r *http.Request) string {
	if r == nil {
		return ""
	}
	peerAddr, peerOK := parseIPToken(r.RemoteAddr, false)
	if !s.cfg.TrustProxy || !peerOK || !isTrustedProxyPeer(peerAddr) {
		return clientIPKey(r.RemoteAddr)
	}
	headers := r.Header.Values("X-Forwarded-For")
	if len(headers) == 0 {
		return formatClientIPKey(peerAddr)
	}
	var tokens []string
	for _, h := range headers {
		if strings.TrimSpace(h) == "" {
			return formatClientIPKey(peerAddr)
		}
		tokens = append(tokens, strings.Split(h, ",")...)
	}
	for i := len(tokens) - 1; i >= 0; i-- {
		addr, ok := parseIPToken(tokens[i], true)
		if !ok {
			return formatClientIPKey(peerAddr)
		}
		if addr.IsLoopback() {
			continue
		}
		if addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() {
			return formatClientIPKey(peerAddr)
		}
		return formatClientIPKey(addr)
	}
	return formatClientIPKey(peerAddr)
}

func (s *Server) authRateLimited(ip string) bool {
	if ip == "" {
		return false
	}
	now := time.Now()
	cutoff := now.Add(-authFailWindow)
	s.authFail.mu.Lock()
	defer s.authFail.mu.Unlock()
	hits := s.authFail.fails[ip]
	if len(hits) == 0 {
		return false
	}
	kept := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(s.authFail.fails, ip)
		return false
	}
	s.authFail.fails[ip] = kept
	return len(kept) >= authFailMaxPerWindow
}

func (s *Server) recordAuthFailure(ip string) {
	if ip == "" {
		return
	}
	now := time.Now()
	cutoff := now.Add(-authFailWindow)
	s.authFail.mu.Lock()
	defer s.authFail.mu.Unlock()
	if s.authFail.fails == nil {
		s.authFail.fails = make(map[string][]time.Time)
	}
	if _, exists := s.authFail.fails[ip]; !exists && len(s.authFail.fails) >= authFailMaxBuckets {
		for k, v := range s.authFail.fails {
			if len(v) == 0 || !v[len(v)-1].After(cutoff) {
				delete(s.authFail.fails, k)
			}
		}
		// それでも上限に達している場合は最古のエントリを追い出してメモリ上限を守る。
		for len(s.authFail.fails) >= authFailMaxBuckets {
			var oldestKey string
			var oldestTime time.Time
			first := true
			for k, v := range s.authFail.fails {
				var ts time.Time
				if len(v) > 0 {
					ts = v[len(v)-1]
				}
				if first || ts.Before(oldestTime) {
					oldestKey = k
					oldestTime = ts
					first = false
				}
			}
			delete(s.authFail.fails, oldestKey)
		}
	}
	hits := s.authFail.fails[ip]
	kept := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	s.authFail.fails[ip] = append(kept, now)
}

// verifyCredentials は環境変数アカウント一覧または DB の users テーブルで Web ログイン用資格情報を検証する。
// API パスワードが発行済み・設定済みであってもここでは受け付けない。
// 特権判定は環境変数アカウントかどうかだけで決め、DB の is_admin 列は使わない（決定）。
func (s *Server) verifyCredentials(ctx context.Context, username, password string) (authInfo, bool, error) {
	if acc, ok := s.cfg.VerifyEnvLoginAccount(username, password); ok {
		return authInfo{username: acc.Username, isAdmin: true}, true, nil
	}
	if s.cfg.IsEnvAccount(username) {
		return authInfo{}, false, nil
	}
	if username != "" {
		user, verified, err := s.store.VerifyUserPassword(ctx, username, password)
		if err != nil {
			return authInfo{}, false, err
		}
		if verified {
			return authInfo{username: user.Username, isAdmin: false}, true, nil
		}
	}
	return authInfo{}, false, nil
}

// verifyAPICredentials は同期 API（Basic 認証）向けに資格情報を検証する。
// API パスワードが発行済み・設定済みのアカウントでは API パスワードのみを受け付け、
// 未発行・未設定のアカウントでは従来どおりログイン用パスワードを受け付ける。
func (s *Server) verifyAPICredentials(ctx context.Context, username, password string) (authInfo, bool, error) {
	if acc, ok := s.cfg.VerifyEnvAPIAccount(username, password); ok {
		return authInfo{username: acc.Username, isAdmin: true}, true, nil
	}
	if s.cfg.IsEnvAccount(username) {
		return authInfo{}, false, nil
	}
	if username != "" {
		user, verified, err := s.store.VerifyUserAPIPassword(ctx, username, password)
		if err != nil {
			return authInfo{}, false, err
		}
		if verified {
			return authInfo{username: user.Username, isAdmin: false}, true, nil
		}
	}
	return authInfo{}, false, nil
}

// authenticate は同期 API (/api/sync 系) 専用の Basic 認証検証 (WishList 06)。
// WebUI ハンドラは authenticateSession を使う（ブラウザが Basic 資格情報を
// 保持して自動ログインし続けるとログオフが成立しないため）。
// 照合先は2つある:
//
//   - 環境変数の組 (MONASYNC_USER / MONASYNC_PASSWORD): 現在の
//     ユーザー。移行後はフォールバック (復旧手段) として残り、
//     この組でも管理者としてログインできる。既存端末
//     (ChMate/Siki) の設定がそのまま動くのもこの経路による。
//   - DB の users テーブル: 管理画面で作成したユーザー。
//     パスワードは Argon2id ハッシュと照合する。
//
// 比較は定数時間で行う。成功時は認証情報をリクエスト
// コンテキストにも載せる。
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (string, bool) {
	username, password, ok := r.BasicAuth()
	ip := s.clientIPKey(r)
	if ok {
		if s.authRateLimited(ip) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return "", false
		}
		info, verified, err := s.verifyAPICredentials(r.Context(), username, password)
		if err != nil {
			log.Printf("認証の照合でエラーや: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return "", false
		}
		if verified {
			*r = *r.WithContext(context.WithValue(r.Context(), authContextKey{}, info))
			return info.username, true
		}
		s.recordAuthFailure(ip)
	}
	logIP := ip
	if logIP == "" {
		logIP = r.RemoteAddr
	}
	log.Printf("認証失敗や: ユーザー %q（接続元 %s）", username, logIP)
	w.Header().Set("WWW-Authenticate", `Basic realm="MonaSync"`)
	http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
	return "", false
}

func (s *Server) authenticateAdmin(w http.ResponseWriter, r *http.Request) (string, bool) {
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return "", false
	}
	if !isAdminFromContext(r.Context()) {
		http.Error(w, "ユーザー管理は管理者だけやで", http.StatusForbidden)
		return "", false
	}
	return username, true
}
