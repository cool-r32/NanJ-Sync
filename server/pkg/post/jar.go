package post

import (
	"bytes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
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

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/net/publicsuffix"
)

const (
	jarCryptoVersion byte = 1
)

var (
	jarCryptoMagic = []byte("NJSCJAR\x00")

	// ErrEncryptedJarWithoutKey は鍵未設定の状態で暗号化済み cookie jar を読もうとしたときのエラー。
	ErrEncryptedJarWithoutKey = errors.New("post jar: encrypted cookie jar exists but encryption key is not set")
	// ErrJarDecryptFailed は暗号化済み cookie jar の復号または認証に失敗したときのエラー。
	ErrJarDecryptFailed = errors.New("post jar: failed to decrypt cookie jar")
)

// storedCookie は永続化する cookie 1個分。jar ファイルそのものが
// セッションである。有効期限なしの cookie（MonaTicket のような
// セッション cookie）は再起動をまたいであえて残している。消してしまうと
// サーバーの未登録の 5ch アイデンティティ（どんぐりの
// 警備員レベル）がコンテナ再構築のたびにリセットされてしまう。
type storedCookie struct {
	Name     string    `json:"name"`
	Value    string    `json:"value"`
	Domain   string    `json:"domain"` // cookie がマッチするホストか親ドメイン
	HostOnly bool      `json:"host_only,omitempty"`
	Path     string    `json:"path"`
	Expires  time.Time `json:"expires,omitempty"` // ゼロ値なら有効期限なし
	Secure   bool      `json:"secure,omitempty"`
}

type jarFile struct {
	Cookies []storedCookie `json:"cookies"`
}

// Jar は投稿モジュール専用の http.CookieJar。変更のたびに
// JSON ファイルへ永続化しているため、5ch セッションは再起動でも
// 生き残る。実装しているのは bbs.cgi フローに要る RFC 6265 の
// 部分集合（host-only と domain cookie、パス前方一致、有効期限、
// Secure フラグ）。読み取り経路とはあえて分けてある
// （pkg/dat は cookie を一切送らない）。投稿の状態を読み取りや
// 同期に漏らしてはならない。
type Jar struct {
	mu      sync.Mutex
	path    string // "" ならメモリ上だけ
	cookies []storedCookie
	aead    cipher.AEAD // 非 nil のとき XChaCha20-Poly1305 で暗号化保存する
	aad     []byte      // 追加認証データ（バージョン＋正規化ユーザー名）
	// dead は Invalidate された印。立つと読み書きすべて
	// 止まる (ユーザー削除時)。
	dead bool
}

// Invalidate は jar を無効化する (ユーザー削除時)。
// メモリ上の cookie を捨てて、以降の SetCookies / RemoveCookie /
// Cookies / 保存をすべて止める。削除前に始まった投稿が参照を
// 持ち続けていても、消したはずの jar ファイルを書き戻して
// 復活させることはできない (同名再作成で前任者の
// UPLIFT sid・MonaTicket・どんぐりが継承されてはならないため)。
func (j *Jar) Invalidate() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.dead = true
	j.cookies = nil
}

// NewJar は path の cookie ファイルを開く（無ければ作る）。
// ファイルが無ければ空の jar。壊れていればエラー。壊れたセッション
// ストアを黙ってリセットせず、起動時に気付けるようにするため。
func NewJar(path string) (*Jar, error) {
	return NewJarWithCrypto(path, nil, "")
}

// NewJarWithCrypto は暗号化設定付きで cookie ファイルを開く。
// key が nil または空のときは平文 JSON として動作する（ただし暗号化済み jar を
// 読んだ場合は上書きせず ErrEncryptedJarWithoutKey を返す）。
// key が 32 バイトのときは XChaCha20-Poly1305 で復号・保存し、既存の平文 JSON を
// 読んだ場合は次回の保存時に暗号化形式へ自動昇格する。
func NewJarWithCrypto(path string, key []byte, normalizedUsername string) (*Jar, error) {
	jar := &Jar{path: path}
	if len(key) != 0 {
		if len(key) != chacha20poly1305.KeySize {
			return nil, fmt.Errorf("post jar: encryption key must be %d bytes", chacha20poly1305.KeySize)
		}
		if normalizedUsername == "" {
			return nil, fmt.Errorf("post jar: normalized username is required for encryption")
		}
		aead, err := chacha20poly1305.NewX(key)
		if err != nil {
			return nil, fmt.Errorf("post jar: init cipher: %w", err)
		}
		jar.aead = aead
		jar.aad = []byte(fmt.Sprintf("nanjsync:v%d:jar:%s", jarCryptoVersion, normalizedUsername))
	}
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
	payload := raw
	if bytes.HasPrefix(raw, jarCryptoMagic) {
		if jar.aead == nil {
			return nil, ErrEncryptedJarWithoutKey
		}
		headerLen := len(jarCryptoMagic) + 1 + chacha20poly1305.NonceSizeX
		if len(raw) < headerLen+jar.aead.Overhead() {
			return nil, fmt.Errorf("%w: truncated file", ErrJarDecryptFailed)
		}
		if ver := raw[len(jarCryptoMagic)]; ver != jarCryptoVersion {
			return nil, fmt.Errorf("%w: unsupported version %d", ErrJarDecryptFailed, ver)
		}
		nonce := raw[len(jarCryptoMagic)+1 : headerLen]
		ciphertext := raw[headerLen:]
		plain, err := jar.aead.Open(nil, nonce, ciphertext, jar.aad)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrJarDecryptFailed, err)
		}
		payload = plain
	}
	var file jarFile
	if err := json.Unmarshal(payload, &file); err != nil {
		return nil, fmt.Errorf("parse post cookie file: %w", err)
	}
	jar.cookies = file.Cookies
	return jar, nil
}

// SetCookies は http.CookieJar の実装。cookie のキーは
// （名前、マッチするドメイン、host-only、パス）。有効期限切れの cookie は
// そのエントリを消す。変更はすべて永続化する。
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
// 保存済み cookie をすべて消す（ホストのマッチは Cookies と
// 同じ）。変更は永続化する。何か消したかどうかを返す。
// 呼び出し側は、以前に自分が仕込んだ cookie ― UPLIFT の sid など ― を、
// もう保証できなくなった時点で取り下げるために使う。古い値を
// 二度と提示しないため。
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
	// 末尾はゼロで埋める。バッキング配列に消した値が残らないようにするため。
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

// RemoveCookieAllHosts は全ホストから指定名（大文字小文字無視）の cookie を消す。
// 旧実装が jar へ永続化した UPLIFT sid を掃除するために使う。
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

// Cookies は http.CookieJar の実装。URL のホスト、パス、スキームに
// マッチして、まだ期限切れでない保存済み cookie を返す。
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

// cookiePathMatches は RFC 6265 §5.1.4 に準拠したパス境界マッチ。
// Path=/test が /testing に誤マッチしないよう境界 '/' を確認する。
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

// matchDomain は Set-Cookie が適用されるドメインを決める。
// 大文字小文字を小文字へ正規化し、IP リテラルへの Domain 属性や
// Public Suffix (.io / .net / .co.jp 等) への cookie 注入を拒否する。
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

// saveLocked は jar をアトミックに書く（一時ファイル＋リネーム）。
// 書き込み途中でクラッシュしてもセッションが途中で切れないようにするため。永続化は
// ベストエフォート。保存に失敗したらログに残して、投稿は
// メモリ上の jar で続ける。失敗時の姿は次回再起動でのセッション
// リセットであって、サーバーが壊れることではない。
func (j *Jar) saveLocked() {
	if j.path == "" || j.dead {
		return
	}
	raw, err := json.Marshal(jarFile{Cookies: j.cookies})
	if err != nil {
		log.Printf("post jar: cookie の marshal に失敗したわ: %v", err)
		return
	}
	if j.aead != nil {
		nonce := make([]byte, chacha20poly1305.NonceSizeX)
		if _, err := rand.Read(nonce); err != nil {
			log.Printf("post jar: nonce の生成に失敗したわ: %v", err)
			return
		}
		sealed := j.aead.Seal(nil, nonce, raw, j.aad)
		buf := make([]byte, 0, len(jarCryptoMagic)+1+len(nonce)+len(sealed))
		buf = append(buf, jarCryptoMagic...)
		buf = append(buf, jarCryptoVersion)
		buf = append(buf, nonce...)
		buf = append(buf, sealed...)
		raw = buf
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
