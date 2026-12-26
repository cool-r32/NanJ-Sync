package app

import (
	"context"
	"crypto/subtle"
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

// 認証済みユーザーをリクエストコンテキストに載せるキーや。
// fontStyle みたいな「描画のたびに要るけど引数で引き回すには
// 深い」場所が、認証済みユーザー名と管理者フラグをここから
// 読むんやで (WishList 06)。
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

func clientIPKey(remoteAddr string) string {
	trimmed := strings.TrimSpace(remoteAddr)
	host, _, err := net.SplitHostPort(trimmed)
	if err != nil || host == "" {
		host = trimmed
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if addr.Is6() {
			return netip.PrefixFrom(addr, 64).Masked().String()
		}
		return addr.String()
	}
	return host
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
		// それでも上限に達しとったら最古のエントリを追い出してメモリ上限を守るで。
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

// verifyCredentials は環境変数の組または DB の users テーブルで資格情報を検証するで。
// 照合条件を Basic 認証（同期 API 専用）とフォームログインで共通化するんや。
func (s *Server) verifyCredentials(ctx context.Context, username, password string) (authInfo, bool, error) {
	// 環境変数ユーザー (MONASYNC_USER/PASSWORD) はスーパー管理者の
	// フォールバック認証として先に定数時間比較で照合するで。
	if s.cfg.User != "" &&
		subtle.ConstantTimeCompare([]byte(username), []byte(s.cfg.User)) == 1 &&
		subtle.ConstantTimeCompare([]byte(password), []byte(s.cfg.Password)) == 1 {
		return authInfo{username: username, isAdmin: true}, true, nil
	}
	if username != "" {
		user, verified, err := s.store.VerifyUserPassword(ctx, username, password)
		if err != nil {
			return authInfo{}, false, err
		}
		if verified {
			return authInfo{username: user.Username, isAdmin: user.IsAdmin}, true, nil
		}
	}
	return authInfo{}, false, nil
}

// authenticate は同期 API (/api/sync 系) 専用の Basic 認証検証や (WishList 06)。
// WebUI ハンドラは authenticateSession を使う（ブラウザが Basic 資格情報を
// 保持して自動ログインし続けるとログオフが成立しないためや）。
// 照合先は2つあるんや:
//
//   - 環境変数の組 (MONASYNC_USER / MONASYNC_PASSWORD): 現在の
//     ユーザーや。移行後はフォールバック (復旧手段) として残って、
//     この組でも管理者としてログインできるんや。既存端末
//     (ChMate/Siki) の設定がそのまま動くのもこの経路のおかげやで。
//   - DB の users テーブル: 管理画面で作ったユーザーや。
//     パスワードは Argon2id ハッシュと照合するんや。
//
// 比較は定数時間や。成功したら認証情報をリクエスト
// コンテキストにも載せるで。
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (string, bool) {
	username, password, ok := r.BasicAuth()
	ip := clientIPKey(r.RemoteAddr)
	if ok {
		if s.authRateLimited(ip) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return "", false
		}
		info, verified, err := s.verifyCredentials(r.Context(), username, password)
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
	log.Printf("認証失敗や: ユーザー %q（接続元 %s）", username, r.RemoteAddr)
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
