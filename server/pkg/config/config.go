package config

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	Addr        string
	DBPath      string
	User        string
	Password    string
	APIPassword string
	DailyLimit  int64
	DumpXML     bool
	// DatCachePath は WebUI ビューア向けにキャッシュした DAT
	// 本文を保持する別建ての SQLite ファイル。DBPath とは
	// 別にしているため、同期データベースは毎日のバックアップに
	// 収まる小ささのまま維持される。
	DatCachePath string
	// ThumbCachePath は画像サムネイル中継のキャッシュを保持する
	// 別建ての SQLite ファイル (WishList 13)。DAT キャッシュと
	// 同じく使い捨てで、同期 DB のバックアップには含めない。
	ThumbCachePath string
	// PostCookiePath は投稿モジュールのホストごとの cookie を
	// 保持する JSON ファイル (サーバー自身の未登録 5ch セッション)。
	// デフォルトは同期 DB のディレクトリのため DB の永続ボリュームを
	// 共有するが、あえて DB の中には入れていない:
	// 投稿の状態は投稿モジュールだけのもので、同期ストアに
	// 絡ませないため。
	PostCookiePath string
	// Uplift* は投稿モジュール向けの任意の UPLIFT (5ch 有料会員)
	// 設定。読み取り元は環境だけが唯一の場所: 認証情報は
	// 設定 DB にも設定画面にも絶対に渡さず、これらが
	// 生むセッションは投稿 cookie jar の中に保持される。
	// 四つとも任意; 何も設定しなければ、投稿は統合が
	// 存在する前とまったく同じに振る舞う。
	UpliftEmail    string // UPLIFT_EMAIL: アカウントのメールアドレス
	UpliftPassword string // UPLIFT_PASSWORD: アカウントのパスワード
	UpliftSID      string // UPLIFT_SID: 直接渡されるセッション id (ログインなし)
	UpliftLoginURL string // UPLIFT_LOGIN_URL: ログインエンドポイントを上書き
	// Donguri* は投稿モジュール向けの任意のどんぐり (警備員●)
	// 設定 (WishList 12)。UPLIFT と同じく読み取り元は環境だけが
	// 唯一の場所: 認証情報は設定 DB にも設定画面にも絶対に
	// 渡さず、これらが生む acorn は投稿 cookie jar の
	// 中に保持される。四つとも任意; 何も設定しなければ、
	// 投稿は未登録の警備員○のまま。
	DonguriEmail    string // DONGURI_EMAIL: 警備員●の Gmail アドレス
	DonguriPassword string // DONGURI_PASSWORD: 警備員●のパスワード
	DonguriAcorn    string // DONGURI_ACORN: ブラウザからコピーした acorn 値 (手動ログイン、ログインなし)
	DonguriLoginURL string // DONGURI_LOGIN_URL: ログインエンドポイントを上書き
	// LLM* は AI 要約（未読分）向けの OpenAI 互換 LLM 接続設定。
	// UPLIFT / どんぐりと同じく環境だけが唯一の読み取り元:
	// API キーは設定 DB にも設定画面にも絶対に渡さない。
	// LLM_BASE_URL が空なら要約機能自体が無効（導線なし）になる。
	LLMBaseURL string // LLM_BASE_URL: OpenAI 互換 API のベース URL（例: http://localhost:8080/v1）
	LLMAPIKey  string // LLM_API_KEY: API キー（不要なローカル LLM では空でよい）
	LLMModel   string // LLM_MODEL: 使用するモデル名

	// EnvAccounts は環境変数で定義された特権アカウント一覧
	// （先頭が主ペア MONASYNC_USER のスーパー管理者、続いて MONASYNC_ADMIN1..99 の管理者）。
	// 認証・特権判定・ユーザー名利用可否チェック・起動時警告はここを単一の正本とする。
	EnvAccounts []EnvAccount
	// ReservedUsernames は MONASYNC_RESERVED_USERNAMES（カンマ区切り）で追加された予約語。
	ReservedUsernames []string
	// SMTP* / MailFrom はサインアップ・パスワード再設定・メールアドレス変更用の
	// SMTP 送信設定。すべて任意で、MONASYNC_SMTP_USER と MONASYNC_SMTP_PASSWORD の
	// 両方が非空のときだけ有効になる。資格情報は DB・設定画面へは入れない。
	SMTPHost     string // MONASYNC_SMTP_HOST（既定: smtp.gmail.com）
	SMTPPort     int    // MONASYNC_SMTP_PORT（既定: 587）
	SMTPUser     string // MONASYNC_SMTP_USER
	SMTPPassword string // MONASYNC_SMTP_PASSWORD
	MailFrom     string // MONASYNC_MAIL_FROM（既定: MONASYNC_SMTP_USER）
	// DBMasterKey は保存データ暗号化用の 256-bit（32 バイト）マスター鍵。
	// MONASYNC_DB_KEY または MONASYNC_DB_KEY_FILE から読み込む（どちらも未設定なら nil＝平文動作）。
	// 資格情報と同じく環境または鍵ファイルだけが唯一の読み取り元であり、DB・設定画面・ログには出さない。
	DBMasterKey []byte
	// PublicMode は外部公開モード（VPS 等での公開運用）かどうかを示す。
	// true のとき、スレッド追加画面の注意書き表示や、ローカル運用向けの .env 案内文・ソース表記を外部公開向けに切り替える。
	PublicMode bool
	// ContactEmail は About ページに表示する問い合わせ先メールアドレス。
	// 環境変数 MONASYNC_CONTACT_EMAIL で設定し、未設定なら表示しない。
	ContactEmail string
	// TrustProxy はリバースプロキシ配下で X-Forwarded-For を信頼するかどうかを示す。
	// 既定は false。true のときも、接続元 RemoteAddr がループバックまたはプライベートアドレス（RFC 1918 / IPv6 ULA）の場合に限り X-Forwarded-For を採用する。
	TrustProxy bool
	// Warnings は設定読み込み時に検出した起動時警告メッセージ一覧。
	Warnings []string
}

// EnvAccount は環境変数で定義されるスーパー管理者／管理者の 1 組。
type EnvAccount struct {
	Username     string
	Password     string
	APIPassword  string
	IsSuperAdmin bool
}

// BuiltinReservedUsernames は DB ユーザーとして登録を禁じる組み込み予約語 10 語。
// 日本語の 3 語は現行の ASCII 形式チェックで先に弾かれるが、将来の非 ASCII 解禁に
// 備えてリストに含めている。追加は MONASYNC_RESERVED_USERNAMES で行う方針。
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

// UpliftSettings はユーザー1人分の UPLIFT 設定 (WishList 06)。
type UpliftSettings struct {
	Email    string
	Password string
	SID      string
	LoginURL string
}

// DonguriSettings はユーザー1人分のどんぐり設定 (WishList 12)。
type DonguriSettings struct {
	Email    string
	Password string
	Acorn    string
	LoginURL string
}

// usernamePattern は MONASYNC_USER の文字種制限。ユーザー名は
// cookie jar のファイル名と環境変数接尾辞に使うため、
// store.ValidUsername と同じ形に保つこと。
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

// ValidUsername はユーザー名として使える形かどうかを返す。
// ユーザー作成時 (管理画面) と環境変数パース時の両方で使う単一定義。
func ValidUsername(username string) bool {
	return usernamePattern.MatchString(username)
}

// EnvSuffix はユーザー名を環境変数接尾辞の形に変換する:
// 大文字化して、環境変数名に使えない "-" は "_" に替える
// (UPLIFT_EMAIL_<USERNAME> 形式)。注意: "a-b" と "a_b" は
// 同じ接尾辞になるため、そのような組はユーザー作成時に
// store 側で拒否される (資格情報が混ざるため)。
func EnvSuffix(username string) string {
	return strings.ReplaceAll(strings.ToUpper(username), "-", "_")
}

// AllEnvAccounts は有効な環境変数アカウント（主ペア＋連番ペア）を返す。
// テスト等で Config を構造体リテラルから組み立てた場合（EnvAccounts 未設定）でも、
// User / Password が入っていれば主ペア 1 件として返す。
func (c Config) AllEnvAccounts() []EnvAccount {
	if len(c.EnvAccounts) > 0 {
		return c.EnvAccounts
	}
	if c.User != "" && c.Password != "" {
		return []EnvAccount{{
			Username:     c.User,
			Password:     c.Password,
			APIPassword:  c.APIPassword,
			IsSuperAdmin: true,
		}}
	}
	return nil
}

// EnvAccountByUsername は username に完全一致する環境変数アカウントを返す。
func (c Config) EnvAccountByUsername(username string) (EnvAccount, bool) {
	if username == "" {
		return EnvAccount{}, false
	}
	for _, acc := range c.AllEnvAccounts() {
		if acc.Username == username {
			return acc, true
		}
	}
	return EnvAccount{}, false
}

// IsEnvAccount は username が環境変数アカウント（スーパー管理者・管理者）と
// 完全一致するかどうかを返す。特権判定の単一基準。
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
// 衝突するかどうかを返す。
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

// VerifyEnvAccount は環境変数アカウント一覧に対して定数時間比較で Web ログイン認証を行う。
// 後方互換のため VerifyEnvLoginAccount へ委譲する。
func (c Config) VerifyEnvAccount(username, password string) (EnvAccount, bool) {
	return c.VerifyEnvLoginAccount(username, password)
}

// VerifyEnvLoginAccount は環境変数アカウント一覧に対して定数時間比較で Web ログイン用パスワードを照合する。
// APIPassword が設定されていても、ここでは Password のみを受け付ける。
func (c Config) VerifyEnvLoginAccount(username, password string) (EnvAccount, bool) {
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

// VerifyEnvAPIAccount は環境変数アカウント一覧に対して定数時間比較で同期 API 用パスワードを照合する。
// APIPassword が設定済みのアカウントでは APIPassword のみを受け付け、Password でのフォールバックは許可しない。
// APIPassword が未設定のアカウントでは従来どおり Password を受け付ける。
func (c Config) VerifyEnvAPIAccount(username, password string) (EnvAccount, bool) {
	if username == "" {
		return EnvAccount{}, false
	}
	var matched EnvAccount
	found := false
	for _, acc := range c.AllEnvAccounts() {
		expected := acc.Password
		if acc.APIPassword != "" {
			expected = acc.APIPassword
		}
		uOK := subtle.ConstantTimeCompare([]byte(username), []byte(acc.Username)) == 1
		pOK := subtle.ConstantTimeCompare([]byte(password), []byte(expected)) == 1
		if uOK && pOK && !found {
			matched = acc
			found = true
		}
	}
	return matched, found
}

// IsReservedUsername は username が組み込み予約語または MONASYNC_RESERVED_USERNAMES の
// 追加分に正規化後（大文字化・-→_）で完全一致するか返す。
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

// DBEncryptionEnabled は保存データ暗号化用のマスター鍵が設定されているかどうかを返す。
func (c Config) DBEncryptionEnabled() bool {
	return len(c.DBMasterKey) == 32
}

// ParseMasterKey は 256-bit（32 バイト）のマスター鍵文字列を解釈する。
// 64 文字の hex または Base64（標準 / RawStd / URL / RawURL）で 32 バイトになる値のみ受け付ける。
// エラーメッセージには入力値を一切含めない。
func ParseMasterKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("encryption key is empty")
	}
	if len(trimmed) == 64 {
		if b, err := hex.DecodeString(trimmed); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(trimmed); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	return nil, fmt.Errorf("encryption key must be 32 bytes (64 hex chars or base64)")
}

// LoadDBKeyFromEnv は MONASYNC_DB_KEY または MONASYNC_DB_KEY_FILE から 32 バイトのマスター鍵を読み込む。
// どちらも未設定なら (nil, nil) を返す（平文動作）。両方同時指定・ファイル読込失敗・形式不正はエラー。
func LoadDBKeyFromEnv() ([]byte, error) {
	rawKey := strings.TrimSpace(os.Getenv("MONASYNC_DB_KEY"))
	keyFile := strings.TrimSpace(os.Getenv("MONASYNC_DB_KEY_FILE"))
	if rawKey != "" && keyFile != "" {
		return nil, fmt.Errorf("MONASYNC_DB_KEY and MONASYNC_DB_KEY_FILE cannot both be set")
	}
	if keyFile != "" {
		data, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, fmt.Errorf("read MONASYNC_DB_KEY_FILE: %w", err)
		}
		rawKey = strings.TrimSpace(string(data))
		if rawKey == "" {
			return nil, fmt.Errorf("MONASYNC_DB_KEY_FILE is empty")
		}
	}
	if rawKey == "" {
		return nil, nil
	}
	key, err := ParseMasterKey(rawKey)
	if err != nil {
		return nil, fmt.Errorf("invalid DB encryption key: %w", err)
	}
	return key, nil
}

// DBConfig は backup サブコマンドなど DB だけを開く用途向けの最小設定。
type DBConfig struct {
	DBPath      string
	DBMasterKey []byte
}

// LoadDBConfig は .env を読み込んだ上で DB パスと暗号化鍵だけを取得する。
// MONASYNC_USER / MONASYNC_PASSWORD が無くても動作する。
func LoadDBConfig() (DBConfig, error) {
	_ = godotenv.Load()
	key, err := LoadDBKeyFromEnv()
	if err != nil {
		return DBConfig{}, err
	}
	return DBConfig{
		DBPath:      valueOrDefault("MONASYNC_DB_PATH", filepath.Join("data", "monasync.db")),
		DBMasterKey: key,
	}, nil
}

// SMTPEnabled は SMTP 送信設定が有効かどうかを返す。
// MONASYNC_SMTP_USER と MONASYNC_SMTP_PASSWORD の両方が非空で、ホスト・ポートが
// 有効なときだけ true を返す。
func (c Config) SMTPEnabled() bool {
	return c.SMTPUser != "" && c.SMTPPassword != "" && c.SMTPHost != "" && c.SMTPPort > 0
}

// UpliftFor は username 向けの UPLIFT 設定を環境から読む
// (WishList 06: 投稿資格情報はユーザー別・環境変数接尾辞方式)。
// 接尾辞付き (UPLIFT_EMAIL_<USERNAME> 等) が1つでも設定されていれば
// そちらを丸ごと使う。何も無く username が現在のユーザー
// (MONASYNC_USER) の場合は、接尾辞なしの従来設定へフォール
// バックする — 既存の .env がそのまま効くようにするため。
// それ以外のユーザーは未設定 (UPLIFT 無効)。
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

// DonguriFor は username 向けのどんぐり設定を環境から読む
// (WishList 12: 投稿資格情報はユーザー別・環境変数接尾辞方式)。
// UpliftFor と同じ規則: 接尾辞付き (DONGURI_EMAIL_<USERNAME> 等)
// が1つでも設定されていればそちらを丸ごと使う。何も無く
// username が現在のユーザー (MONASYNC_USER) の場合は、接尾辞なしの
// 従来設定へフォールバックする。それ以外のユーザーは未設定
// (どんぐり無効、警備員○投稿)。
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
// 場所を返す (WishList 06: jar はユーザー別)。従来の
// post_cookies.json と同じディレクトリに
// post_cookies_<username>.json と置く。username は
// ValidUsername の形を前提とする (呼び出し側で検証済み)。
func (c Config) PostCookiePathFor(username string) string {
	return filepath.Join(filepath.Dir(c.PostCookiePath), "post_cookies_"+username+".json")
}

func Load() (Config, error) {
	// .env ファイルを読み込む（ファイルがない場合は無視）
	_ = godotenv.Load()

	cfg := Config{
		Addr:        valueOrDefault("MONASYNC_ADDR", ":8081"),
		DBPath:      valueOrDefault("MONASYNC_DB_PATH", filepath.Join("data", "monasync.db")),
		User:        os.Getenv("MONASYNC_USER"),
		Password:    os.Getenv("MONASYNC_PASSWORD"),
		APIPassword: os.Getenv("MONASYNC_API_PASSWORD"),
		DailyLimit:  999,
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

	// 環境変数アカウントを一覧へ集約する（先頭は主ペアのスーパー管理者）。
	cfg.EnvAccounts = []EnvAccount{
		{Username: cfg.User, Password: cfg.Password, APIPassword: cfg.APIPassword, IsSuperAdmin: true},
	}
	if cfg.APIPassword != "" && cfg.APIPassword == cfg.Password {
		cfg.Warnings = append(cfg.Warnings,
			"警告: MONASYNC_API_PASSWORD が MONASYNC_PASSWORD と同じ値のため、パスワード分離の効果がない")
	}
	seenEnvKeys := map[string]string{
		EnvSuffix(cfg.User): cfg.User,
	}
	var activeAdmins [100]bool
	for i := 1; i <= 99; i++ {
		userKey := fmt.Sprintf("MONASYNC_ADMIN%d_USER", i)
		passKey := fmt.Sprintf("MONASYNC_ADMIN%d_PASSWORD", i)
		apiPassKey := fmt.Sprintf("MONASYNC_ADMIN%d_API_PASSWORD", i)
		u := os.Getenv(userKey)
		p := os.Getenv(passKey)
		apiPass := os.Getenv(apiPassKey)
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
		activeAdmins[i] = true
		if apiPass != "" && apiPass == p {
			cfg.Warnings = append(cfg.Warnings,
				fmt.Sprintf("警告: %s が %s と同じ値のため、パスワード分離の効果がない", apiPassKey, passKey))
		}
		cfg.EnvAccounts = append(cfg.EnvAccounts, EnvAccount{
			Username:     u,
			Password:     p,
			APIPassword:  apiPass,
			IsSuperAdmin: false,
		})
	}
	for i := 1; i <= 99; i++ {
		if !activeAdmins[i] && os.Getenv(fmt.Sprintf("MONASYNC_ADMIN%d_API_PASSWORD", i)) != "" {
			cfg.Warnings = append(cfg.Warnings,
				fmt.Sprintf("警告: MONASYNC_ADMIN%d_API_PASSWORD が設定されているが、対応する有効な管理者アカウントがないため無視した", i))
		}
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

	dbKey, err := LoadDBKeyFromEnv()
	if err != nil {
		return Config{}, err
	}
	cfg.DBMasterKey = dbKey

	rawPublicOrig := strings.TrimSpace(os.Getenv("MONASYNC_PUBLIC_MODE"))
	switch strings.ToLower(rawPublicOrig) {
	case "", "0", "false":
		cfg.PublicMode = false
	case "1", "true":
		cfg.PublicMode = true
	default:
		cfg.PublicMode = false
		cfg.Warnings = append(cfg.Warnings,
			fmt.Sprintf("警告: MONASYNC_PUBLIC_MODE (%q) が不正なため通常モード（false）として扱う", rawPublicOrig))
	}

	cfg.ContactEmail = strings.TrimSpace(os.Getenv("MONASYNC_CONTACT_EMAIL"))

	rawTrustProxy := strings.TrimSpace(os.Getenv("MONASYNC_TRUST_PROXY"))
	switch strings.ToLower(rawTrustProxy) {
	case "", "0", "false":
		cfg.TrustProxy = false
	case "1", "true":
		cfg.TrustProxy = true
	default:
		cfg.TrustProxy = false
		cfg.Warnings = append(cfg.Warnings,
			fmt.Sprintf("警告: MONASYNC_TRUST_PROXY (%q) が不正なため無効（false）として扱う", rawTrustProxy))
	}

	return cfg, nil
}

func valueOrDefault(key string, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
