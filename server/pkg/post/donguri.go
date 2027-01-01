package post

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/safehttp"
)

// donguri.go は 5ch のどんぐりシステムの警備員●（Gmail 登録）
// ログインを扱う（WishList 12）。UPLIFT（uplift.go）と同型の
// オプトイン例外。運営者がアカウントの認証情報を環境変数経由で
// 渡した場合（設定 DB 経由では決してなく、設定画面経由でも
// 決してない）、サーバーはどんぐりへログインして、得られた
// acorn cookie を投稿ごとに bbs.cgi へ提示する。警備員●は
// レベルが端末を跨いで保存されるため、`BBS_ACORN_GATE=force` の板や
// レベル制限スレでも、育てたレベルで書き込めるようになる。
//
// ログイン方式は2つ（2026-12-12 運用者判断）。自動ログイン
// （メール＋パスワードで POST）と、手動ログイン（ブラウザで
// ログインして得た acorn cookie の値を環境変数で直接渡す）。
// 手動方式は約24時間の期限ごとに貼り直しが要る弱点があるが、
// パスワードをサーバーに置きたくない場合の逃げ道になる。
//
// ログインのやり取りは JDim（オープンソース専ブラ）の
// src/loginacorn.cpp で確認した形。POST https://donguri.5ch.io/login
// へ email/pass の2パラメータだけを送って、成功は HTTP 302 ＋
// Set-Cookie の acorn で判定する。CSRF トークンも事前 GET も
// 不要。失敗時のレスポンス形式と Set-Cookie の属性
// （domain/expires 等）は未確認だが、判定は 302 と acorn の有無
// だけに頼るため、属性がどうであっても壊れない形にしている。
// acorn は jar へ仕込まず、投稿リクエストの Cookie ヘッダへ
// その送信だけ注入する（post.go の acornInjectTransport を
// 参照）。jar の acorn はサーバー自身の警備員○の識別のためのもので、
// ●で上書きするとオプトアウト投稿まで●で出ていき、○の
// レベルも消えてしまう。ドメイン属性が未確認でも、
// ヘッダへ直接注入すれば確実に届く。
//
// 障害分離は UPLIFT と同じ設計の絶対要件。どんぐりが未設定か、
// 到達できないか、ログインを拒否した場合、従来の未登録警備員○投稿へ
// そのまま劣化する。ここにある処理は何も投稿を失敗させてはならない。
// レベル稼ぎの自動投稿のようなものは絶対に入れない。ログインして
// 通常投稿するだけ。

// DefaultDonguriLoginURL は、DONGURI_LOGIN_URL が上書きされない場合に
// どんぐり認証情報を POST する先。JDim が本番サービスに対して
// 使っているエンドポイント（5ch.net 時代は donguri.5ch.net だった）。
const DefaultDonguriLoginURL = "https://donguri.5ch.io/login"

// donguriOrigin はログイン POST の Origin / Referer の元。
// JDim は Origin: https://donguri.5ch.io と
// Referer: https://donguri.5ch.io/ を送っている。
const donguriOrigin = "https://donguri.5ch.io"
const donguriCookieName = "acorn"

const (
	// donguriSessionTTL は、再ログインする前にログインを信頼する
	// 時間の上限。acorn の有効期間は約24時間とされているため、
	// UPLIFT の12時間より短い6時間にして、期限切れを踏む前に
	// ログインし直す。
	donguriSessionTTL = 6 * time.Hour
	// donguriLoginBackoff は失敗後のログイン試行間の最小間隔。
	// 枯れた acorn を捨てて再ログインする前の間隔でもある。
	// 投稿がログインループに化けてはならないため。
	donguriLoginBackoff = 10 * time.Minute
	// donguriLoginTimeout はログインやり取り1回を制限する時間。
	// その下で走る投稿タイムアウトの十分内側。
	donguriLoginTimeout = 8 * time.Second
	// donguriPostReserve は投稿期限のうちログインには決して
	// 使わない部分。遅いログインは投稿を警備員○へ劣化させる
	// ことはできても、期限で失敗させることは決してできない。
	donguriPostReserve = 3 * time.Second
)

var (
	// errDonguriLogin は login() が返す唯一のエラー。
	// トランスポートエラーやレスポンスボディに含まれる URL・メール
	// アドレス等がログやエラー表示へ漏れないよう静的にしている。
	errDonguriLogin            = errors.New("donguri login did not yield an acorn cookie")
	errDonguriBudgetOrCanceled = errors.New("donguri: caller canceled or insufficient budget")
)

// DonguriConfig は運営者のどんぐり設定を運ぶ。pkg/config が
// 環境変数から取得する。Email+Password が自動ログインフローを
// 有効にする。Acorn は、運営者がブラウザからコピーした acorn
// cookie 値を直接提供する（手動ログイン）。両方設定された場合は
// 手動 acorn が優先。手動 acorn が枯れたと分かったら、その後は
// 自動ログインへ落ちる（認証情報が無ければ警備員○投稿へ
// 劣化する）。LoginURL は DefaultDonguriLoginURL を上書き
// する。
type DonguriConfig struct {
	Email    string
	Password string
	Acorn    string
	LoginURL string
}

// Donguri は投稿サービス向けのどんぐりセッションプロバイダ。
// 認証情報もそれらが生む acorn もメモリ上にだけ置き、cookie jar には
// 永続化しない。ログイン失敗時は未登録の警備員○投稿へ劣化させる。
// ゼロ値は使えない。NewDonguri で構築する。
type Donguri struct {
	authSession

	email     string
	password  string
	static    string // 手動ログインの acorn 値
	loginURL  string
	userAgent string

	client *http.Client // nil ならデフォルトクライアント

	staticDead bool // 手動 acorn が枯れたと分かった印
}

// NewDonguri はプロバイダを構築する。設定がセッションを
// 生めない場合は nil を返す（手動 acorn が無く、認証情報が
// 両方揃っていない場合）。呼び出し側は nil を「どんぐりオフ」
// として扱う。何も設定されていない場合の状態も同じ。
func NewDonguri(cfg DonguriConfig) *Donguri {
	if cfg.Acorn == "" && (cfg.Email == "" || cfg.Password == "") {
		return nil
	}
	loginURL := cfg.LoginURL
	if loginURL == "" {
		loginURL = DefaultDonguriLoginURL
	}
	return &Donguri{
		authSession: authSession{
			now:          time.Now,
			sessionTTL:   donguriSessionTTL,
			loginBackoff: donguriLoginBackoff,
		},
		email:    cfg.Email,
		password: cfg.Password,
		static:   cfg.Acorn,
		loginURL: loginURL,
	}
}

func (d *Donguri) Enabled() bool {
	return d != nil && (d.static != "" || (d.email != "" && d.password != ""))
}

// knownAcorn は、現在分かっている警備員●の acorn 値を返す。
// ログインは試行しない。旧方式（jar へ仕込む形）の時代に
// jar へ残った● acorn を掃除するために、照合用に使う
// （post.go の scrubLegacyPlantedAcorn を参照）。手動 acorn が
// 生きていればそれ、無ければキャッシュ済みの自動ログイン分。
// どちらも無ければ空。
func (d *Donguri) knownAcorn() string {
	if d == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.static != "" && !d.staticDead {
		return d.static
	}
	return d.token
}

func (d *Donguri) ua() string {
	if d.userAgent != "" {
		return d.userAgent
	}
	return DefaultUserAgent
}

// session は現在の acorn 値を返す。無い場合かキャッシュした
// ものが古くなっていれば、まずログインする。ok は今まさに
// 利用できるセッションが無い場合に false（ログインが失敗したか、
// 試行がペーシングされている場合）。呼び出し側はその場合、
// 警備員●セッションなしで投稿する。どんぐり対応前と
// まったく同じ。手動 acorn はログイン不要で、両方
// 設定されたら手動が優先。手動 acorn が枯れたと分かったら
// （invalidate を参照）もう提示しない。枯れた cookie を
// 送り続けるとエラーが続くため。その後は自動ログインへ
// 落ちる。認証情報が無ければ、運営者が環境変数を
// 貼り直して再起動するまで、警備員○投稿へ劣化する。
func (d *Donguri) session(ctx context.Context) (acorn string, ok bool) {
	return d.sessionWithLog(ctx, "post donguri: ログインに失敗したわ。警備員●セッションなしで投稿するで")
}

func (d *Donguri) sessionWithLog(ctx context.Context, failLog string) (acorn string, ok bool) {
	if !d.Enabled() {
		return "", false
	}
	return d.acquire(ctx, func() (string, bool, bool) {
		if d.static != "" && !d.staticDead {
			return d.static, true, true
		}
		if d.email == "" || d.password == "" {
			return "", false, true
		}
		return "", false, false
	}, d.login, errDonguriBudgetOrCanceled, failLog)
}

func (d *Donguri) invalidate(rejected string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.static != "" && !d.staticDead {
		if rejected != "" && d.static != rejected {
			return
		}
		d.staticDead = true
		if d.email != "" && d.password != "" {
			log.Printf("post donguri: 手動登録の acorn が枯れとるみたいや。自動ログインへ切り替えるで")
		} else {
			log.Printf("post donguri: 手動登録の acorn が枯れとるみたいや。提示を止めるで（環境変数を貼り直して再起動してや）")
		}
		return
	}
	d.invalidateTokenLocked(rejected)
}

// login はどんぐりログインエンドポイントに対して認証情報の
// やり取りを1回行い、それが生む acorn 値を返す。やり取りは
// JDim（src/loginacorn.cpp）が本番サービスに対して実装している
// 方式。
//
//   - ログインエンドポイント（DefaultDonguriLoginURL）へ POST する。
//     Origin と Referer はどんぐりベースのもの。
//   - ボディは "email=<mail>&pass=<password>" の2パラメータだけ。
//     QueryEscape は空白を '+' にする application/x-www-form-urlencoded
//     形式（JDim の url_encode_plus と同じ）。
//   - リダイレクトは追わない。成功は HTTP 302 で、Set-Cookie に
//     acorn が含まれる形。失敗時は 302 以外が返る（本文形式は
//     未確認のため、本文は一切解析しない）。302 なのに acorn が
//     無い応答も失敗として扱う。
//
// 失敗はすべて ― トランスポート、ステータス、acorn を含まない応答 ―
// errDonguriLogin として報告する。リクエストやレスポンスの
// 部分は一切添付しない。
//
// 2つのガードが構築時点でやり取りを安全に保つ。認証情報は
// 非ループバックホストへの平文接続では決して POST しない
// （DONGURI_LOGIN_URL のタイプミスでパスワードが漏れてはならない
// ため）。呼び出し側が期限の下で走っている場合 ― 投稿がそう ―
// ログインは投稿に自身の予備を残す予算だけを保持する。
// それすら利用できなければ一切試行しない。
func (d *Donguri) login(ctx context.Context) (string, error) {
	loginURL, err := url.Parse(d.loginURL)
	if err != nil || (loginURL.Scheme != "https" && !safehttp.IsLoopbackHost(loginURL.Hostname())) {
		return "", errDonguriLogin
	}
	ctx, cancel, err := computeLoginBudget(ctx, donguriLoginTimeout, donguriPostReserve, errDonguriBudgetOrCanceled)
	if err != nil {
		return "", err
	}
	defer cancel()

	form := "email=" + url.QueryEscape(d.email) + "&pass=" + url.QueryEscape(d.password)

	origin := donguriOrigin
	if loginURL.Host != "" && d.loginURL != DefaultDonguriLoginURL && !safehttp.IsLoopbackHost(loginURL.Hostname()) {
		origin = loginURL.Scheme + "://" + loginURL.Host
	}

	client := d.loginClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.loginURL, strings.NewReader(form))
	if err != nil {
		return "", errDonguriLogin
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", origin+"/")
	req.Header.Set("User-Agent", d.ua())

	resp, err := client.Do(req)
	if err != nil {
		return "", errDonguriLogin
	}
	// ボディは決して読まない。セッションは Set-Cookie として
	// 届くため。ただし排出はする（接続を再利用できるようにするため）。
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxLoginResponseSize))
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		return "", errDonguriLogin
	}
	for _, cookie := range resp.Cookies() {
		if strings.EqualFold(cookie.Name, donguriCookieName) && cookie.Value != "" {
			return cookie.Value, nil
		}
	}
	return "", errDonguriLogin
}

// loginClient はログインやり取り1回向けのクライアントを返す。
// 成功判定は HTTP 302 自体とその Set-Cookie のためリダイレクトは追わず、
// cookie jar も付けない（横切るのは acorn 値だけ）。
func (d *Donguri) loginClient() *http.Client {
	noRedirect := func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if d.client != nil {
		client := *d.client
		client.Jar = nil
		client.CheckRedirect = noRedirect
		return &client
	}
	return safehttp.NewClient(safehttp.Options{
		Transport:        getSharedPostTransport(),
		MaxRedirects:     -1,
		AllowPrivateFunc: func() bool { return testAllowLoopback },
	})
}

// donguriBroken は、bbs.cgi ページがどんぐりの枯れ
// （[broken_acorn]）拒否かどうかを返す。提示した acorn が
// 期限切れか無効化されている場合。この応答だけがキャッシュ済み
// acorn を無効化する。他のエラー（レベル不足など）は
// セッションの生死について何も示さない。文言の形は
// 有志テンプレで知られている「ERROR: どんぐりが枯れてしまいました。
// [broken_acorn]」。マーカーの [broken_acorn] を主判定にし、
// 文言だけの形も拾う。
func donguriBroken(page string) bool {
	return strings.Contains(page, "[broken_acorn]") ||
		strings.Contains(page, "どんぐりが枯れ")
}
