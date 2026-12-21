// Package post は Sync2ch-WebUI の 5ch 投稿
// （書き込み）を独自モジュールとして実装しとるんやで。読み取り経路（pkg/dat）や
// 同期からはわざわざ独立させとるんや。5ch が投稿フローを変えて
// このモジュールが壊れても、止まるのは投稿だけやで。
//
// 設計は、ユーザーが適応させた posting-research.md の条件に従っとるんやで。
//
//   - どんぐりの認証情報は、デフォルトでは使わへんし保存もせんのや。
//     サーバーは自分自身の未登録の警備員として投稿するんや。識別は
//     永続的な cookie jar（jar.go を見てや）とサーバーの自宅 IP で
//     やるんやで。板が投稿を拒否したら（レベル、ホスト規制、その他や）、
//     その拒否はそのまま表示するんや。回避しようとするもんは何も
//     あらへんのやで。オプトイン例外は2つや。UPLIFT（5ch の有料
//     メンバーシップ、uplift.go を見てや）と、どんぐりの警備員●
//     ログイン（donguri.go を見てや、WishList 12）や。運営者が
//     環境変数経由で渡す認証情報は ― 設定ストア経由では絶対
//     あらへん ― メモリ上にだけ保持して、セッションを取得するため
//     だけに使うんや。どっちが失敗しても、黙って上の未登録投稿へ
//     劣化するんやで。レベル稼ぎの自動投稿は絶対に入れへんのや。
//   - bbs.cgi が確認ページで答えたら、そのページの
//     内容は無修正で読者へ中継するんや。送信するのは読者自身のボタン押下だけやで（Confirm を見てや）。何も
//     確認を自動送信せんのやで。
//   - 確認ページへの唯一の機械的な変更は
//     フォームの送信経路や。cookie はサーバー側にあるから、
//     フォームは WebUI の中継エンドポイントへ向け直して、その
//     フィールドはサーバー側で運ぶんや。表示内容（投稿
//     プレビュー、注意事項）とフィールド値は、配信されたとおりそのままやで。
package post

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/safehttp"
)

// testAllowLoopback は pkg/post の単体テスト (httptest.NewServer) でのみ
// *_test.go から true にするフックや。本番バイナリでは常に false やで。
var testAllowLoopback bool

const maxPendingConfirmations = 32

// DefaultUserAgent は Monazilla の慣習に従っとるんやで。読み取り経路の UA と揃えて、
// 投稿と読み取りが1つのクライアントとして見えるようにしとるんや。
const DefaultUserAgent = "Monazilla/1.00 (NanJSync/1.0)"

// DefaultTimeout は bbs.cgi 往復1回を制限するんやで。HTTP サーバーの
// WriteTimeout は 15s やから、投稿はその十分内側で終わらなあかんのや。
const DefaultTimeout = 10 * time.Second

// confirmTTL は、中継した確認ページが送信可能なままでおれる時間やで。
// bbs.cgi 自身のセッションウィンドウは文書化されとらんのや。15分は
// 人間がボタンを押すには十分余裕があって、古いトークンが溜まらん程度に短いんやで。
const confirmTTL = 15 * time.Minute

// maxResponseSize は bbs.cgi レスポンスの上限やで。確認ページと結果
// ページは数 KB やから、これは十分な余裕を残しとるんや。
const maxResponseSize = 1 << 20

// Kind は投稿か確認の結果カテゴリやで。
type Kind int

const (
	KindSuccess Kind = iota
	KindConfirmation
	KindError
)

// Confirmation は中継された bbs.cgi 確認ページやで。BodyHTML は
// ページのボディ内容（UTF-8）で、フォームコントロールと全ての
// アクティブコンテンツを取り除いたもんや。WebUI はそれを Token を送信する自前のフォームで包むんやで。
// 元のフィールド値はサーバーから決して出ていかへんのや。
type Confirmation struct {
	Token       string
	BodyHTML    string
	SubmitLabel string
}

// Result は Post か Confirm の結果やで。
type Result struct {
	Kind         Kind
	ThreadURL    string
	Message      string // 結果の短い人間可読な要約やで
	Detail       string // 抽出できる場合の 5ch 自身の言葉（エラー理由）やで
	PostedBody   string // 送った本文そのものやで。書き込み履歴の抜粋 (WishList 18) の元になるんや
	Subject      string // 新規スレ立てのときのスレタイや (WishList 16)。確認経由の成功で書き込み履歴のタイトルにするんや
	Confirmation *Confirmation
}

// postedBody は送信フィールドから MESSAGE 欄の本文を抜くやつや。
// 書き込み履歴の抜粋 (WishList 18) の元になるで。欄が無かったら
// 空文字や
func postedBody(fields []formField) string {
	for _, field := range fields {
		if field.Name == "MESSAGE" {
			return field.Value
		}
	}
	return ""
}

// formField は順序付きフォームの名前/値ペア1つやで。順序が大事なんや。
// bbs.cgi はフィールド順序を気にすると報告されとるし、
// 確認フォームのフィールドは配信された順序で再生されるんやで。
type formField struct {
	Name  string
	Value string
}

// pendingPost は読者のボタン押下を待っとる確認やで。フォームの action とフィールドは bbs.cgi が配信した
// とおりそのままや。単回使用トークンの後ろでサーバー側に保持しとるんや。jbbs は
// したらば確認をマークするんや。その再送信は bbs.cgi（Shift_JIS）やなくて write.cgi 経路（EUC-JP）を通るんやで。
// noUplift は最初の送信の投稿ごとの UPLIFT
// 選択を運ぶんや（WishList 08）。noDonguri は同じくどんぐりの
// 選択や（WishList 12）。再送信は同じ投稿やから、
// 同じ選択で送るんやで。
type pendingPost struct {
	threadURL string
	action    string
	fields    []formField
	jbbs      bool
	noUplift  bool
	noDonguri bool
	// newThread は新規スレ立ての確認や (WishList 16): 再送信の
	// 成功時は新しいスレの URL を応答から抜くんや。subject は
	// そのとき subject.txt で探すときのタイトルや。
	newThread bool
	subject   string
	expires   time.Time
}

// Service は 5ch 板（post.go）と したらば板
// （jbbs.go）へ投稿するんやで。ゼロ値対応のコンストラクタは NewService や。
// テストは Client/Jar を直接注入してもええんやで。
type Service struct {
	Client    *http.Client // nil やったら Jar を使うデフォルトクライアントやで
	Jar       *Jar         // nil やったら新しいメモリ上 jar やで
	UserAgent string       // "" やったら DefaultUserAgent やで
	Timeout   time.Duration

	// uplift は、SetUplift でセットされたら、5ch 送信前に jar へ仕込む UPLIFT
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

	// strictPublic はテストから本番相当の SSRF 遮断・5ch ドメイン限定を
	// 明示検証するためのフラグや。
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
	if s.allowLoopback() && isLoopbackHost(host) && (u.Scheme == "http" || u.Scheme == "https") {
		return true
	}
	return u.Scheme == "https" && isOfficial5chHost(host)
}

// NewService は、cookie jar を cookiePath に永続化する投稿サービスを作るんやで
// （NewJar を見てや）。cookiePath が空やったら cookie はメモリ上にだけ保持するんや。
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
// jar を止めて (Jar.Invalidate を見てや)、確認待ちの投稿も
// 捨てるで。削除前に始まった投稿が参照を持ち続けとっても、
// 消した jar を復活させたり確認を完了させたりできへんのや。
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

// prepareUplift は現在の UPLIFT セッション ID を、送信先向けの host-only cookie として
// jar へ仕込むんやで。リクエストがそれを運ぶやり方は、5ch の開発者通知が推奨するやり方や
// （"sid" cookie や）。これは 5ch 送信前にだけ走るんや。したらば経路は
// これを決して呼ばへんし、jar はホストをキーに cookie を管理しとるから、
// セッションが別のネットワークへ漏れることはあらへんのやで。セッション取得の
// 失敗は設計上黙っとるんや。投稿は
// その場合、従来どおり未登録で出ていくんやで。
//
// useUplift は送信自身の選択やで（WishList 08）。読者が
// ボックスのチェックを外した投稿は false を渡すんや。この
// 送信 ― これだけや ― はセッションなしで出ていくんやで。
// プロバイダのキャッシュ済みセッションはそれで触られへんのや。次の
// オプトインした投稿がまたそれを仕込むんやで。
//
// jar は永続的やから、仕込むのは契約の半分だけやで。今まさに保証できるセッションが無い場合 ―
// プロバイダがオフや、ログインが失敗したかバックオフ中や、キャッシュした
// SID が今拒否されたばっかりや ― 以前に仕込んだ sid は全部
// また取り下げるんや。せんかったら、拒否されたか残っとった SID が無期限に提示され続けてまうんや
// （運営者が認証情報を削除した後でさえな）。投稿はもう、
// 障害分離の設計が約束する素の未登録投稿やなくなってまうんやで。投稿ごとの
// オプトアウトも同じ取り下げに行き着くんや。以前の投稿が仕込んだ sid が、
// セッションなしで行くよう頼んだ送信に乗ったらあかんのやで。
// upliftSID はこの送信だけ Cookie ヘッダへ注入する UPLIFT sid を返すんや。
// 共有の永続 jar を直接書き換えへんから、並行投稿でオプトアウト投稿に sid が
// 漏れたり、post_cookies_<user>.json へ sid が永続化されたりせえへんで。
// さらに 5ch 公式 HTTPS ホスト以外に sid を渡さへん。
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
// なってまうんやで。注入は acornInjectTransport がリクエスト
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

// acornInjectTransport は、1回の送信だけ警備員●の acorn を
// Cookie ヘッダへ注入する RoundTripper やで（WishList 12）。
// http.Client が jar から付けた cookie のうち acorn だけを
// ●の値に差し替えるんや。二重送信（acorn が2つ付く）には
// ならへんし、jar 自体は書き換えへんから警備員○の識別は
// 無傷で残るんやで。応答の Set-Cookie の acorn も落とすんや。
// ●提示への応答で acorn が返ってきても、それが jar の○を
// 上書きして次のオプトアウト投稿を●に化けさせたらあかんからな。
// 注入するのは送信先ホスト宛てのリクエストだけや。リダイレクト先
// 等の別ホストへ●を漏らしたらあかんのやで。
// cookieInjectTransport は 1 回の送信だけ UPLIFT sid とどんぐり● acorn を
// リクエスト単位で Cookie ヘッダへ注入する RoundTripper や。
// 共有 jar を書き換えへんから並行投稿やオプトアウト投稿へ漏れへんし、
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

// SupportedThreadURL は、スレッド URL がこのモジュールで投稿できる形式かどうかを返すんやで。
// スレッドキーが unix タイムスタンプ数値（9桁以上）の read.cgi URL や。このチェックが大事なんは、
// ParseThreadURL がずれた形も受け付けるからや。したらばの
// /read.cgi/<category>/<board>/<key>/ は、例えば短い
// 板 ID をキースロットに入れるんや。そういうやつは、導出される bbs.cgi ターゲットと
// bbs/key フィールドが黙って間違ってまうんやで。タイムスタンプキーで同じ bbs.cgi プロトコルを話す板（5ch とその
// ミラー、open2ch 式の板）は通るんやで。
func SupportedThreadURL(threadURL string) bool {
	// したらばはここからは決して投稿できんのや。板 ID がどう見えてもやで。下の数字チェックが
	// たまたま今日の短い板 ID を拒否しとるけど、除外は
	// ネットワークの性質であって、ID の長さの性質やあらへんのやで。
	if dat.IsShitarabaURL(threadURL) {
		return false
	}
	loc, ok := dat.ParseThreadURL(threadURL)
	if !ok || len(loc.Key) < 9 {
		return false
	}
	for _, r := range loc.Key {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// PostOptions は投稿フォームが提示する投稿ごとの選択を運ぶんやで。
// ゼロ値は従来の挙動そのものや。このモジュールが今まで送った全投稿はこれらの
// オプションで出ていったんやで。
type PostOptions struct {
	// NoUplift はこの1投稿を ― bbs.cgi が
	// 確認ページで答えたら、その再送信も ―
	// UPLIFT メンバーシップセッションなしで送信するんや。プロバイダが設定されとってもやで
	// （WishList 08：投稿フォームのチェックが外れた「UPLIFT で書き込むで」ボックスや）。影響を受けるのはこの投稿だけやで。
	// プロバイダのキャッシュ済みセッションはそのまま残して、
	// 次にオプトアウトせん投稿がまたそれを提示するんやで。したらば投稿はこのオプションを無視するんや。
	// メンバーシップセッションは元々そっちには適用されとらんからやで。
	NoUplift bool
	// NoDonguri はこの1投稿を ― bbs.cgi が確認ページで答えたら、
	// その再送信も ― どんぐり警備員●の acorn なしで送信するんや。
	// プロバイダが設定されとってもやで（WishList 12：投稿フォームの
	// チェックが外れた「どんぐりで書き込むで」ボックスや）。影響を
	// 受けるのはこの投稿だけやで。プロバイダのキャッシュ済み
	// セッションはそのまま残して、次にオプトアウトせん投稿がまた
	// それを提示するんやで。したらば投稿はこのオプションを
	// 無視するんや。どんぐりは元々そっちには適用されとらんからやで。
	NoDonguri bool
}

// Post は threadURL のスレッドへ返信を1つ送信するんやで。結果は
// KindSuccess、KindConfirmation（中継して、そのトークンで Confirm を呼んでや）、
// か、5ch の理由付きの KindError や。nil やないエラーは
// リクエスト自身が失敗したってことや（ネットワーク、パースできんスレッド
// URL や）。分類が可能になる前やで。
func (s *Service) Post(ctx context.Context, threadURL, name, mail, message string) (*Result, error) {
	return s.PostWithOptions(ctx, threadURL, name, mail, message, PostOptions{})
}

// PostWithOptions は投稿ごとのオプション付きの Post やで（
// PostOptions を見てや）。
func (s *Service) PostWithOptions(ctx context.Context, threadURL, name, mail, message string, opts PostOptions) (*Result, error) {
	// したらば URL は最初にディスパッチするんや。その形は別物やからな
	// （dat.ParseShitarabaURL がホストを固定するんや）。数字の
	// 板 ID がそうせんかったら 5ch 形式チェックを通ってまうかもしれんし、
	// ずれたパスから導出された間違った bbs.cgi へ投稿されてまうからやで。
	if loc, ok := dat.ParseShitarabaURL(threadURL); ok {
		return s.postJBBS(ctx, threadURL, loc, name, mail, message)
	}
	if !SupportedThreadURL(threadURL) {
		return nil, fmt.Errorf("thread URL %q is not a board form this module can post to", threadURL)
	}
	loc, ok := dat.ParseThreadURL(threadURL)
	if !ok {
		return nil, fmt.Errorf("cannot derive board from thread URL %q", threadURL)
	}
	bbsURL, ok := dat.BBSCGIURL(threadURL)
	if !ok {
		return nil, fmt.Errorf("cannot derive bbs.cgi URL from %q", threadURL)
	}
	// フィールド順序は長年続く bbs.cgi フォームに従うんやで
	// （submit、key、FROM、mail、MESSAGE、bbs、time や）。フィールド順序は
	// bbs.cgi のプロキシチェックに影響すると報告されとるんや。
	fields := []formField{
		{Name: "submit", Value: "書き込む"},
		{Name: "key", Value: loc.Key},
		{Name: "FROM", Value: name},
		{Name: "mail", Value: mail},
		{Name: "MESSAGE", Value: message},
		{Name: "bbs", Value: loc.Board},
		{Name: "time", Value: strconv.FormatInt(time.Now().Unix(), 10)},
	}
	return s.submit(ctx, threadURL, bbsURL, threadURL, fields, opts.NoUplift, opts.NoDonguri)
}

// Confirm は、以前に中継した確認を、読者がボタンを押したときに、
// bbs.cgi が配信したとおりのフィールドでそのまま送信するんやで。
// トークンは単回使用や。答えは投稿の答えと同じやり方で分類するんやで（それ自体が別の確認になることもあるんや）。
func (s *Service) Confirm(ctx context.Context, token string) (*Result, error) {
	return s.confirm(ctx, token, nil)
}

// ConfirmPost は通常返信の確認トークンだけを受理するんや。
func (s *Service) ConfirmPost(ctx context.Context, token string) (*Result, error) {
	wantNew := false
	return s.confirm(ctx, token, &wantNew)
}

// ConfirmNewThread は新規スレ立ての確認トークンだけを受理するんや。
func (s *Service) ConfirmNewThread(ctx context.Context, token string) (*Result, error) {
	wantNew := true
	return s.confirm(ctx, token, &wantNew)
}

func (s *Service) confirm(ctx context.Context, token string, expectNewThread *bool) (*Result, error) {
	pending := s.takePending(token, expectNewThread)
	if pending == nil {
		return &Result{
			Kind:    KindError,
			Message: "確認画面の期限が切れとるか、もう送ってもうたやつや。すまんけど、もう一回書き直してや",
		}, nil
	}
	if pending.jbbs {
		return s.submitJBBS(ctx, pending.threadURL, pending.action, pending.action, pending.fields)
	}
	// 新規スレ立ての確認 (WishList 16): 再送信も新規スレとして
	// 分類して、成功時は新しいスレの URL を抜くんや。抜けへん
	// かったら subject.txt で探すんや。
	var nt *newThreadInfo
	if pending.newThread {
		if loc, ok := dat.ParseBoardURL(pending.threadURL); ok {
			nt = &newThreadInfo{boardURL: pending.threadURL, board: loc.Board, subject: pending.subject}
		}
	}
	result, err := s.doSubmit(ctx, pending.threadURL, pending.action, pending.action, pending.fields, pending.noUplift, pending.noDonguri, nt)
	if err != nil {
		return nil, err
	}
	if nt != nil {
		result = s.resolveNewThreadResult(ctx, nt, result)
	}
	return result, nil
}

// resolveNewThreadResult は、新規スレ立ての成功結果で新しいスレの
// URL がまだ板 URL のままやったら、subject.txt でタイトル一致の
// 最新スレを探して埋めるやつや (WishList 16)。見つからへんかったら
// 立てたはずやのに場所が分からん旨のエラーにするんや — 黙って
// 重複投稿するより、板の一覧で確認してもらう方がええからな。
func (s *Service) resolveNewThreadResult(ctx context.Context, nt *newThreadInfo, result *Result) *Result {
	if result.Kind != KindSuccess || result.ThreadURL != nt.boardURL {
		return result
	}
	if resolved, err := s.resolveNewThreadSubject(ctx, nt); err == nil {
		result.ThreadURL = resolved
		result.Subject = nt.subject
		return result
	} else {
		return &Result{Kind: KindError, ThreadURL: nt.boardURL, Message: "スレは立てたはずやのに、新しいスレの場所が分からへんかったわ。板の一覧でタイトルを確認してや", Detail: err.Error()}
	}
}

// submit は bbs.cgi への POST を1回やって、レスポンスを分類するんやで。
// noUplift は投稿の投稿ごとの UPLIFT 選択や（WishList 08）。
// noDonguri は同じくどんぐりの選択や（WishList 12）。この送信が
// 生む確認へも運ばれて、再送信が同じ選択で送られるようにするんやで。
// 返信が既定の経路や (nt は nil); 新規スレ立て (WishList 16) は
// doSubmit を直接呼んで nt を渡すんや。
func (s *Service) submit(ctx context.Context, threadURL, target, referer string, fields []formField, noUplift, noDonguri bool) (*Result, error) {
	return s.doSubmit(ctx, threadURL, target, referer, fields, noUplift, noDonguri, nil)
}

// doSubmit は submit の本体や。nt が nil やないときは新規スレ立て
// の送信で、classify が新しいスレの URL を応答から抜くんや。
func (s *Service) doSubmit(ctx context.Context, threadURL, target, referer string, fields []formField, noUplift, noDonguri bool, nt *newThreadInfo) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()

	sid := s.upliftSID(ctx, target, !noUplift)
	donguriAcorn := s.donguriAcorn(ctx, target, !noDonguri)

	body, err := encodeForm(fields)
	if err != nil {
		return nil, fmt.Errorf("encode post form: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build post request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", s.userAgent())
	req.Header.Set("Referer", referer)

	resp, err := s.httpClientFor(target, sid, donguriAcorn).Do(req)
	if err != nil {
		return nil, fmt.Errorf("post to bbs.cgi: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return nil, fmt.Errorf("read bbs.cgi response: %w", err)
	}
	if len(raw) > maxResponseSize {
		return nil, fmt.Errorf("bbs.cgi response exceeds %d bytes", maxResponseSize)
	}
	page := dat.DecodeSJIS(raw)
	staleTicket := s.scrubRejectedTicket(target, resp)
	result := s.classify(threadURL, target, resp, page, noUplift, noDonguri, nt)
	// 書き込み履歴 (WishList 18) の抜粋用や: 送った本文そのものを
	// 結果に乗せとく。確認経由でも Confirm が同じ submit を通る
	// から、抜粋はどっちの経路でも取れるで
	result.PostedBody = postedBody(fields)
	if staleTicket && result.Kind == KindError {
		result.Message = "5ch 側に古いセッション（MonaTicket）を拒否されたわ。セッションは捨てたから、もう一回書き込んでや"
	}
	if sid != "" && result.Kind == KindError && s.uplift != nil && upliftLoginRequired(page) {
		s.uplift.invalidate(sid)
	}
	if result.Kind == KindError && donguriBroken(page) {
		if donguriAcorn != "" {
			s.donguri.invalidate(donguriAcorn)
		} else {
			s.scrubBrokenAcorn(target)
		}
	}
	return result, nil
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

// scrubRejectedTicket は bbs.cgi の古いチケット拒否を扱うんやで。
// 保存した MonaTicket がサーバー側で期限切れになっとったら、
// bbs.cgi は投稿を拒否するんや。レスポンスは
// "X-Chx-Error: E4000" ヘッダを運んで、BAN cookie をセットするんや
// （BAN=BOONBOONBOON や）。その cookie が提示されとる間は、
// その後の投稿は全部 [BANBANBAN] として拒否されるんやで。ブラウザは
// cookie をクリアしてこれを肩をすくめてやり過ごすんや。専用ブラウザのユーザーがまさにこの答えに対して記録した対処法も
// （Jane Style スレ、2025-07 や）同じや。cookie を消すんやで。
// このモジュールの jar は設計上永続的やから、
// 放っとったら BAN cookie と古いチケットが無期限に全投稿へ乗り続けてまうんや。どっちかのシグナルがあったら、
// 両方の cookie を jar から落とすんやで。投稿自身は
// リトライせんのや。拒否は配信されたとおり立つんや。読者の次の投稿はクリーンなセッションで出ていくんやで（bbs.cgi は
// 次のやり取りで新しい MonaTicket を発行するんや）。
func (s *Service) scrubRejectedTicket(target string, resp *http.Response) bool {
	if s.Jar == nil || resp == nil {
		return false
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return false
	}
	rejected := strings.HasPrefix(resp.Header.Get("X-Chx-Error"), "E4000")
	banned := false
	for _, cookie := range resp.Cookies() {
		// BAN シグナルは値を持つ BAN cookie やで
		// （観測された答えでは BOONBOONBOON や）。空の
		// BAN cookie は逆の形や。有効期限切れの
		// クリアやから、有効なチケットを失わせたらあかんのやで。
		if strings.EqualFold(cookie.Name, "BAN") && cookie.Value != "" {
			banned = true
			break
		}
	}
	if !rejected && !banned {
		return false
	}
	if banned {
		s.Jar.RemoveCookie(u, "BAN")
	}
	s.Jar.RemoveCookie(u, "MonaTicket")
	log.Printf("post: bbs.cgi に保存済みセッションを拒否されたわ。MonaTicket/BAN cookie は捨てたで")
	return true
}

// classify は bbs.cgi レスポンスを Result へ変換するんやで。target は
// フォームが POST された URL や（確認フォームの action を解決するベースや）。noUplift は送信の
// 投稿ごとの UPLIFT 選択や。noDonguri は同じくどんぐりの選択や。
// 保留中の確認と一緒に保存して、その再送信が選択を繰り返すようにするんやで。
// nt が nil やないときは新規スレ立て (WishList 16) の送信で、成功時は応答から
// 新しいスレの URL を抜いて ThreadURL にするんや。抜けへんかったら板 URL のまま
// 返すから、呼び出し側が subject.txt で探すんや。
func (s *Service) classify(threadURL, target string, resp *http.Response, page string, noUplift, noDonguri bool, nt *newThreadInfo) *Result {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// リダイレクトが無効やから、3xx は bbs.cgi が投稿者を先へ送っとるってことやで。
		// 成功した投稿の後にスレッドへ送るのが知られた形やで。新規スレ立てやと
		// 送り先がそのまま新しいスレになるから、Location を ThreadURL にするんや。
		if location := resp.Header.Get("Location"); strings.Contains(location, "read.cgi") {
			if nt != nil {
				if base, err := url.Parse(target); err == nil {
					if resolved, err := resolveAction(base, location); err == nil {
						return &Result{Kind: KindSuccess, ThreadURL: resolved, Message: "スレ立てたで！", Subject: nt.subject}
					}
				}
			}
			return &Result{Kind: KindSuccess, ThreadURL: threadURL, Message: "書き込んだで！"}
		}
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: "5ch 側が変な応答（リダイレクト）返してきたわ"}
	}
	if resp.StatusCode != http.StatusOK {
		message := "5ch 側でエラーになったわ"
		if resp.StatusCode == http.StatusForbidden {
			message = "5ch 側に投稿を拒否されたわ（403）"
		}
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: message, Detail: excerptText(page)}
	}

	// エラーページは、フォームを載せとってもエラーページのままやで（一部のエラーページは再投稿用にフォームを出すんや）。読者自身のテキストを映しとっても同じや。
	// ＥＲＲＯＲ タイトルが決定的で、ページ上の他の何よりも前にチェックするんやで。
	if pageHasErrorTitle(page) {
		message, detail := classifyError(page)
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: message, Detail: detail}
	}

	// 確認フォームは成功フレーズより前にチェックするんやで。
	// 確認ページは確認対象の投稿を映すから、書きこみました 自体を含むメッセージは、そうせんかったら
	// 起こらへんかった完了投稿として報告されてまうんやで。
	//
	// 新規スレ立てで UPLIFT 会員登録なしに送ると、bbs.cgi は
	// 結果の代わりに UPLIFT ショップのページを返す (2026-12-17
	// のスパイクで確認済み) — 成功でも確認でもあらへんから、
	// ここで会員登録が要る旨のエラーにするんや。
	if nt != nil && strings.Contains(page, "UPLIFT Shop") {
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: "スレ立てには UPLIFT 会員登録が要るみたいや。UPLIFT にチェックを入れて（会員設定済みなら）もう一回やってや"}
	}
	if confirmation, ok := extractConfirmation(page, target); ok {
		token, err := s.storePending(threadURL, confirmation, false, noUplift, noDonguri, nt)
		if err == nil {
			res := &Result{
				Kind:      KindConfirmation,
				ThreadURL: threadURL,
				Message:   "5ch の書き込み確認画面が出たで。内容を見て、ボタンを押してや",
				Confirmation: &Confirmation{
					Token:       token,
					BodyHTML:    confirmation.bodyHTML,
					SubmitLabel: confirmation.submitLabel,
				},
			}
			if nt != nil {
				res.Subject = nt.subject
			}
			return res
		}
		// トークンが無かったら確認は中継できんのやで。
		// 読者の投稿を黙って落とすんやなく、エラーとして報告するためにフォールスルーするんや。
		return &Result{Kind: KindError, ThreadURL: threadURL, Message: "確認画面を中継できんかったわ。もう一回やってや"}
	}

	if strings.Contains(page, "書きこみました") {
		threadURL := threadURL
		if nt != nil {
			if link := extractNewThreadLink(page, target, nt.board); link != "" {
				threadURL = link
			}
			return &Result{Kind: KindSuccess, ThreadURL: threadURL, Message: "書き込んだで！", Subject: nt.subject}
		}
		return &Result{Kind: KindSuccess, ThreadURL: threadURL, Message: "書き込んだで！"}
	}

	message, detail := classifyError(page)
	return &Result{Kind: KindError, ThreadURL: threadURL, Message: message, Detail: detail}
}

var titlePattern = regexp.MustCompile(`(?is)<title\b[^>]*>(.*?)</title\s*>`)

// pageHasErrorTitle は、ページのタイトルがそれを bbs.cgi エラーページとしてマークしとるかどうかを返すんやで（ＥＲＲＯＲ / ERROR や）。
func pageHasErrorTitle(page string) bool {
	match := titlePattern.FindStringSubmatch(page)
	if match == nil {
		return false
	}
	return strings.Contains(match[1], "ＥＲＲＯＲ") ||
		strings.Contains(strings.ToUpper(match[1]), "ERROR")
}

// classifyError は bbs.cgi エラーページを WebUI の言葉で名付けて、5ch 自身のテキストを detail として残すんやで。分類は
// 必然的にキーワードベースや（bbs.cgi の答えは散文 HTML やからな）。知られたパターンにマッチせんもんは、推測せんと汎用エラーとしてそのまま表示するんや。何も自動ではリトライせんのやで。リトライが規制を深めるかもしれんからや。
func classifyError(page string) (message, detail string) {
	text := visibleText(page)
	detail = excerptRunes(text, 300)
	switch {
	case !strings.Contains(text, "ERROR") && !strings.Contains(text, "ＥＲＲＯＲ"):
		return "5ch 側が変な応答返してきたわ草", detail
	case strings.Contains(text, "連続投稿") || strings.Contains(text, "連投") || strings.Contains(text, "もう少し時間を"):
		return "連投規制で書き込めんかったわ草。時間おいてもう一回やってや", detail
	case strings.Contains(text, "このスレッドには書き込めません") || strings.Contains(text, "書き込みはできません"):
		return "このスレには書き込めんで（DAT落ち・スレッドストップ等や）", detail
	case donguriBroken(text):
		return "どんぐりが枯れとったわ。acorn は捨てたから、もう一回書き込んでや", detail
	case isGuardLevelError(text):
		return "どんぐりレベルが足らんくて書き込めんかったわ", detail
	case strings.Contains(text, "規制"):
		return "5ch 側の規制で書き込めんかったわ", detail
	case strings.Contains(text, "本文") && (strings.Contains(text, "ありません") || strings.Contains(text, "入力")):
		return "入力内容に不備があったわ", detail
	default:
		return "5ch 側でエラーになったわ", detail
	}
}

// isGuardLevelError は、エラーページがどんぐりの警備員レベルを責めとるかどうかを返すんやで。
// どんぐり/警備員 って素の言葉だけでは足らんのや。それらは定型文としても出てくるからな（一部の板では
// 投稿者の名前が 警備員[Lv.x] として映されるんや）。せやからレベル不足の
// シグナルが一緒に無かったらあかんのや。せんかったら、そういう板での無関係なエラー
// （例えば 連投規制 や）がレベル問題として誤ってラベルされてまうんやで。
func isGuardLevelError(text string) bool {
	if !strings.Contains(text, "どんぐり") && !strings.Contains(text, "警備員") {
		return false
	}
	for _, signal := range []string{"不足", "必要", "以上", "未満", "達していません", "レベルが"} {
		if strings.Contains(text, signal) {
			return true
		}
	}
	return false
}

// excerptText は、汎用メッセージと並べて表示するために、レスポンスページの短い可視テキスト抜粋を返すんやで。
func excerptText(page string) string {
	return excerptRunes(visibleText(page), 300)
}

func excerptRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

var (
	tagPattern        = regexp.MustCompile(`(?s)<[^>]*>`)
	whitespacePattern = regexp.MustCompile(`\s+`)
)

// visibleText は HTML ページをその可視テキストへ落とすんやで。タグは
// スペースになって、エンティティはアンエスケープされて、空白は畳まれるんや。
func visibleText(page string) string {
	text := tagPattern.ReplaceAllString(page, " ")
	text = html.UnescapeString(text)
	return strings.TrimSpace(whitespacePattern.ReplaceAllString(text, " "))
}

// encodeForm は application/x-www-form-urlencoded ボディを組み立てるんやで。
// 各名前と値はまず Shift_JIS エンコードして、それから
// パーセントエンコードするんや。指定されたフィールド順序でやで。
func encodeForm(fields []formField) ([]byte, error) {
	var buf bytes.Buffer
	for i, field := range fields {
		if i > 0 {
			buf.WriteByte('&')
		}
		name, err := escapeSJIS(field.Name)
		if err != nil {
			return nil, err
		}
		value, err := escapeSJIS(field.Value)
		if err != nil {
			return nil, err
		}
		buf.WriteString(name)
		buf.WriteByte('=')
		buf.WriteString(value)
	}
	return buf.Bytes(), nil
}

func escapeSJIS(value string) (string, error) {
	encoded, err := EncodeSJIS(value)
	if err != nil {
		return "", err
	}
	// QueryEscape はエンコード済み文字列に対してバイト単位で動くんやで。SJIS
	// バイトは %XX になって、スペースは '+' になるんや。フォームエンコーディングが
	// 期待するとおりやで。
	return url.QueryEscape(string(encoded)), nil
}

// normalizeJISVariants は macOS/iOS 等で入力されやすい Unicode 互換文字を
// JIS/CP932 で表現できる対応文字へ寄せるんや。
var jisVariantReplacer = strings.NewReplacer(
	"\u301c", "\uff5e", // 波ダッシュ 〜 -> 全角チルダ ～
	"\u2014", "\u2015", // EM DASH — -> HORIZONTAL BAR ―
	"\u2212", "\uff0d", // MINUS SIGN − -> FULLWIDTH HYPHEN-MINUS －
	"\u2016", "\u2225", // DOUBLE VERTICAL LINE ‖ -> PARALLEL TO ∥
)

// EncodeSJIS は UTF-8 テキストを Shift_JIS（MS932）バイト列へ変換するんやで。
// Shift_JIS で表現できん文字（絵文字等）はブラウザのフォーム送信と同じく
// HTML 数値文字参照 (&#<codepoint>;) へ変換して文字化けを防ぐで。
func EncodeSJIS(value string) ([]byte, error) {
	value = jisVariantReplacer.Replace(value)
	encoded, _, err := transform.String(japanese.ShiftJIS.NewEncoder(), value)
	if err == nil {
		return []byte(encoded), nil
	}
	var buf bytes.Buffer
	for _, r := range value {
		encodedRune, _, err := transform.String(japanese.ShiftJIS.NewEncoder(), string(r))
		if err != nil {
			fmt.Fprintf(&buf, "&#%d;", r)
			continue
		}
		buf.WriteString(encodedRune)
	}
	return buf.Bytes(), nil
}

// --- 保留中の確認やで ---

func (s *Service) storePending(threadURL string, extracted *extractedConfirmation, jbbs bool, noUplift, noDonguri bool, nt *newThreadInfo) (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate confirm token: %w", err)
	}
	token := hex.EncodeToString(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = make(map[string]*pendingPost)
	}
	now := time.Now()
	for key, pending := range s.pending {
		if now.After(pending.expires) {
			delete(s.pending, key)
		}
	}
	for len(s.pending) >= maxPendingConfirmations {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range s.pending {
			if oldestKey == "" || v.expires.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.expires
			}
		}
		if oldestKey == "" {
			break
		}
		delete(s.pending, oldestKey)
	}
	pending := &pendingPost{
		threadURL: threadURL,
		action:    extracted.action,
		fields:    extracted.fields,
		jbbs:      jbbs,
		noUplift:  noUplift,
		noDonguri: noDonguri,
		expires:   now.Add(confirmTTL),
	}
	if nt != nil {
		pending.newThread = true
		pending.subject = nt.subject
	}
	s.pending[token] = pending
	return token, nil
}

// takePending は token 向けの保留中投稿を取り除いて返すんやで。
// expectNewThread が非 nil のときは種別不一致のトークンを拒否する（消費もせえへん）。
func (s *Service) takePending(token string, expectNewThread *bool) *pendingPost {
	if token == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pending, ok := s.pending[token]
	if !ok {
		return nil
	}
	if time.Now().After(pending.expires) {
		delete(s.pending, token)
		return nil
	}
	if expectNewThread != nil && pending.newThread != *expectNewThread {
		return nil
	}
	delete(s.pending, token)
	return pending
}

// --- 確認ページ抽出やで ---

type extractedConfirmation struct {
	action      string
	fields      []formField
	bodyHTML    string
	submitLabel string
}

// extractConfirmation は確認ページ内の bbs.cgi フォームを見つけて、中継に要る部品へ分割するんやで。解決済みの
// フォーム action、ボタン押下が送信するはずの順序付きフィールド
// （配信順の hidden/data フィールドで、押された submit 自身の名前/値がその位置にあるんや）、フォームコントロールを取り除いた表示用のボディ内容や。
// ページが bbs.cgi フォームを載せてへんかったら ok は false や。つまり確認
// ページやあらへんってことやで。
func isBBSCGIPath(p string) bool {
	return strings.HasSuffix(strings.ToLower(p), "/bbs.cgi")
}

func extractConfirmation(page, baseURL string) (*extractedConfirmation, bool) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, false
	}
	for _, form := range extractHTMLForms(page) {
		action, ok := validateSameHostAction(base, form.action, isBBSCGIPath)
		if !ok {
			continue
		}
		return &extractedConfirmation{
			action:      action,
			fields:      form.fields,
			bodyHTML:    confirmationBody(page),
			submitLabel: form.submitLabel,
		}, true
	}
	return nil, false
}

// resolveAction は、フォームが配信された URL に対してフォーム action を解決するんやで。空の action は同じ URL へ POST し戻すんや。
func resolveAction(base *url.URL, action string) (string, error) {
	if strings.TrimSpace(action) == "" {
		return base.String(), nil
	}
	ref, err := url.Parse(strings.TrimSpace(action))
	if err != nil {
		return "", err
	}
	return base.ResolveReference(ref).String(), nil
}

// confirmationBody は表示用にページのボディ内容を抽出するんやで。
// 文言 ― 投稿プレビュー、注意事項や ― は配信されたとおりそのまま残すんや（避けられん SJIS→UTF-8 デコードの後やけどな）。
// HTML5 パーサによるホワイトリスト再シリアライズ（htmlutil.go の sanitizeConfirmationHTML）を通して
// スクリプト・イベントハンドラ・外部メディア・フォームコントロールをすべて除去し、
// 中継ページで生きとるコントロールは WebUI 自身の確認ボタンだけにするで。
func confirmationBody(page string) string {
	return sanitizeConfirmationHTML(page)
}
