package post

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/safehttp"
)

// uplift.go はこのモジュールの認証情報なしルールに唯一のオプトイン例外を加える。
// UPLIFT は 5ch の公式有料メンバーシップである
// （浪人 の後継）。運営者がアカウントの認証情報を環境変数経由で渡した場合（設定 DB 経由や設定画面経由では決して渡さない）、サーバーは
// UPLIFT へログインして得られたセッション ID（SID）を保持し、
// 5ch 投稿ごとにそれを bbs.cgi へ提示して、投稿がメンバー扱いされるようにする。メンバーシップが存在する恩恵は、規制されたプロバイダ/海外ホストや
// 連続投稿制限がメンバー向けに緩和されることである。
//
// SID の提示方法は 2025-03-24 の 5ch 自身の開発者通知に従う。X-Ronin-Sid は今のところまだ受け付けられているが、
// 推奨方法はリクエストの cookie へ "sid" cookie を差し込むことである。このモジュールは cookie で行う。5ch
// 送信前に、SID を板のホスト向け host-only cookie として投稿 jar へ仕込む。これにより通常の
// リクエスト ― jar を共有する中継確認の再送信も含む ― が追加の配管なしでそれを運ぶ。
//
// 障害分離は設計の絶対要件である。UPLIFT が
// 未設定か、到達できないか、ログインを拒否した場合、このモジュールが従来行ってきた
// 未登録投稿へそのまま劣化する。ここにある処理が投稿を失敗させることはない。セッション検索は
// 「セッションなし」を返し、投稿はそれなしで進む。
//
// 自制について: 専用ブラウザは、ログイン状態がだいたい 1 日続くことと、ログインエンドポイントを叩き続けると
// "Try again later" のスロットルを受けることを記している（ChMate のどんぐりドキュメント）。そのためログインは数時間キャッシュし、失敗も拒否された SID も次の試行前にバックオフする。

// DefaultUpliftLoginURL は、UPLIFT_LOGIN_URL が上書きされない場合に UPLIFT 認証情報を
// POST する先であり、メンバーシップサイトのフォームログインエンドポイントである。ログインページ自体は
// 同じホストの /login にあるが、そのフォームは /log へ POST する。最初の実装はページ自身の
// パス（と email/password フィールド名）を推測したが、本番では
// それではセッションが得られないことが判明した。実際のやり取り ―
// このエンドポイント、usr/pwd フォームフィールド、cookie として届く SID ― は、オープンソースの gikoNaviG2
// クライアント（DmSession5ch.pas）が本番サービスに対して送信するものである。ここで参照しているコピーは tag bata75_1.76.0.922
// （2026-03-08）であり、5ch のドメイン移行（5ch.net から 5ch.io へ）に続いたリリースである。ホストを uplift.5ch.net へ差し替えた同じソースが .net 時代を担っていた。そのフォームは rep2 メンテナのノートが独立に
// 確認している。下の login() がそのやり取りを再現し、詳細を引用している。エンドポイントは、サービスが再び移る場合に備えて上書き可能なままにしている。過去にも実際に移転しており、ログインホストは 浪人 時代は 2chv.tora3.net で、その後
// login.5ch.net、さらに uplift.5ch.net だった。
const DefaultUpliftLoginURL = "https://uplift.5ch.io/log"

// upliftLoginPageURL はメンバーシップサイトのログインページである。
// 再現しているフォームはそのページのフォームであるため、やり取りの Referer として送る。
const upliftLoginPageURL = "https://uplift.5ch.io/login"
const upliftLoginAccept = "text/html,image/gif,image/jpeg,image/png,*/*"

// upliftSIDCookieName は bbs.cgi がメンバーシップ SID を期待する cookie である（2025-03-24 の開発者通知による）。
const upliftSIDCookieName = "sid"

const (
	// upliftSessionTTL は再ログイン前にセッションを信頼する上限である。
	// 観測された寿命はだいたい 1 日であるため、その半分の 12 時間にしている。
	upliftSessionTTL = 12 * time.Hour
	// upliftLoginBackoff は失敗後のログイン試行間の最小間隔である。新しく発行された SID が既に拒否された後に再ログインする前の間隔でもある。
	// ログインエンドポイントは繰り返しをスロットルし、投稿がログインループに化けてはいけないためである。
	upliftLoginBackoff = 10 * time.Minute
	// upliftLoginTimeout はログインやり取り 1 回を制限する。その下で走る投稿タイムアウトの十分内側である。
	upliftLoginTimeout = 8 * time.Second
	// upliftPostReserve は投稿期限のうちログインには決して使わない部分である。ログインが先行する投稿は
	// 自身の予算を少なくともこれだけ保持する。したがって遅いログインは投稿を未登録へ劣化させることはできても、期限で失敗させることは決してできない。
	upliftPostReserve = 3 * time.Second
	// upliftLoginAttempts はログインやり取り 1 回の試行回数を制限する。エンドポイントは最初の試行に 405 で答えてリトライを受け付けることがある。参照クライアントは 405 のみをリトライするため、やり取りも同じことを合計この回数まで行う。
	upliftLoginAttempts  = 3
	upliftLoginRetryWait = time.Second
	// maxLoginResponseSize は、接続を落とす前にログインレスポンスボディをどれだけ排出するかの上限である。ボディ
	// 自体は決して読まない（セッションは cookie として届くため）。これは排出量を制限するだけである。
	maxLoginResponseSize = 64 << 10
)

var (
	// errUpliftLogin は login() が返す唯一のエラーである。意図的に静的にしている。トランスポートエラーは
	// ログイン URL を運ぶ可能性があり、レスポンスボディはアカウントのメールアドレスを映す可能性があるためである。どちらもログ行やエラー表面に届いてはいけない。認証情報の値自体はエラーやログ出力の一部には決してならない。
	errUpliftLogin            = errors.New("uplift login did not yield a session id")
	errUpliftBudgetOrCanceled = errors.New("uplift: caller canceled or insufficient budget")
)

// UpliftConfig は運営者の UPLIFT 設定を運ぶ。pkg/config が環境変数から取得する。Email+Password が
// ログインフローを有効にする。SID だけの場合は、運営者が自分で取得したセッション ID を提供する（その場合はログインを試行しない）。
// LoginURL は DefaultUpliftLoginURL を上書きする。
type UpliftConfig struct {
	Email    string
	Password string
	SID      string
	LoginURL string
}

// Uplift は投稿サービス向けの UPLIFT セッションプロバイダである。
// 認証情報はメモリ上にのみ存在する。それらが生成する SID は、投稿セッションの残りと同じように投稿 cookie jar に乗る。ゼロ値は使用できないため、NewUplift で構築する。
type Uplift struct {
	authSession

	email        string
	password     string
	staticSID    string
	loginURL     string
	loginReferer string
	userAgent    string

	client *http.Client // nil ならデフォルトクライアント
}

// NewUplift はプロバイダを構築する。設定がセッションを生成できない場合は nil を返す（静的 SID がなく、認証情報が両方揃っていない場合）。呼び出し側は nil を「UPLIFT オフ」として扱う。何も設定されていない場合の状態も同じである。
func NewUplift(cfg UpliftConfig) *Uplift {
	if cfg.SID == "" && (cfg.Email == "" || cfg.Password == "") {
		return nil
	}
	loginURL := cfg.LoginURL
	if loginURL == "" {
		loginURL = DefaultUpliftLoginURL
	}
	// やり取りの Referer はフォームが属するログインページである。デフォルトエンドポイント向けの正規ページと、上書き向けの同じホストの /login を設定する。
	loginReferer := ""
	if loginURL == DefaultUpliftLoginURL {
		loginReferer = upliftLoginPageURL
	} else if parsed, err := url.Parse(loginURL); err == nil && parsed.Host != "" {
		loginReferer = parsed.Scheme + "://" + parsed.Host + "/login"
	}
	return &Uplift{
		authSession: authSession{
			now:          time.Now,
			sessionTTL:   upliftSessionTTL,
			loginBackoff: upliftLoginBackoff,
		},
		email:        cfg.Email,
		password:     cfg.Password,
		staticSID:    cfg.SID,
		loginURL:     loginURL,
		loginReferer: loginReferer,
	}
}

func (u *Uplift) Enabled() bool {
	return u != nil && (u.staticSID != "" || (u.email != "" && u.password != ""))
}

// loginClient はログインやり取り 1 回向けのクライアントを返す。やり取り専用の新しい cookie jar と対になっている。
// やり取りごとに新しい jar を用いるため、ログインの cookie が投稿 jar へ入らない。横切るのはセッション値である SID だけである。また、405 リトライが失敗した試行でセットされたものを運べるようになる。リダイレクトは追従する。サービスが成功したログインにクライアントを先へ送って応答することがあり、SID はチェーンが落ち着いた後に jar から読むためである。参照クライアントの HTTP コンポーネント
// （Indy）も同様に設定されている（HandleRedirects）。
func (u *Uplift) loginClient() (*http.Client, http.CookieJar) {
	jar, _ := cookiejar.New(nil)
	httpsGuard := func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errUpliftLogin
		}
		if req.URL == nil || req.URL.User != nil || (req.URL.Scheme != "https" && !safehttp.IsLoopbackHost(req.URL.Hostname())) {
			return errUpliftLogin
		}
		// 307/308 等でパスワード入り POST ボディが他ホストへ転送されるのを防ぐ。
		if len(via) == 0 || !safehttp.SameHostPort(req.URL, via[0].URL) {
			return errUpliftLogin
		}
		return nil
	}
	if u.client != nil {
		client := *u.client
		client.Jar = jar
		client.CheckRedirect = httpsGuard
		return &client, jar
	}
	return safehttp.NewClient(safehttp.Options{
		Transport:               getSharedPostTransport(),
		Jar:                     jar,
		MaxRedirects:            5,
		RequireHTTPSRedirect:    true,
		RequireSameHostRedirect: true,
		AllowPrivateFunc:        func() bool { return testAllowLoopback },
	}), jar
}

func (u *Uplift) ua() string {
	if u.userAgent != "" {
		return u.userAgent
	}
	return DefaultUserAgent
}

// session は現在のメンバーシップ SID を返す。存在しない場合やキャッシュが古くなっている場合は、まずログインする。ok は
// 今まさに利用できるセッションがない場合に false を返す（ログインが失敗したか、試行がペーシングされている場合）。呼び出し側はその場合、メンバーシップセッションなしで投稿する（UPLIFT 以前と同一）。環境からの静的 SID はログインが不要であり、このプロバイダの視点では決して期限切れにならない。
func (u *Uplift) session(ctx context.Context) (sid string, ok bool) {
	return u.sessionWithLog(ctx, "post uplift: ログインに失敗したわ。メンバーシップセッションなしで投稿するで")
}

func (u *Uplift) sessionWithLog(ctx context.Context, failLog string) (sid string, ok bool) {
	if !u.Enabled() {
		return "", false
	}
	if u.staticSID != "" {
		return u.staticSID, true
	}
	return u.acquire(ctx, nil, u.login, errUpliftBudgetOrCanceled, failLog)
}

// invalidate は拒否された SID (rejected) が現在キャッシュ中の SID と一致する
// ときだけ忘れる。並行リクエストが既に新しい SID を取り直した後から遅れて
// 届いた古い拒否応答で新しい SID を消してしまわないようにするためである。
func (u *Uplift) invalidate(rejected string) {
	if u == nil || u.staticSID != "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.invalidateTokenLocked(rejected)
}

// login は UPLIFT ログインエンドポイントに対して認証情報のやり取りを 1 回行い、生成されたセッション ID を返す。やり取りは
// メンバーシップサイト自身のログインフォームを再現しており、オープンソースの gikoNaviG2 クライアント
// （DmSession5ch.pas、tag bata75_1.76.0.922）が本番サービスに対して実装している方法に従っている。
//
//   - フォームエンドポイント（DefaultUpliftLoginURL）へ POST する。
//     ログインページを Referer にし、フォームの
//     Accept / Accept-Language ヘッダを付ける。
//   - ボディは "usr=<mail>&pwd=<password>&log=" の
//     順序で送る。末尾の空の log フィールドはフォームの一部である。QueryEscape はメールアドレスの "@" を %40 としてパーセントエンコードする（参照クライアントも手動で強制している）。
//   - クライアントは cookie jar 付きでリダイレクトを追う。成功は jar 内に "sid" cookie がある最終的な 200 応答である。間違った認証情報はログインフォームを再度返す（これも 200 だが sid cookie はない）。したがって cookie が成功シグナルであって、ステータスではない。
//   - 405 の応答はリトライする（jar が失敗した試行の cookie をリトライへ運ぶ）。合計で
//     upliftLoginAttempts 回の試行までとし、それ以外はリトライしない。
//
// 失敗はすべて ― トランスポート、ステータス、セッションを含まない応答 ― errUpliftLogin として報告する。リクエストやレスポンスの部分は一切添付しない。
//
// 2 つのガードが構築自体でやり取りを安全に保つ。認証情報は非ループバックホストへの平文接続では決して POST しない（UPLIFT_LOGIN_URL のタイプミスでパスワードを漏らさないため）。呼び出し側が期限の下で走っている場合 ― 投稿が該当する ― ログインは投稿に自身の予備を残す予算だけを保持する。それすら利用できない場合は一切試行しない。
func (u *Uplift) login(ctx context.Context) (string, error) {
	loginURL, err := url.Parse(u.loginURL)
	if err != nil || (loginURL.Scheme != "https" && !safehttp.IsLoopbackHost(loginURL.Hostname())) {
		return "", errUpliftLogin
	}
	ctx, cancel, err := computeLoginBudget(ctx, upliftLoginTimeout, upliftPostReserve, errUpliftBudgetOrCanceled)
	if err != nil {
		return "", err
	}
	defer cancel()

	form := "usr=" + url.QueryEscape(u.email) + "&pwd=" + url.QueryEscape(u.password) + "&log="
	client, jar := u.loginClient()
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.loginURL, strings.NewReader(form))
		if err != nil {
			return "", errUpliftLogin
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", upliftLoginAccept)
		req.Header.Set("Accept-Language", "ja")
		if u.loginReferer != "" {
			req.Header.Set("Referer", u.loginReferer)
		}
		req.Header.Set("User-Agent", u.ua())

		resp, err := client.Do(req)
		if err != nil {
			return "", errUpliftLogin
		}
		// ボディ自体は読まない（セッションは jar 内の cookie として届くため）。ただし接続をリトライで再利用できるよう排出はする。
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxLoginResponseSize))
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			if sid := sidFromJar(jar, loginURL); sid != "" {
				return sid, nil
			}
			return "", errUpliftLogin
		}
		if resp.StatusCode != http.StatusMethodNotAllowed || attempt >= upliftLoginAttempts {
			return "", errUpliftLogin
		}
		// 405 は参照クライアントがリトライする唯一の応答である。休止してからフォームを再度 POST する。
		select {
		case <-ctx.Done():
			return "", errUpliftLogin
		case <-time.After(upliftLoginRetryWait):
		}
	}
}

// sidFromJar はログインやり取りの cookie jar からセッション ID を読み出す。サービスがやり取りの間にセットした "sid" cookie であり、最終レスポンス上または途中のリダイレクト上でセットされる。サービスは自身のページ向けに "uid" cookie もセットするが、bbs.cgi が期待するセッションは "sid" のみである。
func sidFromJar(jar http.CookieJar, loginURL *url.URL) string {
	if jar == nil || loginURL == nil {
		return ""
	}
	for _, cookie := range jar.Cookies(loginURL) {
		if strings.EqualFold(cookie.Name, upliftSIDCookieName) && cookie.Value != "" {
			return cookie.Value
		}
	}
	return ""
}

// upliftLoginRequired は、bbs.cgi ページが「UPLIFTへのログインが必要です」拒否かどうかを返す。メンバーシップセッションがなかったか受け付けられなかった場合であり、通常の規制とは異なる。この応答だけがキャッシュ済み SID を無効化し、他のエラーはセッションについて何も示さない。
func upliftLoginRequired(page string) bool {
	if !strings.Contains(page, "UPLIFT") {
		return false
	}
	return strings.Contains(page, "ログインが必要") ||
		strings.Contains(page, "ログインして")
}
