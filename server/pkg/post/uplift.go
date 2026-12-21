package post

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/romtenma/monasync/pkg/safehttp"
)

// isLoopbackHost は、ログイン URL のホストがこのマシン上に留まるかどうかを返すんやで。そこやったら平文のやり取りが
// 認証情報をネットワークへ漏らすことはあらへんのや（モジュールのテストが
// ログインをローカルモックへ正当に向ける場所でもあるんやで）。
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// uplift.go はこのモジュールの認証情報なしルールに唯一のオプトイン例外を加えるんやで。
// UPLIFT や。5ch の公式有料メンバーシップやで
// （浪人 の後継や）。運営者がアカウントの認証情報を環境変数経由で渡したら（設定 DB 経由では決してあらへんし、設定画面経由でも決してあらへんのや）、サーバーは
// UPLIFT へログインして、得られたセッション ID（SID）を保持して、
// 5ch 投稿ごとにそれを bbs.cgi へ提示するんや。投稿がメンバー扱いされるようにな。そのためにメンバーシップが存在する恩恵は、規制されたプロバイダ/海外ホストや
// 連続投稿制限がメンバー向けに緩和されることやで。
//
// SID の提示方法は 2025-03-24 の 5ch 自身の開発者通知に従うんやで。X-Ronin-Sid は今のところまだ受け付けられとるけど、
// 推奨方法はリクエストの cookie へ "sid" cookie を差し込むことや。このモジュールは cookie でやるんや。5ch
// 送信前に、SID を板のホスト向け host-only cookie として投稿 jar へ仕込むんや。せやから通常の
// リクエスト ― jar を共有する中継確認の再送信もや ― が追加の配管なしにそれを運ぶんやで。
//
// 障害分離は設計の絶対要件やで。UPLIFT が
// 未設定か、到達できんか、ログインを拒否したら、このモジュールが常々やってきた
// 未登録投稿へまさに劣化するんや。ここにある何も投稿を失敗させられへんのや。セッション検索は
// 「セッションなし」を返して、投稿はそれなしで進むんやで。
//
// 自制やで。専用ブラウザは、ログイン状態がだいたい1日続くことと、ログインエンドポイントを叩き続けたら
// "Try again later" のスロットルを食らうことを記しとるんや（ChMate のどんぐりドキュメントや）。せやからログインは数時間キャッシュして、失敗も拒否された SID も次の試行前にバックオフするんやで。

// DefaultUpliftLoginURL は、UPLIFT_LOGIN_URL が上書きせんかったら UPLIFT 認証情報を
// POST する先やで。メンバーシップサイトのフォームログインエンドポイントや。ログイン PAGE 自体は
// 同じホストの /login にあるけど、そのフォームは /log へ POST するんや。最初の実装はページ自身の
// パス（と email/password フィールド名）を推測して、本番が
// それではセッションが得られんことを案の定示したんやで。実際のやり取り ―
// このエンドポイント、usr/pwd フォームフィールド、cookie として届く SID や ― は、オープンソースの gikoNaviG2
// クライアント（DmSession5ch.pas）が本番サービスに対して走らせるやつや。ここで頼りにしとるコピーは tag bata75_1.76.0.922
// （2026-03-08）や。5ch のドメイン移行（5ch.net から 5ch.io へ）に続いたリリースやで。ホストを uplift.5ch.net へ差し替えた同じソースが .net 時代を担っとったんや。そのフォームは rep2 メンテナのノートが独立に
// 確認しとるんやで。下の login() がそのやり取りを再現して、詳細を引用しとるんや。エンドポイントは上書き可能なままや。サービスがまた移る場合に備えてやで。前にもあったことやからな（ログインホストは 浪人 時代は 2chv.tora3.net で、それから
// login.5ch.net、それから uplift.5ch.net やったんや）。
const DefaultUpliftLoginURL = "https://uplift.5ch.io/log"

// upliftLoginPageURL はメンバーシップサイトのログインページやで。
// やり取りの Referer として送るんや。再現しとるフォームはそのページのフォームやからやで。
const upliftLoginPageURL = "https://uplift.5ch.io/login"

// upliftLoginAccept は参照クライアントがログインフォームと一緒に送る Accept ヘッダやで。
const upliftLoginAccept = "text/html,image/gif,image/jpeg,image/png,*/*"

// upliftSIDCookieName は bbs.cgi がメンバーシップ SID を期待する cookie やで（2025-03-24 の開発者通知によるんや）。
const upliftSIDCookieName = "sid"

const (
	// upliftSessionTTL は、再ログインする前にログインを信頼する時間の上限やで。観測されたログイン寿命は
	// だいたい1日や。その半分やったら、頻繁にログインせんと余裕が保てるんやで。
	upliftSessionTTL = 12 * time.Hour
	// upliftLoginBackoff は失敗後のログイン試行間の最小間隔やで。新しく発行された SID が既に拒否された後に再ログインする前の間隔でもあるんや。
	// ログインエンドポイントは繰り返しをスロットルするし、投稿がログインループに化けたら絶対あかんからやで。
	upliftLoginBackoff = 10 * time.Minute
	// upliftLoginTimeout はログインやり取り1回を制限するんやで。その下で走る投稿タイムアウトの十分内側や。
	upliftLoginTimeout = 8 * time.Second
	// upliftPostReserve は投稿期限のうちログインには決して使わへん部分やで。ログインが先行する投稿は
	// 自身の予算を少なくともこれだけ保持するんや。せやから遅いログインは投稿を未登録へ劣化させることはできても、期限で失敗させることは決してできんのやで。
	upliftPostReserve = 3 * time.Second
	// upliftLoginAttempts はログインやり取り1回の試行回数を制限するんやで。エンドポイントは最初の試行に 405 で答えてリトライを受け付けることがあるんや。参照クライアントは 405 をリトライするんや。405 だけやで。せやからやり取りも同じことをするんや。合計でこの回数までやで。
	upliftLoginAttempts = 3
	// upliftLoginRetryWait は 405 リトライの間隔やで。参照クライアントの1秒の休止に合わせとるんや。
	upliftLoginRetryWait = time.Second
	// maxLoginResponseSize は、接続を落とす前にログインレスポンスボディをどれだけ排出するかの上限やで。ボディ
	// 自身は決して読まへんのや。セッションは cookie として届くからな。これは排出を制限するだけやで。
	maxLoginResponseSize = 64 << 10
)

// errUpliftLogin は login() が返す唯一のエラーやで。わざわざ静的にしとるんや。トランスポートエラーは
// ログイン URL を運ぶかもしれんし、レスポンスボディはアカウントのメールアドレスを映すかもしれんのや。どっちもログ行やエラー表面に届いたらあかんのやで。認証情報の値自身は決してエラーやログ出力の一部になることはあらへんのや。
var errUpliftLogin = errors.New("uplift login did not yield a session id")

// UpliftConfig は運営者の UPLIFT 設定を運ぶんやで。pkg/config が環境変数から取得するんや。Email+Password が
// ログインフローを有効にするんや。SID だけやったら、運営者が自分で取得したセッション ID を提供するんや（その場合はログインは試行せんのやで）。
// LoginURL は DefaultUpliftLoginURL を上書きするんやで。
type UpliftConfig struct {
	Email    string
	Password string
	SID      string
	LoginURL string
}

// Uplift は投稿サービス向けの UPLIFT セッションプロバイダやで。
// 認証情報はメモリ上にだけ住むんや。それらが生む SID は、投稿セッションの残りと同じように投稿 cookie jar に乗るんやで。ゼロ値は使えへんのや。NewUplift で構築してや。
type Uplift struct {
	email        string
	password     string
	staticSID    string
	loginURL     string
	loginReferer string
	userAgent    string

	client *http.Client // nil やったらデフォルトクライアントやで。loginClient がやり取りの cookie jar でそれを整えるんや

	// テスト用の継ぎ目やで。時計とペーシングのつまみや。
	now          func() time.Time
	sessionTTL   time.Duration
	loginBackoff time.Duration

	mu           sync.Mutex
	sid          string        // ログインで取得した最後の SID やで
	sidAt        time.Time     // sid を取得した時刻やで
	retryAfter   time.Time     // この瞬間まではログイン試行はせんのやで
	loginInflight chan struct{} // ログイン I/O 中に mu を握りっぱなしにせんための待機チャネルや
}

// NewUplift はプロバイダを構築するんやで。設定がセッションを生めんかったら nil を返すんや（静的 SID が無くて、認証情報が両方揃っとらん場合や）。呼び出し側は nil を「UPLIFT オフ」として扱うんやで。何も設定されとらん場合の状態も同じや。
func NewUplift(cfg UpliftConfig) *Uplift {
	if cfg.SID == "" && (cfg.Email == "" || cfg.Password == "") {
		return nil
	}
	loginURL := cfg.LoginURL
	if loginURL == "" {
		loginURL = DefaultUpliftLoginURL
	}
	// やり取りの Referer はフォームが属するログインページやで。デフォルトエンドポイント向けの正規ページと、上書き向けの同じホストの /login や。
	loginReferer := ""
	if loginURL == DefaultUpliftLoginURL {
		loginReferer = upliftLoginPageURL
	} else if parsed, err := url.Parse(loginURL); err == nil && parsed.Host != "" {
		loginReferer = parsed.Scheme + "://" + parsed.Host + "/login"
	}
	return &Uplift{
		email:        cfg.Email,
		password:     cfg.Password,
		staticSID:    cfg.SID,
		loginURL:     loginURL,
		loginReferer: loginReferer,
		now:          time.Now,
		sessionTTL:   upliftSessionTTL,
		loginBackoff: upliftLoginBackoff,
	}
}

// Enabled は、このプロバイダがそもそもセッションを生成できるかどうかを返すんやで。nil プロバイダは無効や。
func (u *Uplift) Enabled() bool {
	return u != nil && (u.staticSID != "" || (u.email != "" && u.password != ""))
}

// loginClient はログインやり取り1回向けのクライアントを返すんやで。やり取りが走る相手の新しい cookie jar と一緒や。
// やり取りごとに新しい jar やったら、ログインの cookie が投稿 jar へ入らへんのや。横切るのは SID だけや。セッション値としてやで。405 リトライが失敗した試行がセットしたもんを運べるようにもなるんやで。リダイレクトは追うんや。サービスは成功したログインにクライアントを先へ送って答えるかもしれんし、SID はチェーンが落ち着いたら jar から読むんやで。参照クライアントの HTTP コンポーネント
// （Indy）も同じように設定されとるんや（HandleRedirects や）。
func (u *Uplift) loginClient() (*http.Client, http.CookieJar) {
	jar, _ := cookiejar.New(nil)
	httpsGuard := func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errUpliftLogin
		}
		if req.URL == nil || req.URL.User != nil || (req.URL.Scheme != "https" && !isLoopbackHost(req.URL.Hostname())) {
			return errUpliftLogin
		}
		// 307/308 等でパスワード入り POST ボディが他ホストへ転送されるのを防ぐで。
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

// session は現在のメンバーシップ SID を返すんやで。無い場合かキャッシュしたもんが古くなっとったら、まずログインするんや。ok は
// 今まさに利用できるセッションが無い場合に false や（ログインが失敗したか、試行がペーシングされとる場合や）。呼び出し側はその場合、メンバーシップセッションなしで投稿するんやで。UPLIFT 以前とまったく一緒や。環境からの静的 SID はログインが要らへんし、このプロバイダの視点では決して期限切れにならへんのやで。
var errUpliftBudgetOrCanceled = errors.New("uplift: caller canceled or insufficient budget")

func (u *Uplift) session(ctx context.Context) (sid string, ok bool) {
	if !u.Enabled() {
		return "", false
	}
	if u.staticSID != "" {
		return u.staticSID, true
	}
	for {
		u.mu.Lock()
		now := u.now()
		if u.sid != "" && now.Sub(u.sidAt) < u.sessionTTL {
			sid := u.sid
			u.mu.Unlock()
			return sid, true
		}
		if now.Before(u.retryAfter) {
			u.mu.Unlock()
			return "", false
		}
		if wait := u.loginInflight; wait != nil {
			u.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return "", false
			}
		}
		done := make(chan struct{})
		u.loginInflight = done
		u.mu.Unlock()

		return u.runLogin(ctx, done)
	}
}

func (u *Uplift) runLogin(ctx context.Context, done chan struct{}) (string, bool) {
	completed := false
	defer func() {
		if !completed {
			u.mu.Lock()
			if u.loginInflight == done {
				u.loginInflight = nil
			}
			close(done)
			u.mu.Unlock()
		}
	}()

	sid, err := u.login(ctx)

	u.mu.Lock()
	u.loginInflight = nil
	if err != nil {
		// ローカルの ctx キャンセルや残予算不足はサーバー障害やないから
		// 10 分間のバックオフには入れへんで。
		if !errors.Is(err, errUpliftBudgetOrCanceled) && ctx.Err() == nil {
			u.retryAfter = u.now().Add(u.loginBackoff)
			log.Printf("post uplift: ログインに失敗したわ。メンバーシップセッションなしで投稿するで")
		}
		close(done)
		completed = true
		u.mu.Unlock()
		return "", false
	}
	u.sid = sid
	u.sidAt = u.now()
	close(done)
	completed = true
	u.mu.Unlock()
	return sid, true
}

// invalidate は拒否された SID (rejected) が現在キャッシュ中の SID と一致する
// ときだけ忘れるんや。並行リクエストが既に新しい SID を取り直した後から遅れて
// 届いた古い拒否応答で新しい SID を消してまわんようにやで。
func (u *Uplift) invalidate(rejected string) {
	if u == nil || u.staticSID != "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if rejected != "" && u.sid != rejected {
		return
	}
	if u.sid != "" && u.now().Sub(u.sidAt) < u.loginBackoff {
		u.retryAfter = u.sidAt.Add(u.loginBackoff)
	}
	u.sid = ""
	u.sidAt = time.Time{}
}

// login は UPLIFT ログインエンドポイントに対して認証情報のやり取りを1回やって、それが生むセッション ID を返すんやで。やり取りは
// メンバーシップサイト自身のログインフォームを再現しとるんや。オープンソースの gikoNaviG2 クライアント
// （DmSession5ch.pas、tag bata75_1.76.0.922）が本番サービスに対して実装しとるやり方でやで。
//
//   - フォームエンドポイント（DefaultUpliftLoginURL）へ POST するんや。
//     ログインページを Referer にして、フォームの
//     Accept / Accept-Language ヘッダ付きやで。
//   - ボディは "usr=<mail>&pwd=<password>&log=" や。その
//     順序でやで。末尾の空の log フィールドはフォームの一部や。QueryEscape はメールアドレスの "@" を %40 としてパーセントエンコードするんや。参照クライアントも手で強制しとるやつやで。
//   - クライアントは cookie jar 付きでリダイレクトを追うんや。成功は jar 内に "sid" cookie がある最終的な 200 や。間違った認証情報はログインフォームをまた返すんや。それも 200 やけど sid cookie はあらへんのや。せやから cookie が成功シグナルであって、ステータスやあらへんのやで。
//   - 405 の答えはリトライするんや（jar が失敗した試行の cookie をリトライへ運ぶんや）。合計で
//     upliftLoginAttempts 回の試行までやで。他は何もリトライせんのやで。
//
// 失敗は全部 ― トランスポート、ステータス、セッションを含まん答えや ― errUpliftLogin として報告するんや。リクエストやレスポンスの部分は一切添付せんのやで。
//
// 2つのガードが構築自体でやり取りを安全に保つんやで。認証情報は非ループバックホストへの平文接続では決して POST せんのや（UPLIFT_LOGIN_URL のタイプミスがパスワードを漏らせたらあかんからや）。呼び出し側が期限の下で走っとる場合 ― 投稿がそうや ― ログインは投稿に自身の予備を残す予算だけを保持するんや。それすら利用できんかったら一切試行せんのやで。
func (u *Uplift) login(ctx context.Context) (string, error) {
	loginURL, err := url.Parse(u.loginURL)
	if err != nil ||
		(loginURL.Scheme != "https" && !isLoopbackHost(loginURL.Hostname())) {
		return "", errUpliftLogin
	}

	timeout := upliftLoginTimeout
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= upliftPostReserve {
			return "", errUpliftBudgetOrCanceled
		}
		if budget := remaining - upliftPostReserve; budget < timeout {
			timeout = budget
		}
	}
	if ctx.Err() != nil {
		return "", errUpliftBudgetOrCanceled
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	form := "usr=" + url.QueryEscape(u.email) +
		"&pwd=" + url.QueryEscape(u.password) + "&log="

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
		// ボディは決して読まへんのや。セッションは jar 内の cookie として届くからな。せやけど排出はするんや。接続がリトライで再利用できるようにな。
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
		// 405 は参照クライアントがリトライする唯一の答えやで。休止して、それからフォームをまた POST するんや。
		select {
		case <-ctx.Done():
			return "", errUpliftLogin
		case <-time.After(upliftLoginRetryWait):
		}
	}
}

// sidFromJar はログインやり取りの cookie jar からセッション ID を読み出すんやで。サービスがやり取りの間にセットした "sid" cookie や。最終レスポンス上か、途中で答えたリダイレクト上やで。サービスは自身のページ向けに "uid" cookie もセットするんや。bbs.cgi が期待するセッションは "sid" だけやで。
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

// upliftLoginRequired は、bbs.cgi ページが「UPLIFTへのログインが必要です」拒否かどうかを返すんやで。メンバーシップセッションが無かったか受け付けられんかった場合や。通常の規制とは違うんやで。この答えだけがキャッシュ済み SID を無効化するんや。他のエラーはセッションについて何も言わへんのやで。
func upliftLoginRequired(page string) bool {
	if !strings.Contains(page, "UPLIFT") {
		return false
	}
	return strings.Contains(page, "ログインが必要") ||
		strings.Contains(page, "ログインして")
}
