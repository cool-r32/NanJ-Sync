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

	// WishList 06 の移行の仕上げや: 現在のユーザー (環境変数の組)
	// を最初の管理者として users テーブルへ取り込んで、旧形式の
	// 全体設定をそのユーザーへ割り当てるんや。冪等やから毎回
	// 呼んでええ。失敗したら起動を止めるで — ユーザーも設定も
	// 中途半端な状態で提供したらあかんのや。
	if err := st.BootstrapLegacyAdmin(context.Background(), cfg.User, cfg.Password); err != nil {
		log.Fatalf("最初の管理者の取り込みあかんかったわ: %v", err)
	}

	// 投稿 cookie jar はユーザー別になったんや (WishList 06)。
	// 従来の post_cookies.json が残っとったら、現在のユーザーの
	// jar (post_cookies_<username>.json) へリネームして引き継ぐで。
	// 先が既にあったら触らへん (そっちが正や)。
	legacyJar := cfg.PostCookiePath
	userJar := cfg.PostCookiePathFor(cfg.User)
	if legacyJar != userJar {
		if _, err := os.Stat(userJar); os.IsNotExist(err) {
			if err := os.Rename(legacyJar, userJar); err == nil {
				log.Printf("投稿 cookie jar をユーザー別ファイルへ移したで (%s)", userJar)
			}
		}
	}

	// DAT キャッシュは使い捨てや（いつでも取り直せるんや）、せやから
	// 開くのに失敗しても同期サーバーまで道連れにしたらあかんのや:
	// 警告だけログに残して、スレッドビューアなしで起動するんやで。
	datCache, err := dat.OpenCache(cfg.DatCachePath)
	var server *app.Server
	if err != nil {
		log.Printf("警告やで: dat キャッシュ使えへんわ (%v); スレッドビューアは無効や", err)
		server = app.New(cfg, st)
	} else {
		defer datCache.Close()
		datService := dat.NewService(datCache)
		// BBS メニューの場所はユーザーごとの設定や (WishList 06)。
		// メニューブラウザがリクエストユーザーの設定値を渡す形に
		// なっとるから、ここでの配線はあらへんのや。板移転の
		// 解決はデフォルトメニュー固定やで。
		server = app.NewWithDat(cfg, st, datService)
	}

	// 画像サムネイル中継も独立モジュールや (WishList 13)。
	// キャッシュは使い捨てやから、開くのに失敗しても警告だけ
	// ログに残して、サムネイルなしで起動するんやで。
	if thumbService, err := thumb.Open(cfg.ThumbCachePath); err != nil {
		log.Printf("警告やで: サムネイルキャッシュ使えへんわ (%v); サムネイルは無効や", err)
	} else {
		defer thumbService.Close()
		server.SetThumbService(thumbService)
	}

	// AI 要約（未読分）は環境変数 LLM_BASE_URL が設定されとるときだけ
	// 有効になるで。設定ミスでも同期サーバー本体は止めず警告止まりや
	// （API キーや生 URL はログに出さへん）。
	if cfg.LLMBaseURL != "" {
		llmClient, err := llm.NewClient(llm.Config{
			BaseURL: cfg.LLMBaseURL,
			APIKey:  cfg.LLMAPIKey,
			Model:   cfg.LLMModel,
		})
		if err != nil {
			log.Printf("警告やで: AI 要約の LLM 設定が不正やから無効にするで")
		} else if llmClient != nil {
			server.SetLLMService(llmClient)
			log.Printf("llm: AI 要約機能有効やで (設定は環境変数から来とるわ)")
		}
	}

	// 投稿モジュールは読み取りと同期とは独立しとるんやし、
	// サービスはユーザーごとに分かれとるんや (WishList 06):
	// cookie jar も UPLIFT・どんぐり資格もユーザー別や。サービスは
	// そのユーザーが初めて書き込むときに作られるで。作れん
	// かったら、そのユーザーの書き込みだけが無効になるんや。
	server.SetPosterFactory(func(username string) (*post.Service, error) {
		postService, err := post.NewService(cfg.PostCookiePathFor(username))
		if err != nil {
			return nil, err
		}
		// UPLIFT は環境だけでオプトインするもんや。ユーザー別の
		// 接尾辞付き設定 (UPLIFT_EMAIL_<USERNAME> 等) が優先で、
		// 現在のユーザーは接尾辞なしの従来設定へフォールバック
		// するんや。設定が揃っとったら会員セッションが有効に
		// なるんやけど、揃ってへんかったら警告止まりで、投稿は
		// 未登録のまま続くだけやで。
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
		// どんぐり警備員●も環境だけでオプトインするもんや
		// (WishList 12)。ユーザー別の接尾辞付き設定
		// (DONGURI_EMAIL_<USERNAME> 等) が優先で、現在のユーザーは
		// 接尾辞なしの従来設定へフォールバックするんや。自動
		// ログイン (メール+パスワード) と手動ログイン (acorn 値の
		// 直接指定) の両方に対応しとる。設定が揃っとらんかったら
		// 警告止まりで、投稿は未登録の警備員○のまま続くだけやで。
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
		return postService, nil
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := server.ListenAndServe(ctx); err != nil {
		log.Fatalf("サーバーエラーやわ: %v", err)
	}
}
