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
	"github.com/romtenma/monasync/pkg/llm"
	"github.com/romtenma/monasync/pkg/mailer"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/thumb"
)

// version はリリースバージョンや。CHANGELOG.md と対応させるんやで。
// UA は互換性のため変えへん (NanJSync/1.0 固定)。起動ログに出すだけや。
const version = app.Version

func main() {
	dumpXML := flag.Bool("dump-xml", false, "log sync request/response XML")
	flag.Parse()
	log.Printf("なんJ Sync v%s 起動するで", version)

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("設定の読み込みあかんかったわ: %v", err)
	}
	cfg.DumpXML = *dumpXML

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("ストア開けんかったわ: %v", err)
	}
	defer st.Close()

	// 旧形式の全体設定（settings_legacy）が残っとる場合だけ主ペアのユーザーへ割り当てるで。
	// 環境変数アカウントは DB には作らへん（決定）。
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
// 際の引き継ぎや (WishList 06)。従来の post_cookies.json が残っとったら、
// 現在のユーザーの jar (post_cookies_<username>.json) へリネームするで。
// 先が既にあったら触らへん (そっちが正や)。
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

// newServerWithOptionalDat は DAT キャッシュを開いて Server を組み立てるで。
// DAT キャッシュは使い捨てや（いつでも取り直せるんや）、せやから開くのに
// 失敗しても同期サーバーまで道連れにしたらあかんのや: 警告だけログに残して、
// スレッドビューアなしで起動するんやで。
func newServerWithOptionalDat(cfg config.Config, st *store.Store) (*app.Server, func()) {
	datCache, err := dat.OpenCache(cfg.DatCachePath)
	if err != nil {
		log.Printf("警告やで: dat キャッシュ使えへんわ (%v); スレッドビューアは無効や", err)
		return app.New(cfg, st), nil
	}
	datService := dat.NewService(datCache)
	// BBS メニューの場所はユーザーごとの設定や (WishList 06)。
	// メニューブラウザがリクエストユーザーの設定値を渡す形に
	// なっとるから、ここでの配線はあらへんのや。板移転の
	// 解決はデフォルトメニュー固定やで。
	return app.NewWithDat(cfg, st, datService), func() { _ = datCache.Close() }
}

// attachOptionalThumbService は画像サムネイル中継を配線するで (WishList 13)。
// キャッシュは使い捨てやから、開くのに失敗しても警告だけログに残して、
// サムネイルなしで起動するんやで。
func attachOptionalThumbService(cfg config.Config, server *app.Server) func() {
	thumbService, err := thumb.Open(cfg.ThumbCachePath)
	if err != nil {
		log.Printf("警告やで: サムネイルキャッシュ使えへんわ (%v); サムネイルは無効や", err)
		return nil
	}
	server.SetThumbService(thumbService)
	return func() { _ = thumbService.Close() }
}

// attachOptionalLLMService は環境変数 LLM_BASE_URL が設定されとるときだけ
// AI 要約（未読分）を有効にするで。設定ミスでも同期サーバー本体は止めず警告止まりや
// （API キーや生 URL はログに出さへん）。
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

// attachOptionalMailService は SMTP 設定が揃っとるときだけメール送信基盤を有効にするで。
// 未設定や設定ミスでもサーバー本体は止めへん（資格情報はログに出さへん）。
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

// buildPosterFactory はユーザーごとの書き込みサービス生成関数を作るで
// (WishList 06)。投稿モジュールは読み取りと同期とは独立しとって、
// cookie jar も UPLIFT・どんぐり資格もユーザー別や。サービスはそのユーザーが
// 初めて書き込むときに作られるで。作れんかったら、そのユーザーの書き込みだけが無効になるんや。
func buildPosterFactory(cfg config.Config) func(username string) (*post.Service, error) {
	return func(username string) (*post.Service, error) {
		postService, err := post.NewService(cfg.PostCookiePathFor(username))
		if err != nil {
			return nil, err
		}
		attachOptionalUplift(cfg, username, postService)
		attachOptionalDonguri(cfg, username, postService)
		return postService, nil
	}
}

// attachOptionalUplift は UPLIFT 会員セッションを環境設定から配線するで。
// ユーザー別の接尾辞付き設定 (UPLIFT_EMAIL_<USERNAME> 等) が優先で、
// 現在のユーザーは接尾辞なしの従来設定へフォールバックするんや。
// 設定が揃ってへんかったら警告止まりで、投稿は未登録のまま続くだけやで。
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

// attachOptionalDonguri はどんぐり警備員●を環境設定から配線するで (WishList 12)。
// ユーザー別の接尾辞付き設定 (DONGURI_EMAIL_<USERNAME> 等) が優先で、
// 現在のユーザーは接尾辞なしの従来設定へフォールバックするんや。
// 自動ログイン (メール+パスワード) と手動ログイン (acorn 値の直接指定) の両方に
// 対応しとる。設定が揃っとらんかったら警告止まりで、投稿は未登録の警備員○のまま続くだけやで。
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
