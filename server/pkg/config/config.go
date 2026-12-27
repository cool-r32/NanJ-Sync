package config

import (
	"crypto/subtle"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	Addr       string
	DBPath     string
	User       string
	Password   string
	DailyLimit int64
	DumpXML    bool
	// DatCachePath は WebUI ビューア向けにキャッシュした DAT
	// 本文を抱えとる別建ての SQLite ファイルや。DBPath とは
	// 別にしとるから、同期データベースは毎日のバックアップに
	// 収まる小ささのままやで。
	DatCachePath string
	// ThumbCachePath は画像サムネイル中継のキャッシュを抱えとる
	// 別建ての SQLite ファイルや (WishList 13)。DAT キャッシュと
	// 同じく使い捨てで、同期 DB のバックアップには含めへんで。
	ThumbCachePath string
	// PostCookiePath は投稿モジュールのホストごとの cookie を
	// 抱えとる JSON ファイルや (サーバー自身の未登録 5ch セッションや)。
	// デフォルトは同期 DB のディレクトリやから DB の永続ボリュームを
	// 共有するんやけど、わざわざ DB の中には入れとらんのや:
	// 投稿の状態は投稿モジュールだけのもんで、同期ストアに
	// 絡ませたらあかんのやで。
	PostCookiePath string
	// Uplift* は投稿モジュール向けの任意の UPLIFT (5ch 有料会員)
	// 設定や。読み取り元は環境だけが唯一の場所やねん: 認証情報は
	// 設定 DB にも設定画面にも絶対届いたらあかんし、そいつらが
	// 生むセッションは投稿 cookie jar の中に住んどるんや。
	// 四つとも任意や; 何も設定せんかったら、投稿は統合が
	// 存在する前とまったく同じに振る舞うんやで。
	UpliftEmail    string // UPLIFT_EMAIL: アカウントのメールアドレスや
	UpliftPassword string // UPLIFT_PASSWORD: アカウントのパスワードや
	UpliftSID      string // UPLIFT_SID: 直接渡されるセッション id や (ログインなしや)
	UpliftLoginURL string // UPLIFT_LOGIN_URL: ログインエンドポイントを上書きするんや
	// Donguri* は投稿モジュール向けの任意のどんぐり (警備員●)
	// 設定や (WishList 12)。UPLIFT と同じく読み取り元は環境だけが
	// 唯一の場所やねん: 認証情報は設定 DB にも設定画面にも絶対
	// 届いたらあかんし、そいつらが生む acorn は投稿 cookie jar の
	// 中に住んどるんや。四つとも任意や; 何も設定せんかったら、
	// 投稿は未登録の警備員○のままやで。
	DonguriEmail    string // DONGURI_EMAIL: 警備員●の Gmail アドレスや
	DonguriPassword string // DONGURI_PASSWORD: 警備員●のパスワードや
	DonguriAcorn    string // DONGURI_ACORN: ブラウザからコピーした acorn 値や (手動ログイン、ログインなしや)
	DonguriLoginURL string // DONGURI_LOGIN_URL: ログインエンドポイントを上書きするんや
	// LLM* は AI 要約（未読分）向けの OpenAI 互換 LLM 接続設定や。
	// UPLIFT / どんぐりと同じく環境だけが唯一の読み取り元や:
	// API キーは設定 DB にも設定画面にも絶対届いたらあかんで。
	// LLM_BASE_URL が空やったら要約機能自体が無効（導線なし）になるで。
	LLMBaseURL string // LLM_BASE_URL: OpenAI 互換 API のベース URL や（例: http://localhost:8080/v1）
	LLMAPIKey  string // LLM_API_KEY: API キーや（不要なローカル LLM では空でよい）
	LLMModel   string // LLM_MODEL: 使用するモデル名や

	// EnvAccounts は環境変数で定義された特権アカウント一覧や
	// （先頭が主ペア MONASYNC_USER のスーパー管理者、続いて MONASYNC_ADMIN1..99 の管理者）。
	// 認証・特権判定・ユーザー名利用可否チェック・起動時警告はここを単一の正本とするで。
	EnvAccounts []EnvAccount
	// ReservedUsernames は MONASYNC_RESERVED_USERNAMES（カンマ区切り）で追加された予約語や。
	ReservedUsernames []string
	// SMTP* / MailFrom はサインアップ・パスワード再設定・メールアドレス変更用の
	// SMTP 送信設定や。すべて任意で、MONASYNC_SMTP_USER と MONASYNC_SMTP_PASSWORD の
	// 両方が非空のときだけ有効になるで。資格情報は DB・設定画面へは入れへん。
	SMTPHost     string // MONASYNC_SMTP_HOST（既定: smtp.gmail.com）
	SMTPPort     int    // MONASYNC_SMTP_PORT（既定: 587）
	SMTPUser     string // MONASYNC_SMTP_USER
	SMTPPassword string // MONASYNC_SMTP_PASSWORD
	MailFrom     string // MONASYNC_MAIL_FROM（既定: MONASYNC_SMTP_USER）
	// Warnings は設定読み込み時に検出した起動時警告メッセージ一覧や。
	Warnings []string
}

// EnvAccount は環境変数で定義されるスーパー管理者／管理者の 1 組や。
type EnvAccount struct {
	Username     string
	Password     string
	IsSuperAdmin bool
}

// BuiltinReservedUsernames は DB ユーザーとして登録を禁じる組み込み予約語 10 語や。
// 日本語の 3 語は現行の ASCII 形式チェックで先に弾かれるけど、将来の非 ASCII 解禁に
// 備えてリストに含めとるで。追加は MONASYNC_RESERVED_USERNAMES で行う方針や。
var BuiltinReservedUsernames = []string{
	"admin",
	"administrator",
	"root",
	"system",
	"support",
	"official",
	"nanjsync",
	"管理者",
	"運営",
	"公式",
}

// UpliftSettings はユーザー1人分の UPLIFT 設定や (WishList 06)。
type UpliftSettings struct {
	Email    string
	Password string
	SID      string
	LoginURL string
}

// DonguriSettings はユーザー1人分のどんぐり設定や (WishList 12)。
type DonguriSettings struct {
	Email    string
	Password string
	Acorn    string
	LoginURL string
}

// usernamePattern は MONASYNC_USER の文字種制限や。ユーザー名は
// cookie jar のファイル名と環境変数接尾辞に使うからな。
// store.ValidUsername と同じ形に保つことやで。
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

// ValidUsername はユーザー名として使える形かどうかを返すんや。
// ユーザー作成時 (管理画面) と環境変数パース時の両方で使う単一定義やで。
func ValidUsername(username string) bool {
	return usernamePattern.MatchString(username)
}

// EnvSuffix はユーザー名を環境変数接尾辞の形に落とすんや:
// 大文字化して、環境変数名に使えん "-" は "_" に替えるで
// (UPLIFT_EMAIL_<USERNAME> 形式や)。注意や: "a-b" と "a_b" は
// 同じ接尾辞に潰れるから、そういう組はユーザー作成時に
// store 側で拒否されるんや (資格情報が混ざるで)。
func EnvSuffix(username string) string {
	return strings.ReplaceAll(strings.ToUpper(username), "-", "_")
}

// AllEnvAccounts は有効な環境変数アカウント（主ペア＋連番ペア）を返すで。
// テスト等で Config を構造体リテラルから組み立てた場合（EnvAccounts 未設定）でも、
// User / Password が入っとれば主ペア 1 件として返すんや。
func (c Config) AllEnvAccounts() []EnvAccount {
	if len(c.EnvAccounts) > 0 {
		return c.EnvAccounts
	}
	if c.User != "" && c.Password != "" {
		return []EnvAccount{{Username: c.User, Password: c.Password, IsSuperAdmin: true}}
	}
	return nil
}

// IsEnvAccount は username が環境変数アカウント（スーパー管理者・管理者）と
// 完全一致するかどうかを返すで。特権判定の単一基準や。
func (c Config) IsEnvAccount(username string) bool {
	if username == "" {
		return false
	}
	for _, acc := range c.AllEnvAccounts() {
		if acc.Username == username {
			return true
		}
	}
	return false
}

// CollidesWithEnvAccount は正規化後（大文字化・-→_）に環境変数アカウントと
// 衝突するかどうかを返すで。
func (c Config) CollidesWithEnvAccount(username string) (EnvAccount, bool) {
	if username == "" {
		return EnvAccount{}, false
	}
	key := EnvSuffix(username)
	for _, acc := range c.AllEnvAccounts() {
		if EnvSuffix(acc.Username) == key {
			return acc, true
		}
	}
	return EnvAccount{}, false
}

// VerifyEnvAccount は環境変数アカウント一覧に対して定数時間比較で認証を行うで。
func (c Config) VerifyEnvAccount(username, password string) (EnvAccount, bool) {
	if username == "" {
		return EnvAccount{}, false
	}
	var matched EnvAccount
	found := false
	for _, acc := range c.AllEnvAccounts() {
		uOK := subtle.ConstantTimeCompare([]byte(username), []byte(acc.Username)) == 1
		pOK := subtle.ConstantTimeCompare([]byte(password), []byte(acc.Password)) == 1
		if uOK && pOK && !found {
			matched = acc
			found = true
		}
	}
	return matched, found
}

// IsReservedUsername は username が組み込み予約語または MONASYNC_RESERVED_USERNAMES の
// 追加分に正規化後（大文字化・-→_）で完全一致するか返すで。
func (c Config) IsReservedUsername(username string) bool {
	key := EnvSuffix(username)
	if key == "" {
		return false
	}
	for _, r := range BuiltinReservedUsernames {
		if EnvSuffix(r) == key {
			return true
		}
	}
	for _, r := range c.ReservedUsernames {
		if EnvSuffix(r) == key {
			return true
		}
	}
	return false
}

// SMTPEnabled は SMTP 送信設定が有効かどうかを返すで。
// MONASYNC_SMTP_USER と MONASYNC_SMTP_PASSWORD の両方が非空で、ホスト・ポートが
// 有効なときだけ true を返す。
func (c Config) SMTPEnabled() bool {
	return c.SMTPUser != "" && c.SMTPPassword != "" && c.SMTPHost != "" && c.SMTPPort > 0
}

// UpliftFor は username 向けの UPLIFT 設定を環境から読むんや
// (WishList 06: 投稿資格情報はユーザー別・環境変数接尾辞方式や)。
// 接尾辞付き (UPLIFT_EMAIL_<USERNAME> 等) が1つでも設定されとったら
// そっちを丸ごと使う。何も無くて username が現在のユーザー
// (MONASYNC_USER) やったら、接尾辞なしの従来設定へフォール
// バックする — 既存の .env がそのまま効くようにやで。
// それ以外のユーザーは未設定 (UPLIFT 無効) や。
func (c Config) UpliftFor(username string) UpliftSettings {
	suffix := "_" + EnvSuffix(username)
	settings := UpliftSettings{
		Email:    os.Getenv("UPLIFT_EMAIL" + suffix),
		Password: os.Getenv("UPLIFT_PASSWORD" + suffix),
		SID:      os.Getenv("UPLIFT_SID" + suffix),
		LoginURL: os.Getenv("UPLIFT_LOGIN_URL" + suffix),
	}
	if settings != (UpliftSettings{}) {
		return settings
	}
	if username == c.User {
		return UpliftSettings{
			Email:    c.UpliftEmail,
			Password: c.UpliftPassword,
			SID:      c.UpliftSID,
			LoginURL: c.UpliftLoginURL,
		}
	}
	return UpliftSettings{}
}

// DonguriFor は username 向けのどんぐり設定を環境から読むんや
// (WishList 12: 投稿資格情報はユーザー別・環境変数接尾辞方式や)。
// UpliftFor と同じ規則や: 接尾辞付き (DONGURI_EMAIL_<USERNAME> 等)
// が1つでも設定されとったらそっちを丸ごと使う。何も無くて
// username が現在のユーザー (MONASYNC_USER) やったら、接尾辞なしの
// 従来設定へフォールバックする。それ以外のユーザーは未設定
// (どんぐり無効、警備員○投稿) や。
func (c Config) DonguriFor(username string) DonguriSettings {
	suffix := "_" + EnvSuffix(username)
	settings := DonguriSettings{
		Email:    os.Getenv("DONGURI_EMAIL" + suffix),
		Password: os.Getenv("DONGURI_PASSWORD" + suffix),
		Acorn:    os.Getenv("DONGURI_ACORN" + suffix),
		LoginURL: os.Getenv("DONGURI_LOGIN_URL" + suffix),
	}
	if settings != (DonguriSettings{}) {
		return settings
	}
	if username == c.User {
		return DonguriSettings{
			Email:    c.DonguriEmail,
			Password: c.DonguriPassword,
			Acorn:    c.DonguriAcorn,
			LoginURL: c.DonguriLoginURL,
		}
	}
	return DonguriSettings{}
}

// PostCookiePathFor は username 向けの投稿 cookie jar ファイルの
// 場所を返すんや (WishList 06: jar はユーザー別や)。従来の
// post_cookies.json と同じディレクトリに
// post_cookies_<username>.json と置くで。username は
// ValidUsername の形を前提にしとる (呼び出し側で検証済みや)。
func (c Config) PostCookiePathFor(username string) string {
	return filepath.Join(filepath.Dir(c.PostCookiePath), "post_cookies_"+username+".json")
}

func Load() (Config, error) {
	// .env ファイルを読み込むんや（ファイルがあらへん場合は無視やで）
	_ = godotenv.Load()

	cfg := Config{
		Addr:       valueOrDefault("MONASYNC_ADDR", ":8081"),
		DBPath:     valueOrDefault("MONASYNC_DB_PATH", filepath.Join("data", "monasync.db")),
		User:       os.Getenv("MONASYNC_USER"),
		Password:   os.Getenv("MONASYNC_PASSWORD"),
		DailyLimit: 999,
	}

	dbDir := filepath.Dir(cfg.DBPath)
	cfg.DatCachePath = valueOrDefault("MONASYNC_DAT_CACHE_PATH", filepath.Join(dbDir, "dat_cache.db"))
	cfg.ThumbCachePath = valueOrDefault("MONASYNC_THUMB_CACHE_PATH", filepath.Join(dbDir, "thumb_cache.db"))
	cfg.PostCookiePath = valueOrDefault("MONASYNC_POST_COOKIE_PATH", filepath.Join(dbDir, "post_cookies.json"))

	cfg.UpliftEmail = os.Getenv("UPLIFT_EMAIL")
	cfg.UpliftPassword = os.Getenv("UPLIFT_PASSWORD")
	cfg.UpliftSID = os.Getenv("UPLIFT_SID")
	cfg.UpliftLoginURL = os.Getenv("UPLIFT_LOGIN_URL")

	cfg.DonguriEmail = os.Getenv("DONGURI_EMAIL")
	cfg.DonguriPassword = os.Getenv("DONGURI_PASSWORD")
	cfg.DonguriAcorn = os.Getenv("DONGURI_ACORN")
	cfg.DonguriLoginURL = os.Getenv("DONGURI_LOGIN_URL")

	cfg.LLMBaseURL = strings.TrimSpace(os.Getenv("LLM_BASE_URL"))
	cfg.LLMAPIKey = strings.TrimSpace(os.Getenv("LLM_API_KEY"))
	cfg.LLMModel = strings.TrimSpace(os.Getenv("LLM_MODEL"))

	limitValue := os.Getenv("MONASYNC_DAILY_LIMIT")
	if limitValue != "" {
		parsed, err := strconv.ParseInt(limitValue, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("parse sync limit: %w", err)
		}
		cfg.DailyLimit = parsed
	}

	if cfg.User == "" || cfg.Password == "" {
		return Config{}, fmt.Errorf("MONASYNC_USER and MONASYNC_PASSWORD are required")
	}
	if !ValidUsername(cfg.User) {
		return Config{}, fmt.Errorf("MONASYNC_USER %q is not a valid username (letters, digits, _ and -, up to 32 chars, starting with a letter or digit)", cfg.User)
	}

	// 環境変数アカウントを一覧へ集約するで（先頭は主ペアのスーパー管理者）。
	cfg.EnvAccounts = []EnvAccount{
		{Username: cfg.User, Password: cfg.Password, IsSuperAdmin: true},
	}
	seenEnvKeys := map[string]string{
		EnvSuffix(cfg.User): cfg.User,
	}
	for i := 1; i <= 99; i++ {
		userKey := fmt.Sprintf("MONASYNC_ADMIN%d_USER", i)
		passKey := fmt.Sprintf("MONASYNC_ADMIN%d_PASSWORD", i)
		u := os.Getenv(userKey)
		p := os.Getenv(passKey)
		if u == "" && p == "" {
			break
		}
		if u == "" || p == "" {
			cfg.Warnings = append(cfg.Warnings,
				fmt.Sprintf("警告やで: %s / %s の片方しか設定されとらんため無効にしたで", userKey, passKey))
			break
		}
		if !ValidUsername(u) {
			cfg.Warnings = append(cfg.Warnings,
				fmt.Sprintf("警告やで: %s (%q) はユーザー名の形式に合わんため無効にしたで", userKey, u))
			continue
		}
		norm := EnvSuffix(u)
		if other, dup := seenEnvKeys[norm]; dup {
			cfg.Warnings = append(cfg.Warnings,
				fmt.Sprintf("警告やで: %s (%q) は既存の環境変数アカウント %q とユーザー名が重なっとるため無視したで", userKey, u, other))
			continue
		}
		seenEnvKeys[norm] = u
		cfg.EnvAccounts = append(cfg.EnvAccounts, EnvAccount{
			Username:     u,
			Password:     p,
			IsSuperAdmin: false,
		})
	}

	if rawReserved := os.Getenv("MONASYNC_RESERVED_USERNAMES"); rawReserved != "" {
		for _, part := range strings.Split(rawReserved, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				cfg.ReservedUsernames = append(cfg.ReservedUsernames, trimmed)
			}
		}
	}

	cfg.SMTPHost = strings.TrimSpace(valueOrDefault("MONASYNC_SMTP_HOST", "smtp.gmail.com"))
	cfg.SMTPPort = 587
	if rawPort := strings.TrimSpace(os.Getenv("MONASYNC_SMTP_PORT")); rawPort != "" {
		parsedPort, err := strconv.Atoi(rawPort)
		if err != nil || parsedPort < 1 || parsedPort > 65535 {
			cfg.Warnings = append(cfg.Warnings,
				fmt.Sprintf("警告やで: MONASYNC_SMTP_PORT (%q) が不正なためメール送信を無効にしたで", rawPort))
			cfg.SMTPPort = 0
		} else {
			cfg.SMTPPort = parsedPort
		}
	}
	cfg.SMTPUser = strings.TrimSpace(os.Getenv("MONASYNC_SMTP_USER"))
	cfg.SMTPPassword = os.Getenv("MONASYNC_SMTP_PASSWORD")
	cfg.MailFrom = strings.TrimSpace(os.Getenv("MONASYNC_MAIL_FROM"))
	if cfg.MailFrom == "" {
		cfg.MailFrom = cfg.SMTPUser
	}
	if (cfg.SMTPUser != "") != (cfg.SMTPPassword != "") {
		cfg.Warnings = append(cfg.Warnings,
			"警告やで: MONASYNC_SMTP_USER と MONASYNC_SMTP_PASSWORD の片方しか設定されとらんためメール送信を無効にしたで")
	}

	return cfg, nil
}

func valueOrDefault(key string, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
