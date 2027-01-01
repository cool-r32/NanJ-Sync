package post

import (
	"context"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/romtenma/monasync/pkg/safehttp"
)

// Service は 5ch 板（post.go）と したらば板（jbbs.go）へ投稿する。
// ゼロ値対応のコンストラクタは NewService である。テストは Client/Jar を直接注入してもよい。
type Service struct {
	Client    *http.Client // nil なら Jar を使うデフォルトクライアント
	Jar       *Jar         // nil なら新しいメモリ上 jar
	UserAgent string       // "" なら DefaultUserAgent
	Timeout   time.Duration

	// uplift は、SetUplift でセットされた場合に 5ch 送信前に Cookie ヘッダへ注入する UPLIFT
	// メンバーシップセッションを提供する。Nil（デフォルト）は従来の
	// 挙動で、メンバーシップセッションを一切添付しない。
	uplift *Uplift

	// donguri は、SetDonguri でセットされた場合に 5ch 送信のたびに
	// Cookie ヘッダへ注入するどんぐり警備員●の acorn を提供する
	// （WishList 12）。jar へは仕込まない。jar の acorn は
	// サーバー自身の未登録警備員○の識別であるため、●で上書きすると
	// オプトアウト投稿まで●で送信され、○のレベルも消えてしまう。
	// Nil（デフォルト）は従来の挙動で、サーバー自身の
	// 未登録警備員○として投稿する。
	donguri *Donguri

	// ephemeral は解禁された一般 DB ユーザー向けの一時中継モード。
	// 永続 cookie jar・環境変数資格情報を一切使わず、送信単位のメモリ jar のみで処理する。
	ephemeral bool

	// strictPublic はテストから本番相当の SSRF 遮断・5ch ドメイン限定を明示検証するためのフラグである。
	strictPublic bool

	mu      sync.Mutex
	pending map[string]*pendingPost
}

func (s *Service) allowLoopback() bool {
	return testAllowLoopback && !s.strictPublic
}

// isOfficial5chHost は UPLIFT sid やどんぐり acorn を送信してよい
// 5ch 公式ドメインかどうかを返す。open2ch.net や任意外部ホストへ
// 5ch の有料会員・警備員●資格を漏らさないためのガードである。
func isOfficial5chHost(host string) bool {
	h := strings.ToLower(host)
	return h == "5ch.io" || strings.HasSuffix(h, ".5ch.io") ||
		h == "5ch.net" || strings.HasSuffix(h, ".5ch.net") ||
		h == "bbspink.com" || strings.HasSuffix(h, ".bbspink.com")
}

func (s *Service) allows5chCredentials(target string) bool {
	u, err := url.Parse(target)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	host := u.Hostname()
	if s.allowLoopback() && safehttp.IsLoopbackHost(host) && (u.Scheme == "http" || u.Scheme == "https") {
		return true
	}
	return u.Scheme == "https" && isOfficial5chHost(host)
}

// NewService は cookie jar を cookiePath に永続化する投稿サービスを作成する。
func NewService(cookiePath string) (*Service, error) {
	return NewServiceWithCrypto(cookiePath, nil, "")
}

// NewServiceWithCrypto は暗号化設定付きの cookie jar で投稿サービスを作成する。
// key が nil のときは平文 JSON の従来動作になる。
func NewServiceWithCrypto(cookiePath string, key []byte, normalizedUsername string) (*Service, error) {
	jar, err := NewJarWithCrypto(cookiePath, key, normalizedUsername)
	if err != nil {
		return nil, err
	}
	// 旧バージョンが jar ファイルへ永続化した UPLIFT sid を起動時に掃除する。
	jar.RemoveCookieAllHosts(upliftSIDCookieName)
	return &Service{Jar: jar, pending: make(map[string]*pendingPost)}, nil
}

// NewEphemeralService は永続 cookie jar や環境変数資格情報を持たない
// メモリ専用の投稿サービスを作成する（一般 DB ユーザーのブラウザ資格情報中継用）。
func NewEphemeralService() *Service {
	return &Service{
		ephemeral: true,
		pending:   make(map[string]*pendingPost),
	}
}

func newEphemeralJar() http.CookieJar {
	jar, _ := cookiejar.New(nil)
	return jar
}

// ValidCookieTokenValue は静的 Cookie 値（sid / acorn）が RFC 6265 の
// cookie-octet の範囲に収まるかを検証する。空文字は false を返す。
func ValidCookieTokenValue(v string) bool {
	if v == "" {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c < 0x21 || c > 0x7e || c == '"' || c == ',' || c == ';' || c == '\\' {
			return false
		}
	}
	return true
}

// resolveEphemeralCredentials は送信単位で渡された UPLIFT / どんぐり資格情報を
// 一時プロバイダで解決する。平文メール・パスワードはこの関数終了と同時に破棄する。
// 失敗時は未登録投稿へ劣化させず、利用者に返すエラー文言を返す。
func (s *Service) resolveEphemeralCredentials(ctx context.Context, target string, opts PostOptions) (sid, acorn, errMsg string) {
	if !s.allows5chCredentials(target) {
		return "", "", ""
	}
	if opts.EphemeralUplift != nil && !opts.NoUplift {
		if opts.EphemeralUplift.SID != "" && !ValidCookieTokenValue(opts.EphemeralUplift.SID) {
			return "", "", "UPLIFT SID の形式が不正やで"
		}
		u := NewUplift(*opts.EphemeralUplift)
		if u == nil {
			return "", "", "UPLIFT の認証情報が足りてへんで"
		}
		u.userAgent = s.userAgent()
		if s.Client != nil {
			u.client = s.Client
		}
		var ok bool
		sid, ok = u.sessionWithLog(ctx, "post uplift: ログインに失敗したで（一時中継を中止）")
		if !ok || sid == "" || !ValidCookieTokenValue(sid) {
			return "", "", "UPLIFT にログインできへんかったで。このまま未登録で書くならチェックを外してな"
		}
	}
	if opts.EphemeralDonguri != nil && !opts.NoDonguri {
		if opts.EphemeralDonguri.Acorn != "" && !ValidCookieTokenValue(opts.EphemeralDonguri.Acorn) {
			return "", "", "どんぐり acorn の形式が不正やで"
		}
		d := NewDonguri(*opts.EphemeralDonguri)
		if d == nil {
			return "", "", "どんぐりの認証情報が足りてへんで"
		}
		d.userAgent = s.userAgent()
		if s.Client != nil {
			d.client = s.Client
		}
		var ok bool
		acorn, ok = d.sessionWithLog(ctx, "post donguri: ログインに失敗したで（一時中継を中止）")
		if !ok || acorn == "" || !ValidCookieTokenValue(acorn) {
			return "", "", "どんぐりにログインできへんかったで。このまま未登録で書くならチェックを外してな"
		}
	}
	return sid, acorn, ""
}

// Invalidate はサービスを無効化する (ユーザー削除・書き込み停止時)。
func (s *Service) Invalidate() {
	if s.Jar != nil {
		s.Jar.Invalidate()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = make(map[string]*pendingPost)
}

// SetUplift は UPLIFT セッションプロバイダを取り付ける（uplift.go を参照）。
// 起動時に 1 回だけ、サービスが提供を始める前に呼ばれる。nil の
// プロバイダ（またはこれを呼ばないこと）は、メンバーシップなしで投稿を
// 従来どおりに保つ。
func (s *Service) SetUplift(u *Uplift) {
	if u != nil {
		u.userAgent = s.userAgent()
	}
	s.uplift = u
}

// upliftSID はこの送信だけ Cookie ヘッダへ注入する UPLIFT sid を返す。
// リクエストがそれを運ぶ方法は 5ch 開発者通知が推奨する "sid" cookie 方式である。
// 共有の永続 jar を直接書き換えないため、並行投稿でオプトアウト投稿に sid が
// 漏れたり、post_cookies_<user>.json へ sid が永続化されたりしない。
// さらに 5ch 公式 HTTPS ホスト以外に sid を渡さず、したらば経路はこれを
// 決して呼ばない。旧実装が jar へ仕込んだ sid も毎回ここで取り下げる。
//
// useUplift は送信自身の選択である（WishList 08）。チェックを外した投稿は
// セッションなしで送信されるが、プロバイダのキャッシュ済みセッションには触れない。
// セッション取得失敗時は障害分離のため黙って未登録投稿へ劣化させる。
func (s *Service) upliftSID(ctx context.Context, target string, useUplift bool) string {
	if s.Jar != nil {
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			s.Jar.RemoveCookie(u, upliftSIDCookieName)
		}
	}
	if !useUplift || s.uplift == nil || !s.uplift.Enabled() {
		return ""
	}
	if !s.allows5chCredentials(target) {
		return ""
	}
	sid, ok := s.uplift.session(ctx)
	if !ok {
		return ""
	}
	return sid
}

// UpliftEnabled は、UPLIFT プロバイダが取り付けられ、セッションを生成できるよう設定されているかどうかを返す。
// WebUI はこれを使って、投稿フォームに投稿ごとの UPLIFT
// チェックボックス「UPLIFT で書き込むで」を出すかどうかを決める（WishList 08）。それ以外の場所では、無効なプロバイダは
// プロバイダが全くないことと区別できない。
func (s *Service) UpliftEnabled() bool {
	return s.uplift != nil && s.uplift.Enabled()
}

// SetDonguri はどんぐりセッションプロバイダを取り付ける
// （donguri.go を参照、WishList 12）。起動時に 1 回だけ、サービスが
// 提供を始める前に呼ばれる。nil のプロバイダ（またはこれを
// 呼ばないこと）は、警備員●ログインなしで投稿を従来どおりに
// 保つ。
func (s *Service) SetDonguri(d *Donguri) {
	if d != nil {
		d.userAgent = s.userAgent()
	}
	s.donguri = d
}

// donguriAcorn は、この送信で Cookie ヘッダへ注入する警備員●の
// acorn を返す（WishList 12）。jar へは仕込まない。
// jar の acorn は bbs.cgi が発行した警備員○の識別（レベルそのもの）
// であるため、●で上書きするとオプトアウト投稿まで●で送信され、
// 再起動後も残り続けるうえ、○の識別も消えて毎回新規警備員○に
// なってしまう。注入は cookieInjectTransport がリクエスト
// ごとに行う。jar の○ acorn はその送信だけ上書き提示され、
// jar 自体は無傷で残る。
//
// useDonguri は送信自身の選択である。読者がボックスのチェックを
// 外した投稿は false を渡す。この送信 ― これだけ ― は
// 警備員●の acorn なしで送信される（jar の素の警備員○を使う）。
// ログイン失敗・バックオフ中も同様であり、古い●を送り続けることは
// ない。プロバイダのキャッシュ済みセッションには
// 触れない。次のオプトイン投稿が再び注入する。
// これは 5ch 送信前にだけ走り、したらば経路はこれを決して
// 呼ばない。
func (s *Service) donguriAcorn(ctx context.Context, target string, useDonguri bool) string {
	if s.donguri == nil || !s.donguri.Enabled() {
		return ""
	}
	s.scrubLegacyPlantedAcorn(target, s.donguri.knownAcorn())
	if !useDonguri || !s.allows5chCredentials(target) {
		return ""
	}
	acorn, ok := s.donguri.session(ctx)
	if !ok || acorn == "" {
		return ""
	}
	s.scrubLegacyPlantedAcorn(target, acorn)
	return acorn
}

// scrubLegacyPlantedAcorn は、jar の acorn が既知の警備員●の値と
// 一致するときだけそれを取り下げる。一致しない場合、
// jar の acorn は警備員○の識別であるため触らない。
func (s *Service) scrubLegacyPlantedAcorn(target, known string) {
	if s.Jar == nil || known == "" {
		return
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return
	}
	for _, cookie := range s.Jar.Cookies(u) {
		if cookie.Name == donguriCookieName && cookie.Value == known {
			s.Jar.RemoveCookie(u, donguriCookieName)
			return
		}
	}
}

// cookieInjectTransport は 1 回の送信だけ UPLIFT sid とどんぐり● acorn を
// リクエスト単位で Cookie ヘッダへ注入する RoundTripper である（WishList 12）。
// http.Client が jar から付けた cookie のうち sid / acorn だけを差し替えるため
// 二重送信にならず、共有 jar 自体は書き換えないため並行投稿や
// オプトアウト投稿へ漏れず、警備員○の識別も無傷で残る。
// 応答の Set-Cookie の sid / acorn も落として jar への上書き・永続化を防ぎ、
// 送信先スキーム・ホスト以外へも渡さない。
type cookieInjectTransport struct {
	base   http.RoundTripper
	scheme string
	host   string
	sid    string
	acorn  string
}

func (t *cookieInjectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil ||
		!strings.EqualFold(req.URL.Scheme, t.scheme) ||
		!strings.EqualFold(req.URL.Host, t.host) {
		return t.base.RoundTrip(req)
	}
	clone := req.Clone(req.Context())
	parts := make([]string, 0, 4)
	for _, header := range clone.Header.Values("Cookie") {
		for _, part := range strings.Split(header, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			name, _, _ := strings.Cut(part, "=")
			trimmedName := strings.TrimSpace(name)
			if strings.EqualFold(trimmedName, upliftSIDCookieName) {
				continue
			}
			if t.acorn != "" && strings.EqualFold(trimmedName, donguriCookieName) {
				continue
			}
			parts = append(parts, part)
		}
	}
	if t.sid != "" {
		parts = append(parts, upliftSIDCookieName+"="+t.sid)
	}
	if t.acorn != "" {
		parts = append(parts, donguriCookieName+"="+t.acorn)
	}
	if len(parts) > 0 {
		clone.Header.Set("Cookie", strings.Join(parts, "; "))
	} else {
		clone.Header.Del("Cookie")
	}
	resp, err := t.base.RoundTrip(clone)
	if err != nil || resp == nil {
		return resp, err
	}
	if setCookies := resp.Header.Values("Set-Cookie"); len(setCookies) > 0 {
		kept := make([]string, 0, len(setCookies))
		for _, setCookie := range setCookies {
			name, _, _ := strings.Cut(setCookie, "=")
			trimmedName := strings.TrimSpace(name)
			// sid は共有永続 jar へ絶対に残らないよう常に除外する。
			if strings.EqualFold(trimmedName, upliftSIDCookieName) {
				continue
			}
			if t.acorn != "" && strings.EqualFold(trimmedName, donguriCookieName) {
				continue
			}
			kept = append(kept, setCookie)
		}
		if len(kept) == 0 {
			resp.Header.Del("Set-Cookie")
		} else {
			resp.Header["Set-Cookie"] = kept
		}
	}
	return resp, nil
}

func (s *Service) httpClientFor(target, sid, acorn string) *http.Client {
	return s.httpClientForJar(nil, target, sid, acorn)
}

func (s *Service) httpClientForJar(jar http.CookieJar, target, sid, acorn string) *http.Client {
	var client *http.Client
	if s.Client != nil {
		cloned := *s.Client
		if jar != nil {
			cloned.Jar = jar
		}
		client = &cloned
	} else {
		effectiveJar := s.jar()
		if jar != nil {
			effectiveJar = jar
		}
		transport := getSharedPostTransport()
		if s.strictPublic {
			transport = getStrictPostTransport()
		}
		client = safehttp.NewClient(safehttp.Options{
			Transport:        transport,
			Jar:              effectiveJar,
			MaxRedirects:     -1,
			AllowPrivateFunc: func() bool { return s.allowLoopback() },
		})
	}
	if sid == "" && acorn == "" {
		return client
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return client
	}
	clone := *client
	base := clone.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	clone.Transport = &cookieInjectTransport{
		base:   base,
		scheme: u.Scheme,
		host:   u.Host,
		sid:    sid,
		acorn:  acorn,
	}
	return &clone
}

// DonguriEnabled は、どんぐりプロバイダが取り付けられ、
// セッションを生成できるよう設定されているかどうかを返す。
// WebUI はこれを使って、投稿フォームに投稿ごとのどんぐり
// チェックボックス「どんぐりで書き込むで」を出すかどうかを
// 決める（WishList 12）。それ以外の場所では、無効な
// プロバイダはプロバイダが全くないことと区別できない。
func (s *Service) DonguriEnabled() bool {
	return s.donguri != nil && s.donguri.Enabled()
}

var (
	sharedPostTransportOnce sync.Once
	sharedPostTransport     *http.Transport
	strictPostTransportOnce sync.Once
	strictPostTransport     *http.Transport
)

func getSharedPostTransport() *http.Transport {
	sharedPostTransportOnce.Do(func() {
		sharedPostTransport = safehttp.NewTransport(safehttp.Options{
			AllowPrivateFunc: func() bool { return testAllowLoopback },
		})
	})
	return sharedPostTransport
}

func getStrictPostTransport() *http.Transport {
	strictPostTransportOnce.Do(func() {
		strictPostTransport = safehttp.NewTransport(safehttp.Options{})
	})
	return strictPostTransport
}

func (s *Service) httpClient() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	transport := getSharedPostTransport()
	if s.strictPublic {
		transport = getStrictPostTransport()
	}
	return safehttp.NewClient(safehttp.Options{
		Transport:        transport,
		Jar:              s.jar(),
		MaxRedirects:     -1,
		AllowPrivateFunc: func() bool { return s.allowLoopback() },
	})
}

func (s *Service) jar() http.CookieJar {
	if s.Jar != nil {
		return s.Jar
	}
	return nil
}

func (s *Service) userAgent() string {
	if s.UserAgent != "" {
		return s.UserAgent
	}
	return DefaultUserAgent
}

func (s *Service) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return DefaultTimeout
}

// scrubBrokenAcorn は、枯れた警備員○の acorn を jar から
// 取り下げる（WishList 12）。警備員●を注入していない送信で
// [broken_acorn] が返った場合だけ呼ばれる。枯れた方を残すと
// 次の投稿も同じエラーになるためである。次の投稿では bbs.cgi が
// 新しい警備員○を発行する。警備員●が枯れた場合は jar は
// 無傷のままで、プロバイダ側の無効化だけで済む。
func (s *Service) scrubBrokenAcorn(target string) {
	if s.Jar == nil {
		return
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return
	}
	if s.Jar.RemoveCookie(u, donguriCookieName) {
		log.Printf("post: どんぐりが枯れとったわ。acorn cookie は捨てたで")
	}
}
