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
// ログインを扱うんやで（WishList 12）。UPLIFT（uplift.go）と同型の
// オプトイン例外や。運営者がアカウントの認証情報を環境変数経由で
// 渡したら（設定 DB 経由では決してあらへんし、設定画面経由でも
// 決してあらへんのや）、サーバーはどんぐりへログインして、得られた
// acorn cookie を投稿ごとに bbs.cgi へ提示するんや。警備員●は
// レベルが端末を跨いで保存されるから、`BBS_ACORN_GATE=force` の板や
// レベル制限スレでも、育てたレベルで書き込めるようになるんやで。
//
// ログイン方式は2つや（2026-12-12 運用者判断）。自動ログイン
// （メール＋パスワードで POST）と、手動ログイン（ブラウザで
// ログインして得た acorn cookie の値を環境変数で直接渡す）や。
// 手動方式は約24時間の期限ごとに貼り直しが要る弱点があるけど、
// パスワードをサーバーに置きたくない場合の逃げ道になるんやで。
//
// ログインのやり取りは JDim（オープンソース専ブラ）の
// src/loginacorn.cpp で確認した形や。POST https://donguri.5ch.io/login
// へ email/pass の2パラメータだけを送って、成功は HTTP 302 ＋
// Set-Cookie の acorn で判定するんや。CSRF トークンも事前 GET も
// 要らへん。失敗時のレスポンス形式と Set-Cookie の属性
// （domain/expires 等）は未確認やけど、判定は 302 と acorn の有無
// だけに頼るから、属性がどうであっても壊れへん形にしとるで。
// acorn は jar へ仕込まず、投稿リクエストの Cookie ヘッダへ
// その送信だけ注入するんや（post.go の acornInjectTransport を
// 見てや）。jar の acorn はサーバー自身の警備員○の識別やから、
// ●で上書きしたらオプトアウト投稿まで●で出ていくし、○の
// レベルも消えてまうんやで。ドメイン属性が未確認でも、
// ヘッダへ直接注入すれば確実に届くからな。
//
// 障害分離は UPLIFT と同じ設計の絶対要件やで。どんぐりが未設定か、
// 到達できんか、ログインを拒否したら、従来の未登録警備員○投稿へ
// まさに劣化するんや。ここにある何も投稿を失敗させられへんのやで。
// レベル稼ぎの自動投稿みたいなもんは絶対に入れへん。ログインして
// 通常投稿するだけやで。

// DefaultDonguriLoginURL は、DONGURI_LOGIN_URL が上書きせんかったら
// どんぐり認証情報を POST する先やで。JDim が本番サービスに対して
// 使っとるエンドポイントや（5ch.net 時代は donguri.5ch.net やった）。
const DefaultDonguriLoginURL = "https://donguri.5ch.io/login"

// donguriOrigin はログイン POST の Origin / Referer の元やで。
// JDim は Origin: https://donguri.5ch.io と
// Referer: https://donguri.5ch.io/ を送っとるんや。
const donguriOrigin = "https://donguri.5ch.io"
const donguriCookieName = "acorn"

const (
	// donguriSessionTTL は、再ログインする前にログインを信頼する
	// 時間の上限やで。acorn の有効期間は約24時間とされとるから、
	// UPLIFT の12時間より短い6時間にして、期限切れを踏む前に
	// ログインし直すんやで。
	donguriSessionTTL = 6 * time.Hour
	// donguriLoginBackoff は失敗後のログイン試行間の最小間隔やで。
	// 枯れた acorn を捨てて再ログインする前の間隔でもあるんや。
	// 投稿がログインループに化けたら絶対あかんからやで。
	donguriLoginBackoff = 10 * time.Minute
	// donguriLoginTimeout はログインやり取り1回を制限するんやで。
	// その下で走る投稿タイムアウトの十分内側や。
	donguriLoginTimeout = 8 * time.Second
	// donguriPostReserve は投稿期限のうちログインには決して
	// 使わへん部分やで。遅いログインは投稿を警備員○へ劣化させる
	// ことはできても、期限で失敗させることは決してできんのやで。
	donguriPostReserve = 3 * time.Second
)

var (
	// errDonguriLogin は login() が返す唯一のエラーやで。
	// トランスポートエラーやレスポンスボディに含まれる URL・メール
	// アドレス等がログやエラー表示へ漏れへんよう静的にしとるんや。
	errDonguriLogin            = errors.New("donguri login did not yield an acorn cookie")
	errDonguriBudgetOrCanceled = errors.New("donguri: caller canceled or insufficient budget")
)

// DonguriConfig は運営者のどんぐり設定を運ぶんやで。pkg/config が
// 環境変数から取得するんや。Email+Password が自動ログインフローを
// 有効にするんや。Acorn は、運営者がブラウザからコピーした acorn
// cookie 値を直接提供するんや（手動ログイン）。両方設定されたら
// 手動 acorn が優先や。手動 acorn が枯れたと分かったら、その後は
// 自動ログインへ落ちるんやで（認証情報が無かったら警備員○投稿へ
// 劣化するんや）。LoginURL は DefaultDonguriLoginURL を上書き
// するんやで。
type DonguriConfig struct {
	Email    string
	Password string
	Acorn    string
	LoginURL string
}

// Donguri は投稿サービス向けのどんぐりセッションプロバイダやで。
// 認証情報もそれらが生む acorn もメモリ上にだけ置き、cookie jar には
// 永続化せえへん。ログイン失敗時は未登録の警備員○投稿へ劣化させる。
// ゼロ値は使えへんのや。NewDonguri で構築してや。
type Donguri struct {
	authSession

	email     string
	password  string
	static    string // 手動ログインの acorn 値や
	loginURL  string
	userAgent string

	client *http.Client // nil やったらデフォルトクライアントやで

	staticDead bool // 手動 acorn が枯れたと分かった印や
}

// NewDonguri はプロバイダを構築するんやで。設定がセッションを
// 生めんかったら nil を返すんや（手動 acorn が無くて、認証情報が
// 両方揃っとらん場合や）。呼び出し側は nil を「どんぐりオフ」
// として扱うんやで。何も設定されとらん場合の状態も同じや。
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

// knownAcorn は、今分かっとる警備員●の acorn 値を返すんやで。
// ログインは試行せんのや。旧方式（jar へ仕込む形）の時代に
// jar へ残った● acorn を掃除するために、照合用に使うんやで
// （post.go の scrubLegacyPlantedAcorn を見てや）。手動 acorn が
// 生きとったらそれ、無かったらキャッシュ済みの自動ログイン分や。
// どっちも無かったら空やで。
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

// session は現在の acorn 値を返すんやで。無い場合かキャッシュした
// もんが古くなっとったら、まずログインするんや。ok は今まさに
// 利用できるセッションが無い場合に false や（ログインが失敗したか、
// 試行がペーシングされとる場合や）。呼び出し側はその場合、
// 警備員●セッションなしで投稿するんやで。どんぐり対応前と
// まったく一緒や。手動 acorn はログインが要らへんし、両方
// 設定されたら手動が優先や。手動 acorn が枯れたと分かったら
// （invalidate を見てや）もう提示せんのやで。枯れた cookie を
// 送り続けたらエラーが続くからな。その後は自動ログインへ
// 落ちるんや。認証情報が無かったら、運営者が環境変数を
// 貼り直して再起動するまで、警備員○投稿へ劣化するんや。
func (d *Donguri) session(ctx context.Context) (acorn string, ok bool) {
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
	}, d.login, errDonguriBudgetOrCanceled, "post donguri: ログインに失敗したわ。警備員●セッションなしで投稿するで")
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
// やり取りを1回やって、それが生む acorn 値を返すんやで。やり取りは
// JDim（src/loginacorn.cpp）が本番サービスに対して実装しとる
// やり方やで。
//
//   - ログインエンドポイント（DefaultDonguriLoginURL）へ POST するんや。
//     Origin と Referer はどんぐりベースのものやで。
//   - ボディは "email=<mail>&pass=<password>" の2パラメータだけや。
//     QueryEscape は空白を '+' にする application/x-www-form-urlencoded
//     形式やで（JDim の url_encode_plus と同じや）。
//   - リダイレクトは追わへんのや。成功は HTTP 302 で、Set-Cookie に
//     acorn が含まれる形や。失敗時は 302 以外が返る（本文形式は
//     未確認やから、本文は一切解析せんのやで）。302 やのに acorn が
//     無い答えも失敗として扱うんや。
//
// 失敗は全部 ― トランスポート、ステータス、acorn を含まん答えや ―
// errDonguriLogin として報告するんや。リクエストやレスポンスの
// 部分は一切添付せんのやで。
//
// 2つのガードが構築自体でやり取りを安全に保つんやで。認証情報は
// 非ループバックホストへの平文接続では決して POST せんのや
// （DONGURI_LOGIN_URL のタイプミスがパスワードを漏らせたらあかん
// からや）。呼び出し側が期限の下で走っとる場合 ― 投稿がそうや ―
// ログインは投稿に自身の予備を残す予算だけを保持するんや。
// それすら利用できんかったら一切試行せんのやで。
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
	// ボディは決して読まへんのや。セッションは Set-Cookie として
	// 届くからな。せやけど排出はするんや。接続が再利用できるようにな。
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

// loginClient はログインやり取り1回向けのクライアントを返すんやで。
// 成功判定は HTTP 302 自体とその Set-Cookie やからリダイレクトは追わへんし、
// cookie jar も付けへん（横切るのは acorn 値だけや）。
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
// （[broken_acorn]）拒否かどうかを返すんやで。提示した acorn が
// 期限切れか無効化されとる場合や。この答えだけがキャッシュ済み
// acorn を無効化するんや。他のエラー（レベル不足とかや）は
// セッションの生死について何も言わへんのやで。文言の形は
// 有志テンプレで知られとる「ERROR: どんぐりが枯れてしまいました。
// [broken_acorn]」や。マーカーの [broken_acorn] を主判定にして、
// 文言だけの形も拾うんやで。
func donguriBroken(page string) bool {
	return strings.Contains(page, "[broken_acorn]") ||
		strings.Contains(page, "どんぐりが枯れ")
}
