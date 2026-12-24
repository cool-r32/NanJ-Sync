package post

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

// storedCookie は永続化する cookie 1個分やで。jar ファイルそのものが
// セッションやねん。有効期限なしの cookie（MonaTicket みたいな
// セッション cookie）は再起動をまたいでわざわざ残しとるんや。消してもうたら
// サーバーの未登録の 5ch アイデンティティ（どんぐりの
// 警備員レベルや）がコンテナ再構築のたびにリセットされてまうんやで。
type storedCookie struct {
	Name     string    `json:"name"`
	Value    string    `json:"value"`
	Domain   string    `json:"domain"` // cookie がマッチするホストか親ドメインやで
	HostOnly bool      `json:"host_only,omitempty"`
	Path     string    `json:"path"`
	Expires  time.Time `json:"expires,omitempty"` // ゼロ値やったら有効期限なしやで
	Secure   bool      `json:"secure,omitempty"`
}

type jarFile struct {
	Cookies []storedCookie `json:"cookies"`
}

// Jar は投稿モジュール専用の http.CookieJar やで。変更のたびに
// JSON ファイルへ永続化しとるから、5ch セッションは再起動でも
// 生き残るんや。実装しとるのは bbs.cgi フローに要る RFC 6265 の
// 部分集合や。host-only と domain cookie、パス前方一致、有効期限、
// Secure フラグやな。読み取り経路とはわざわざ分けてあるんや
// （pkg/dat は cookie を一切送らへん）。投稿の状態を読み取りや
// 同期に漏らしたらあかんのやで。
type Jar struct {
	mu      sync.Mutex
	path    string // "" やったらメモリ上だけやで
	cookies []storedCookie
	// dead は Invalidate された印や。立ったら読み書き全部
	// 止まるんやで (ユーザー削除時や)。
	dead bool
}

// Invalidate は jar を無効化するんや (ユーザー削除時や)。
// メモリ上の cookie を捨てて、以降の SetCookies / RemoveCookie /
// Cookies / 保存を全部止めるで。削除前に始まった投稿が参照を
// 持ち続けとっても、消したはずの jar ファイルを書き戻して
// 復活させることはできへんのや (同名再作成で前任者の
// UPLIFT sid・MonaTicket・どんぐりが継承されたらあかんからな)。
func (j *Jar) Invalidate() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.dead = true
	j.cookies = nil
}

// NewJar は path の cookie ファイルを開く（なけりゃ作る）んやで。
// ファイルが無かったら空の jar や。壊れとったらエラーや。壊れたセッション
// ストアを黙ってリセットせんと、起動時に気付けるようにするためやで。
func NewJar(path string) (*Jar, error) {
	jar := &Jar{path: path}
	if path == "" {
		return jar, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return jar, nil
		}
		return nil, fmt.Errorf("read post cookie file: %w", err)
	}
	var file jarFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("parse post cookie file: %w", err)
	}
	jar.cookies = file.Cookies
	return jar, nil
}

// SetCookies は http.CookieJar の実装やで。cookie のキーは
// （名前、マッチするドメイン、host-only、パス）や。有効期限切れの cookie は
// そのエントリを消すんや。変更は全部永続化するで。
func (j *Jar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	if u == nil || len(cookies) == 0 {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.dead {
		return
	}
	changed := false
	for _, cookie := range cookies {
		domain, hostOnly, ok := matchDomain(u, cookie)
		if !ok {
			continue
		}
		path := cookie.Path
		if path == "" || !strings.HasPrefix(path, "/") {
			path = defaultCookiePath(u.Path)
		}
		entry := storedCookie{
			Name:     cookie.Name,
			Value:    cookie.Value,
			Domain:   domain,
			HostOnly: hostOnly,
			Path:     path,
			Secure:   cookie.Secure,
		}
		if cookie.MaxAge > 0 {
			entry.Expires = time.Now().Add(time.Duration(cookie.MaxAge) * time.Second)
		} else if !cookie.Expires.IsZero() {
			entry.Expires = cookie.Expires
		}
		expired := cookie.MaxAge < 0 || (!entry.Expires.IsZero() && !entry.Expires.After(time.Now()))
		j.cookies = removeCookie(j.cookies, entry)
		if !expired {
			j.cookies = append(j.cookies, entry)
		}
		changed = true
	}
	if changed {
		j.saveLocked()
	}
}

// RemoveCookie は、指定した名前で u のホストへ送られるはずの
// 保存済み cookie を全部消すんや（ホストのマッチは Cookies と
// 同じや）。変更は永続化するで。何か消したかどうかを返すんや。
// 呼び出し側は、以前に自分が仕込んだ cookie ― UPLIFT の sid や ― を、
// もう保証できんくなった時点で取り下げるために使うんや。古い値を
// 二度と提示せんためやで。
func (j *Jar) removeMatchingLocked(match func(storedCookie) bool) bool {
	kept := j.cookies[:0]
	removed := false
	for _, stored := range j.cookies {
		if match(stored) {
			removed = true
			continue
		}
		kept = append(kept, stored)
	}
	// 末尾はゼロで埋めるんや。バッキング配列に消した値が残ったらあかんからな。
	for i := len(kept); i < len(j.cookies); i++ {
		j.cookies[i] = storedCookie{}
	}
	j.cookies = kept
	if removed {
		j.saveLocked()
	}
	return removed
}

func (j *Jar) RemoveCookie(u *url.URL, name string) bool {
	if u == nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.dead {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return j.removeMatchingLocked(func(stored storedCookie) bool {
		storedDomain := strings.ToLower(stored.Domain)
		return strings.EqualFold(stored.Name, name) &&
			(storedDomain == host || (!stored.HostOnly && strings.HasSuffix(host, "."+storedDomain)))
	})
}

// RemoveCookieAllHosts は全ホストから指定名（大文字小文字無視）の cookie を消すんや。
// 旧実装が jar へ永続化した UPLIFT sid を掃除するために使うで。
func (j *Jar) RemoveCookieAllHosts(name string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.dead {
		return false
	}
	return j.removeMatchingLocked(func(stored storedCookie) bool {
		return strings.EqualFold(stored.Name, name)
	})
}

// Cookies は http.CookieJar の実装やで。URL のホスト、パス、スキームに
// マッチして、まだ期限切れやない保存済み cookie を返すんや。
func (j *Jar) Cookies(u *url.URL) []*http.Cookie {
	if u == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.dead {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	path := u.Path
	if path == "" {
		path = "/"
	}
	now := time.Now()
	out := make([]*http.Cookie, 0, len(j.cookies))
	for _, stored := range j.cookies {
		if !stored.Expires.IsZero() && !stored.Expires.After(now) {
			continue
		}
		storedDomain := strings.ToLower(stored.Domain)
		if stored.HostOnly {
			if host != storedDomain {
				continue
			}
		} else if host != storedDomain && !strings.HasSuffix(host, "."+storedDomain) {
			continue
		}
		if !cookiePathMatches(path, stored.Path) {
			continue
		}
		if stored.Secure && u.Scheme != "https" {
			continue
		}
		out = append(out, &http.Cookie{Name: stored.Name, Value: stored.Value})
	}
	return out
}

// cookiePathMatches は RFC 6265 §5.1.4 に準拠したパス境界マッチや。
// Path=/test が /testing に誤マッチせんように境界 '/' を確認するで。
func cookiePathMatches(reqPath, cookiePath string) bool {
	if reqPath == cookiePath {
		return true
	}
	if !strings.HasPrefix(reqPath, cookiePath) {
		return false
	}
	if strings.HasSuffix(cookiePath, "/") {
		return true
	}
	return len(reqPath) > len(cookiePath) && reqPath[len(cookiePath)] == '/'
}

// matchDomain は Set-Cookie が適用されるドメインを決めるんやで。
// 大文字小文字を小文字へ正規化し、IP リテラルへの Domain 属性や
// Public Suffix (.io / .net / .co.jp 等) への cookie 注入を拒否するで。
func matchDomain(u *url.URL, cookie *http.Cookie) (domain string, hostOnly bool, ok bool) {
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", false, false
	}
	if cookie.Domain == "" {
		return host, true, true
	}
	domain = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(cookie.Domain), "."))
	if domain == "" {
		return "", false, false
	}
	if net.ParseIP(host) != nil || net.ParseIP(domain) != nil {
		return "", false, false
	}
	if suffix, _ := publicsuffix.PublicSuffix(domain); domain == suffix {
		return "", false, false
	}
	if host != domain && !strings.HasSuffix(host, "."+domain) {
		return "", false, false
	}
	return domain, false, true
}

func defaultCookiePath(requestPath string) string {
	if requestPath == "" || !strings.HasPrefix(requestPath, "/") {
		return "/"
	}
	if idx := strings.LastIndex(requestPath, "/"); idx > 0 {
		return requestPath[:idx]
	}
	return "/"
}

func removeCookie(cookies []storedCookie, target storedCookie) []storedCookie {
	out := cookies[:0]
	targetDomain := strings.ToLower(target.Domain)
	for _, cookie := range cookies {
		if cookie.Name == target.Name && strings.EqualFold(cookie.Domain, targetDomain) &&
			cookie.HostOnly == target.HostOnly && cookie.Path == target.Path {
			continue
		}
		out = append(out, cookie)
	}
	for i := len(out); i < len(cookies); i++ {
		cookies[i] = storedCookie{}
	}
	return out
}

// saveLocked は jar をアトミックに書くんや（一時ファイル＋リネームや）。
// 書き込み途中でクラッシュしてもセッションが途中で切れへんようにやで。永続化は
// ベストエフォートや。保存に失敗したらログに残して、投稿は
// メモリ上の jar で続けるんや。失敗時の姿は次回再起動でのセッション
// リセットであって、サーバーが壊れることやあらへんのやで。
func (j *Jar) saveLocked() {
	if j.path == "" || j.dead {
		return
	}
	raw, err := json.Marshal(jarFile{Cookies: j.cookies})
	if err != nil {
		log.Printf("post jar: cookie の marshal に失敗したわ: %v", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0o755); err != nil {
		log.Printf("post jar: ディレクトリ作れんかったわ: %v", err)
		return
	}
	tmp := j.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		log.Printf("post jar: cookie 書けんかったわ: %v", err)
		return
	}
	if err := os.Rename(tmp, j.path); err != nil {
		log.Printf("post jar: cookie の rename に失敗したわ: %v", err)
	}
}
