package post

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/romtenma/monasync/pkg/safehttp"
)

// Service は 5ch 板（post.go）と したらば板（jbbs.go）へ投稿するんやで。
// ゼロ値対応のコンストラクタは NewService や。テストは Client/Jar を直接注入してもええんやで。
type Service struct {
	Client    *http.Client // nil やったら Jar を使うデフォルトクライアントやで
	Jar       *Jar         // nil やったら新しいメモリ上 jar やで
	UserAgent string       // "" やったら DefaultUserAgent やで
	Timeout   time.Duration

	// uplift は、SetUplift でセットされたら、5ch 送信前に Cookie ヘッダへ注入する UPLIFT
	// メンバーシップセッションを提供するんやで。Nil（デフォルト）は従来の
	// 挙動や。メンバーシップセッションは一切添付せんのやで。
	uplift *Uplift

	// donguri は、SetDonguri でセットされたら、5ch 送信のたびに
	// Cookie ヘッダへ注入するどんぐり警備員●の acorn を提供する
	// んやで（WishList 12）。jar へは仕込まへんのや。jar の acorn は
	// サーバー自身の未登録警備員○の識別やから、●で上書きしたら
	// オプトアウト投稿まで●で出ていくし、○のレベルも消えてまう
	// んやで。Nil（デフォルト）は従来の挙動や。サーバー自身の
	// 未登録警備員○として投稿するんやで。
	donguri *Donguri

	// strictPublic はテストから本番相当の SSRF 遮断・5ch ドメイン限定を明示検証するためのフラグや。
	strictPublic bool

	mu      sync.Mutex
	pending map[string]*pendingPost
}

func (s *Service) allowLoopback() bool {
	return testAllowLoopback && !s.strictPublic
}

// isOfficial5chHost は UPLIFT sid やどんぐり acorn を送信してええ
// 5ch 公式ドメインかどうかを返すんや。open2ch.net や任意外部ホストへ
// 5ch の有料会員・警備員●資格を漏らさへんためのガードやで。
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

// NewService は cookie jar を cookiePath に永続化する投稿サービスを作るんやで。
func NewService(cookiePath string) (*Service, error) {
	jar, err := NewJar(cookiePath)
	if err != nil {
		return nil, err
	}
	// 旧バージョンが jar ファイルへ永続化した UPLIFT sid を起動時に掃除するで。
	jar.RemoveCookieAllHosts(upliftSIDCookieName)
	return &Service{Jar: jar, pending: make(map[string]*pendingPost)}, nil
}

// Invalidate はサービスを無効化するんや (ユーザー削除時や)。
func (s *Service) Invalidate() {
	if s.Jar != nil {
		s.Jar.Invalidate()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = make(map[string]*pendingPost)
}

// SetUplift は UPLIFT セッションプロバイダを取り付けるんやで（uplift.go を見てや）。
// 起動時に1回だけ、サービスが提供を始める前に呼ばれるんや。nil の
// プロバイダ（か、これを呼ばへんこと）は、メンバーシップなしで投稿をまさに
// 従来どおりに保つんやで。
func (s *Service) SetUplift(u *Uplift) {
	if u != nil {
		u.userAgent = s.userAgent()
	}
	s.uplift = u
}

// upliftSID はこの送信だけ Cookie ヘッダへ注入する UPLIFT sid を返すんや。
// リクエストがそれを運ぶやり方は 5ch 開発者通知が推奨する "sid" cookie 方式や。
// 共有の永続 jar を直接書き換えへんから、並行投稿でオプトアウト投稿に sid が
// 漏れたり、post_cookies_<user>.json へ sid が永続化されたりせえへんで。
// さらに 5ch 公式 HTTPS ホスト以外に sid を渡さへんし、したらば経路はこれを
// 決して呼ばへん。旧実装が jar へ仕込んだ sid も毎回ここで取り下げるんや。
//
// useUplift は送信自身の選択やで（WishList 08）。チェックを外した投稿は
// セッションなしで出ていくが、プロバイダのキャッシュ済みセッションは触らへん。
// セッション取得失敗時は障害分離のため黙って未登録投稿へ劣化させるで。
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

// UpliftEnabled は、UPLIFT プロバイダが取り付けられて、セッションを生成できるよう設定されとるかどうかを返すんやで。
// WebUI はこれを使って、投稿フォームが投稿ごとの UPLIFT
// チェックボックス「UPLIFT で書き込むで」を出すかどうかを決めるんや（WishList 08）。それ以外の場所では、無効なプロバイダは
// プロバイダが全く無いことと区別できんのやで。
func (s *Service) UpliftEnabled() bool {
	return s.uplift != nil && s.uplift.Enabled()
}

// SetDonguri はどんぐりセッションプロバイダを取り付けるんやで
// （donguri.go を見てや、WishList 12）。起動時に1回だけ、サービスが
// 提供を始める前に呼ばれるんや。nil のプロバイダ（か、これを
// 呼ばへんこと）は、警備員●ログインなしで投稿をまさに従来どおりに
// 保つんやで。
func (s *Service) SetDonguri(d *Donguri) {
	if d != nil {
		d.userAgent = s.userAgent()
	}
	s.donguri = d
}

// donguriAcorn は、この送信で Cookie ヘッダへ注入する警備員●の
// acorn を返すんやで（WishList 12）。jar へは仕込まへんのや。
// jar の acorn は bbs.cgi が発行した警備員○の識別（レベルそのもの）
// やから、●で上書きしたらオプトアウト投稿まで●で出ていくし、
// 再起動後も残り続けるし、○の識別も消えて毎回新規警備員○に
// なってまうんやで。注入は cookieInjectTransport がリクエスト
// ごとにやるんや。jar の○ acorn はその送信だけ上書き提示されて、
// jar 自体は無傷で残るんやで。
//
// useDonguri は送信自身の選択やで。読者がボックスのチェックを
// 外した投稿は false を渡すんや。この送信 ― これだけや ― は
// 警備員●の acorn なしで出ていくんやで（jar の素の警備員○や）。
// ログイン失敗・バックオフ中も同じや。古い●を送り続けることは
// あらへんのやで。プロバイダのキャッシュ済みセッションは
// 触られへんのや。次のオプトイン投稿がまた注入するんやで。
// これは 5ch 送信前にだけ走るんや。したらば経路はこれを決して
// 呼ばへんのやで。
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
// 一致するときだけ、それを取り下げるんやで。一致せんかったら
// jar の acorn は警備員○の識別やから触らへんのや。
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
// リクエスト単位で Cookie ヘッダへ注入する RoundTripper やで（WishList 12）。
// http.Client が jar から付けた cookie のうち sid / acorn だけを差し替えるため
// 二重送信にならへんし、共有 jar 自体は書き換えへんから並行投稿や
// オプトアウト投稿へ漏れへんし、警備員○の識別も無傷で残るんやで。
// 応答の Set-Cookie の sid / acorn も落として jar への上書き・永続化を防ぎ、
// 送信先スキーム・ホスト以外へも渡さへんで。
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
			// sid は共有永続 jar へ絶対に残さへんよう常に除外するで。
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
	client := s.httpClient()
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

// DonguriEnabled は、どんぐりプロバイダが取り付けられて、
// セッションを生成できるよう設定されとるかどうかを返すんやで。
// WebUI はこれを使って、投稿フォームが投稿ごとのどんぐり
// チェックボックス「どんぐりで書き込むで」を出すかどうかを
// 決めるんや（WishList 12）。それ以外の場所では、無効な
// プロバイダはプロバイダが全く無いことと区別できんのやで。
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
// 取り下げるんやで（WishList 12）。警備員●を注入しとらん送信で
// [broken_acorn] が返った場合だけ呼ばれるんや。枯れた方を残したら
// 次の投稿も同じエラーになるからな。次の投稿では bbs.cgi が
// 新しい警備員○を発行するんやで。警備員●が枯れた場合は jar は
// 無傷のままで、プロバイダ側の無効化だけで済むんや。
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
