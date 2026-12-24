// Package safehttp は外部サーバー向け HTTP クライアントの共通 SSRF 防御や。
//
// 自宅 LAN 内運用サーバーからループバック・プライベート IP・リンクローカル・
// クラウドメタデータ等へ到達させへんよう、Dialer.Control フックで DNS 解決後の
// 実接続先 IP を検証するで。Proxy 環境変数も無効化して迂回経路を塞ぐんや。
package safehttp

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// ErrBlocked は SSRF 防御で接続・リダイレクトを拒否したときのエラーや。
var ErrBlocked = errors.New("safehttp: blocked destination")

// Options は NewClient の設定や。ゼロ値は安全な既定値になるで。
type Options struct {
	// Timeout は Client.Timeout や。0 のときは無制限（呼び出し側の ctx で制御）。
	Timeout time.Duration
	// DialTimeout は TCP 接続タイムアウトや（既定 5 秒）。
	DialTimeout time.Duration
	// TLSHandshakeTimeout は TLS ハンドシェイク上限や（既定 5 秒）。
	TLSHandshakeTimeout time.Duration
	// ResponseHeaderTimeout は応答ヘッダ待ち上限や（既定 10 秒）。
	ResponseHeaderTimeout time.Duration
	// MaxRedirects は許可するリダイレクト回数上限や（既定 5、負値ならリダイレクト禁止）。
	MaxRedirects int
	// RequireHTTPSRedirect はリダイレクト先を https に限定する設定や。
	// AllowPrivate が true のときだけ http のループバックを許すで。
	RequireHTTPSRedirect bool
	// RequireSameHostRedirect はリダイレクト先を初回リクエストと同一ホストに限定する設定や。
	// 認証情報を含む POST (UPLIFT ログイン等) が 307/308 で他ホストへ転送されるのを防ぐで。
	RequireSameHostRedirect bool
	// Transport が非 nil のときは新規生成せずその RoundTripper を再利用するで。
	Transport http.RoundTripper
	// Jar は任意の CookieJar や。
	Jar http.CookieJar
	// AllowPrivate は単体テストで httptest (127.0.0.1) へ繋ぐための
	// フックや。本番コードでは絶対に true にしたらあかんで。
	AllowPrivate bool
	// AllowPrivateFunc が非 nil のときは接続ごとに呼ばれるで
	// (thumb.Service.allowPrivate のような後から切り替えるテスト向けや)。
	AllowPrivateFunc func() bool
	// WrapBlocked が非 nil のときはブロックエラーをこのセンチネルで包むで。
	WrapBlocked error
}

type validatingRoundTripper struct {
	base        http.RoundTripper
	wrapBlocked error
}

func (t *validatingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, wrapBlocked(t.wrapBlocked, ValidateURL(nil))
	}
	if err := ValidateURL(req.URL); err != nil {
		return nil, wrapBlocked(t.wrapBlocked, err)
	}
	return t.base.RoundTrip(req)
}

// SameHostPort は 2 つの URL が同じホスト・実効ポート（http=80, https=443）を指すか判定するで。
func SameHostPort(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	ha, hb := a.Hostname(), b.Hostname()
	if ha == "" || hb == "" || !strings.EqualFold(ha, hb) {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

// NewClient は SSRF 防御付きの *http.Client を返すんや。
func NewClient(opts Options) *http.Client {
	transport := opts.Transport
	if transport == nil {
		transport = NewTransport(opts)
	}
	maxRedir := opts.MaxRedirects
	if maxRedir == 0 {
		maxRedir = 5
	}
	return &http.Client{
		Transport: &validatingRoundTripper{
			base:        transport,
			wrapBlocked: opts.WrapBlocked,
		},
		Timeout: opts.Timeout,
		Jar:     opts.Jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if maxRedir < 0 {
				return http.ErrUseLastResponse
			}
			if len(via) > maxRedir {
				return fmt.Errorf("safehttp: too many redirects")
			}
			if err := ValidateURL(req.URL); err != nil {
				return wrapBlocked(opts.WrapBlocked, err)
			}
			if opts.RequireSameHostRedirect && (len(via) == 0 || !SameHostPort(req.URL, via[0].URL)) {
				return wrapBlocked(opts.WrapBlocked, fmt.Errorf("%w: cross-host redirect %q", ErrBlocked, req.URL.Host))
			}
			if opts.RequireHTTPSRedirect && req.URL.Scheme != "https" {
				allowPriv := opts.AllowPrivate || (opts.AllowPrivateFunc != nil && opts.AllowPrivateFunc())
				if !allowPriv || !isLoopbackHost(req.URL.Hostname()) {
					return wrapBlocked(opts.WrapBlocked, fmt.Errorf("%w: non-https redirect %q", ErrBlocked, req.URL.Scheme))
				}
			}
			return nil
		},
	}
}

// NewTransport は SSRF 防御付きの *http.Transport を返すんや。
func NewTransport(opts Options) *http.Transport {
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 5 * time.Second
	}
	tlsTimeout := opts.TLSHandshakeTimeout
	if tlsTimeout <= 0 {
		tlsTimeout = 5 * time.Second
	}
	hdrTimeout := opts.ResponseHeaderTimeout
	if hdrTimeout <= 0 {
		hdrTimeout = 10 * time.Second
	}

	dialer := &net.Dialer{
		Timeout: dialTimeout,
		Control: func(network, address string, _ syscall.RawConn) error {
			if opts.AllowPrivate || (opts.AllowPrivateFunc != nil && opts.AllowPrivateFunc()) {
				return nil
			}
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return wrapBlocked(opts.WrapBlocked, fmt.Errorf("%w: %v", ErrBlocked, err))
			}
			ip := net.ParseIP(host)
			if ip == nil || !IsPublicIP(ip) {
				return wrapBlocked(opts.WrapBlocked, fmt.Errorf("%w: %s", ErrBlocked, host))
			}
			return nil
		},
	}

	return &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   tlsTimeout,
		ResponseHeaderTimeout: hdrTimeout,
		// プロキシ環境変数は使わへん: 接続先検証の迂回経路を塞ぐためや。
		Proxy: nil,
	}
}

func wrapBlocked(sentinel error, err error) error {
	if sentinel == nil {
		return err
	}
	return fmt.Errorf("%w: %w", sentinel, err)
}

// IsLoopbackHost はホストがループバック（localhost または 127.0.0.0/8 / ::1）かどうかを返すんや。
// このマシン上に留まるホストなら平文のやり取りが認証情報をネットワークへ漏らすことは
// あらへんのや（テストがローカルモックへ正当に向ける場所でもあるんやで）。
func IsLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackHost(host string) bool {
	return IsLoopbackHost(host)
}

// ValidateURL は外部取得先 URL の基本形を検証するんや:
// http/https のみ、ホスト必須、ユーザー情報は拒否や。
func ValidateURL(u *url.URL) error {
	if u == nil {
		return fmt.Errorf("%w: nil url", ErrBlocked)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: scheme %q", ErrBlocked, u.Scheme)
	}
	if u.Hostname() == "" {
		return fmt.Errorf("%w: empty host", ErrBlocked)
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo not allowed", ErrBlocked)
	}
	return nil
}

// blockedCIDRs は接続を拒否する IP 範囲や。
var blockedCIDRs = func() []*net.IPNet {
	cidrs := []string{
		"0.0.0.0/8",       // "this host" / ソフトウェア範囲
		"10.0.0.0/8",      // プライベート
		"100.64.0.0/10",   // CGNAT 共有アドレス空間
		"127.0.0.0/8",     // ループバック
		"169.254.0.0/16",  // リンクローカル
		"172.16.0.0/12",   // プライベート
		"192.0.0.0/24",    // IETF プロトコル割り当て
		"192.0.2.0/24",    // TEST-NET-1 (文書用)
		"192.31.196.0/24", // AS112-v4 (anycast DNS)
		"192.175.48.0/24", // AS112 直接委任
		"192.88.99.0/24",  // 6to4 リレー (廃止)
		"192.168.0.0/16",  // プライベート
		"198.18.0.0/15",   // ベンチマーク
		"198.51.100.0/24", // TEST-NET-2 (文書用)
		"203.0.113.0/24",  // TEST-NET-3 (文書用)
		"224.0.0.0/4",     // マルチキャスト
		"240.0.0.0/4",     // 予約済み (255.255.255.255 含む)
		"::/96",            // IPv4 互換 IPv6 (廃止)
		"::/128",           // 未指定
		"::1/128",          // ループバック
		"::ffff:0:0:0/96",  // IPv4 変換 IPv6 (RFC 2765)
		"64:ff9b::/96",     // NAT64 (埋め込み IPv4)
		"64:ff9b:1::/48",   // ローカル NAT64
		"100::/64",         // 破棄専用
		"2001::/32",        // Teredo (埋め込み IPv4)
		"2001:2::/48",      // ベンチマーク (RFC 5180)
		"2001:10::/28",     // ORCHID (廃止・RFC 4843)
		"2001:20::/28",     // ORCHIDv2
		"2001:db8::/32",   // 文書用
		"2002::/16",       // 6to4 (埋め込み IPv4)
		"3fff::/20",       // 文書用
		"fc00::/7",        // ユニークローカル
		"fe80::/10",       // リンクローカル
		"fec0::/10",       // サイトローカル
		"ff00::/8",        // マルチキャスト
	}
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, ipnet, err := net.ParseCIDR(cidr)
		if err != nil {
			panic("safehttp: bad blocked CIDR " + cidr)
		}
		nets = append(nets, ipnet)
	}
	return nets
}()

// IsPublicIP は接続してええ公開 IP かどうかを返すんや。
// IPv4-mapped IPv6 は IPv4 に落としてから見るで。
func IsPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	for _, blocked := range blockedCIDRs {
		if blocked.Contains(ip) {
			return false
		}
	}
	return true
}
