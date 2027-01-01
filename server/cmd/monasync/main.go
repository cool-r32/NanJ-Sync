package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/romtenma/monasync/pkg/app"
	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/dbopen"
	"github.com/romtenma/monasync/pkg/llm"
	"github.com/romtenma/monasync/pkg/mailer"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/thumb"
)

// version はリリースバージョン。CHANGELOG.md と対応させる。
// UA は互換性のため変えない (NanJSync/1.0 固定)。起動ログに出すだけ。
const version = app.Version

func main() {
	if len(os.Args) > 1 && os.Args[1] == "backup" {
		if err := runBackup(context.Background(), os.Args[2:], os.Stderr); err != nil {
			log.Fatalf("バックアップあかんかったわ: %v", err)
		}
		return
	}

	dumpXML := flag.Bool("dump-xml", false, "log sync request/response XML")
	flag.Parse()
	log.Printf("なんJ Sync v%s 起動するで", version)

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("設定の読み込みあかんかったわ: %v", err)
	}
	cfg.DumpXML = *dumpXML

	if cfg.DBEncryptionEnabled() {
		log.Printf("db: 保存データの暗号化が有効やで（鍵は環境変数または鍵ファイルから来とるわ）")
	}

	st, err := store.OpenWithKey(cfg.DBPath, cfg.DBMasterKey)
	if err != nil {
		log.Fatalf("ストア開けんかったわ: %v", err)
	}
	defer st.Close()

	// 旧形式の全体設定（settings_legacy）が残っている場合だけ主ペアのユーザーへ割り当てる。
	// 環境変数アカウントは DB には作らない（決定）。
	if err := st.BootstrapLegacyAdmin(context.Background(), cfg.User, cfg.Password); err != nil {
		log.Fatalf("旧設定の移行あかんかったわ: %v", err)
	}

	migrateLegacyPostCookieJar(cfg)

	server, closeDat := newServerWithOptionalDat(cfg, st)
	if closeDat != nil {
		defer closeDat()
	}
	server.LogStartupWarnings(context.Background())
	if closeThumb := attachOptionalThumbService(cfg, server); closeThumb != nil {
		defer closeThumb()
	}
	attachOptionalLLMService(cfg, server)
	attachOptionalMailService(cfg, server)
	server.SetPosterFactory(buildPosterFactory(cfg))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := server.ListenAndServe(ctx); err != nil {
		log.Fatalf("サーバーエラーやわ: %v", err)
	}
}

// migrateLegacyPostCookieJar は投稿 cookie jar がユーザー別になった
// 際の引き継ぎ (WishList 06)。従来の post_cookies.json が残っていたら、
// 現在のユーザーの jar (post_cookies_<username>.json) へリネームする。
// 先が既にあれば触らない (そちらが正)。
func migrateLegacyPostCookieJar(cfg config.Config) {
	legacyJar := cfg.PostCookiePath
	userJar := cfg.PostCookiePathFor(cfg.User)
	if legacyJar == userJar {
		return
	}
	if _, err := os.Stat(userJar); os.IsNotExist(err) {
		if err := os.Rename(legacyJar, userJar); err == nil {
			log.Printf("投稿 cookie jar をユーザー別ファイルへ移したで (%s)", userJar)
		}
	}
}

// newServerWithOptionalDat は DAT キャッシュを開いて Server を組み立てる。
// DAT キャッシュは使い捨て（いつでも取り直せる）のため、開くのに
// 失敗しても同期サーバーまで道連れにしてはならない: 警告だけログに残して、
// スレッドビューアなしで起動する。
func newServerWithOptionalDat(cfg config.Config, st *store.Store) (*app.Server, func()) {
	var datKey []byte
	if cfg.DBEncryptionEnabled() {
		var derr error
		datKey, derr = dbopen.DeriveKey(cfg.DBMasterKey, dbopen.InfoDatCacheDB)
		if derr != nil {
			log.Printf("警告やで: dat キャッシュ暗号化鍵の派生に失敗したわ (%v); スレッドビューアは無効や", derr)
			return app.New(cfg, st), nil
		}
	}
	datCache, err := dat.OpenCacheWithKey(cfg.DatCachePath, datKey)
	if err != nil {
		log.Printf("警告やで: dat キャッシュ使えへんわ (%v); スレッドビューアは無効や", err)
		return app.New(cfg, st), nil
	}
	datService := dat.NewService(datCache)
	// BBS メニューの場所はユーザーごとの設定 (WishList 06)。
	// メニューブラウザがリクエストユーザーの設定値を渡す形に
	// なっているため、ここでの配線はない。板移転の
	// 解決はデフォルトメニュー固定。
	return app.NewWithDat(cfg, st, datService), func() { _ = datCache.Close() }
}

// attachOptionalThumbService は画像サムネイル中継を配線する (WishList 13)。
// キャッシュは使い捨てのため、開くのに失敗しても警告だけログに残して、
// サムネイルなしで起動する。
func attachOptionalThumbService(cfg config.Config, server *app.Server) func() {
	var thumbKey []byte
	if cfg.DBEncryptionEnabled() {
		var derr error
		thumbKey, derr = dbopen.DeriveKey(cfg.DBMasterKey, dbopen.InfoThumbCacheDB)
		if derr != nil {
			log.Printf("警告やで: サムネイルキャッシュ暗号化鍵の派生に失敗したわ (%v); サムネイルは無効や", derr)
			return nil
		}
	}
	thumbService, err := thumb.OpenWithKey(cfg.ThumbCachePath, thumbKey)
	if err != nil {
		log.Printf("警告やで: サムネイルキャッシュ使えへんわ (%v); サムネイルは無効や", err)
		return nil
	}
	server.SetThumbService(thumbService)
	return func() { _ = thumbService.Close() }
}

// attachOptionalLLMService は環境変数 LLM_BASE_URL が設定されているときだけ
// AI 要約（未読分）を有効にする。設定ミスでも同期サーバー本体は止めず警告止まり
// （API キーや生 URL はログに出さない）。
func attachOptionalLLMService(cfg config.Config, server *app.Server) {
	if cfg.LLMBaseURL == "" {
		return
	}
	llmClient, err := llm.NewClient(llm.Config{
		BaseURL: cfg.LLMBaseURL,
		APIKey:  cfg.LLMAPIKey,
		Model:   cfg.LLMModel,
	})
	if err != nil {
		log.Printf("警告やで: AI 要約の LLM 設定が不正やから無効にするで")
		return
	}
	if llmClient != nil {
		server.SetLLMService(llmClient)
		log.Printf("llm: AI 要約機能有効やで (設定は環境変数から来とるわ)")
	}
}

// attachOptionalMailService は SMTP 設定が揃っているときだけメール送信基盤を有効にする。
// 未設定や設定ミスでもサーバー本体は止めない（資格情報はログに出さない）。
func attachOptionalMailService(cfg config.Config, server *app.Server) {
	if !cfg.SMTPEnabled() {
		return
	}
	sender, err := mailer.NewSMTPSender(mailer.SMTPConfig{
		Host:     cfg.SMTPHost,
		Port:     cfg.SMTPPort,
		User:     cfg.SMTPUser,
		Password: cfg.SMTPPassword,
		From:     cfg.MailFrom,
	})
	if err != nil {
		log.Printf("警告やで: SMTP 設定が不正なためメール送信機能を無効にしたで")
		return
	}
	server.SetMailSender(sender)
	log.Printf("mailer: メール送信機能有効やで (設定は環境変数から来とるわ)")
}

// buildPosterFactory はユーザーごとの書き込みサービス生成関数を作る。
// .env の管理者アカウントのみ従来の暗号化/平文 cookie jar と .env の UPLIFT・どんぐり
// 資格情報を使う。一般 DB ユーザーは解禁後も永続 jar や .env サフィックス資格情報を
// 一切使わず、メモリ専用の中継サービスを返す。
func buildPosterFactory(cfg config.Config) func(username string) (*post.Service, error) {
	return func(username string) (*post.Service, error) {
		if !cfg.IsEnvAccount(username) {
			return post.NewEphemeralService(), nil
		}
		var postService *post.Service
		var err error
		if cfg.DBEncryptionEnabled() {
			normUser := config.EnvSuffix(username)
			jarKey, derr := dbopen.DeriveKey(cfg.DBMasterKey, dbopen.JarInfo(normUser))
			if derr != nil {
				return nil, derr
			}
			postService, err = post.NewServiceWithCrypto(cfg.PostCookiePathFor(username), jarKey, normUser)
		} else {
			postService, err = post.NewService(cfg.PostCookiePathFor(username))
		}
		if err != nil {
			return nil, err
		}
		attachOptionalUplift(cfg, username, postService)
		attachOptionalDonguri(cfg, username, postService)
		return postService, nil
	}
}

// attachOptionalUplift は UPLIFT 会員セッションを環境設定から配線する。
// ユーザー別の接尾辞付き設定 (UPLIFT_EMAIL_<USERNAME> 等) が優先で、
// 現在のユーザーは接尾辞なしの従来設定へフォールバックする。
// 設定が揃っていなければ警告止まりで、投稿は未登録のまま続く。
func attachOptionalUplift(cfg config.Config, username string, postService *post.Service) {
	settings := cfg.UpliftFor(username)
	if uplift := post.NewUplift(post.UpliftConfig{
		Email:    settings.Email,
		Password: settings.Password,
		SID:      settings.SID,
		LoginURL: settings.LoginURL,
	}); uplift != nil {
		postService.SetUplift(uplift)
		log.Printf("uplift: 会員セッション有効やで (ユーザー %s、認証情報は環境変数から来とるわ)", username)
	} else if settings.Email != "" || settings.Password != "" ||
		settings.SID != "" || settings.LoginURL != "" {
		log.Printf("警告やで: UPLIFT の設定が足りてへんわ (ユーザー %s。UPLIFT_SID か、UPLIFT_EMAIL と UPLIFT_PASSWORD の両方を設定せえ); uplift は無効や", username)
	}
}

// attachOptionalDonguri はどんぐり警備員●を環境設定から配線する (WishList 12)。
// ユーザー別の接尾辞付き設定 (DONGURI_EMAIL_<USERNAME> 等) が優先で、
// 現在のユーザーは接尾辞なしの従来設定へフォールバックする。
// 自動ログイン (メール+パスワード) と手動ログイン (acorn 値の直接指定) の両方に
// 対応する。設定が揃っていなければ警告止まりで、投稿は未登録の警備員○のまま続く。
func attachOptionalDonguri(cfg config.Config, username string, postService *post.Service) {
	donguriSettings := cfg.DonguriFor(username)
	if donguri := post.NewDonguri(post.DonguriConfig{
		Email:    donguriSettings.Email,
		Password: donguriSettings.Password,
		Acorn:    donguriSettings.Acorn,
		LoginURL: donguriSettings.LoginURL,
	}); donguri != nil {
		postService.SetDonguri(donguri)
		log.Printf("donguri: 警備員●セッション有効やで (ユーザー %s、認証情報は環境変数から来とるわ)", username)
	} else if donguriSettings.Email != "" || donguriSettings.Password != "" ||
		donguriSettings.Acorn != "" || donguriSettings.LoginURL != "" {
		log.Printf("警告やで: どんぐりの設定が足りてへんわ (ユーザー %s。DONGURI_ACORN か、DONGURI_EMAIL と DONGURI_PASSWORD の両方を設定せえ); donguri は無効や", username)
	}
}
