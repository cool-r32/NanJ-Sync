package config

import (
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

// EnvSuffix はユーザー名を環境変数接尾辞の形に落とすんや:
// 大文字化して、環境変数名に使えん "-" は "_" に替えるで
// (UPLIFT_EMAIL_<USERNAME> 形式や)。注意や: "a-b" と "a_b" は
// 同じ接尾辞に潰れるから、そういう組はユーザー作成時に
// store 側で拒否されるんや (資格情報が混ざるで)。
func EnvSuffix(username string) string {
	return strings.ReplaceAll(strings.ToUpper(username), "-", "_")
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

	cfg.DatCachePath = os.Getenv("MONASYNC_DAT_CACHE_PATH")
	if cfg.DatCachePath == "" {
		cfg.DatCachePath = filepath.Join(filepath.Dir(cfg.DBPath), "dat_cache.db")
	}

	cfg.ThumbCachePath = os.Getenv("MONASYNC_THUMB_CACHE_PATH")
	if cfg.ThumbCachePath == "" {
		cfg.ThumbCachePath = filepath.Join(filepath.Dir(cfg.DBPath), "thumb_cache.db")
	}

	cfg.PostCookiePath = os.Getenv("MONASYNC_POST_COOKIE_PATH")
	if cfg.PostCookiePath == "" {
		cfg.PostCookiePath = filepath.Join(filepath.Dir(cfg.DBPath), "post_cookies.json")
	}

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
	if !usernamePattern.MatchString(cfg.User) {
		return Config{}, fmt.Errorf("MONASYNC_USER %q is not a valid username (letters, digits, _ and -, up to 32 chars, starting with a letter or digit)", cfg.User)
	}

	return cfg, nil
}

func valueOrDefault(key string, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
