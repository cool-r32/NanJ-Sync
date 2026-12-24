package app

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"strings"
)

func (s *Server) threadLinkSecret() []byte {
	s.linkSecret.once.Do(func() {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			log.Printf("viewer: リンク署名鍵の生成失敗: %v", err)
			return
		}
		s.linkSecret.secret = key
	})
	return s.linkSecret.secret
}

// signThreadLink はレス内リンク経由の未登録スレ表示を許可するための
// ユーザー＋スレ URL 紐付け HMAC-SHA256 署名（先頭 16 バイトの hex）を返すで。
func (s *Server) signThreadLink(username, threadURL string) string {
	secret := s.threadLinkSecret()
	if len(secret) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(username))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(threadURL))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func (s *Server) verifyThreadLinkSig(username, threadURL, sig string) bool {
	sig = strings.TrimSpace(sig)
	if sig == "" {
		return false
	}
	expected := s.signThreadLink(username, threadURL)
	if expected == "" {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(expected))
}

// isStrictSameOriginNavigation は未登録スレのリンク経由表示で、
// ブラウザのアドレスバー直打ち（Sec-Fetch-Site: none）や他サイト遷移
// （cross-site / same-site）を弾き、同一オリジン内のクリック遷移だけを許可するで。
func isStrictSameOriginNavigation(r *http.Request) bool {
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		return sfs == "same-origin"
	}
	return sameOriginRequest(r)
}

func isPrefetchRequest(r *http.Request) bool {
	for _, h := range []string{"Sec-Purpose", "Sec-Fetch-Mode", "Purpose", "X-Purpose", "X-Moz"} {
		v := strings.ToLower(r.Header.Get(h))
		if strings.Contains(v, "prefetch") || strings.Contains(v, "prerender") {
			return true
		}
	}
	return false
}
