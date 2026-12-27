package app

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/llm"
	"github.com/romtenma/monasync/pkg/mailer"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
)

// threadSummarizer は AI 要約機能が使う llm.Client の部分や。
// テストでスタブに差し替えられるようインターフェースにしとるで。
type threadSummarizer interface {
	Summarize(ctx context.Context, input llm.SummarizeInput) (string, error)
}

// datFetcher は viewer が使う dat.Service の部分や。テストが
// スタブに差し替えられるようインターフェースにしとるで
type datFetcher interface {
	Fetch(ctx context.Context, threadURL string) (*dat.Result, error)
	FetchCached(ctx context.Context, threadURL string) (*dat.Result, bool, error)
}

// subjectFetcher は板ページが使う dat.Service の部分や:
// 板の subject.txt (ライブなスレ一覧) の取得やで
type subjectFetcher interface {
	FetchSubject(ctx context.Context, threadURL string) ([]dat.SubjectThread, error)
	FetchSubjectForBoard(ctx context.Context, loc dat.Location) ([]dat.SubjectThread, error)
}

// menuFetcher はメニューブラウザが使う dat.Service の部分や:
// 設定済み BBS メニューをブラウズ形式で、メニューごとに
// 1セクションや (WishList 05; メニューごとのセクションは
// WishList 10 からや)
type menuFetcher interface {
	FetchMenus(ctx context.Context, configuredRaw string) []dat.MenuSource
}

type posterFactory func(username string) (threadPoster, error)

// threadPoster は WebUI が書き込み機能に使う post.Service の
// 部分や。テストがスタブに差し替えられるようインターフェース
// にしとる。書き込みモジュールは設計上、読み取りと同期から
// 独立しとる: poster が nil やと書き込みだけが無効になって、
// 他には何も影響あらへんで
type threadPoster interface {
	Post(ctx context.Context, threadURL, name, mail, message string) (*post.Result, error)
	PostWithOptions(ctx context.Context, threadURL, name, mail, message string, opts post.PostOptions) (*post.Result, error)
	Confirm(ctx context.Context, token string) (*post.Result, error)
	CreateThread(ctx context.Context, boardURL, subject, name, mail, message string, opts post.PostOptions) (*post.Result, error)
	// UpliftEnabled は UPLIFT 会員が設定済みかどうかを返す
	// やつや。それが書き込みフォームにレスごとのチェック
	// ボックスを出す条件や (WishList 08)
	UpliftEnabled() bool
	// DonguriEnabled はどんぐり警備員●が設定済みかどうかを
	// 返すやつや。それが書き込みフォームにレスごとのチェック
	// ボックスを出す条件や (WishList 12)
	DonguriEnabled() bool
	// Invalidate はユーザー削除時にサービスを止めるやつや。
	// 削除前に始まった投稿が jar を書き戻して復活させへん
	// ようにするんやで (post.Service.Invalidate を見てや)。
	Invalidate()
}

// serverDeps は setter 経由で差される無状態な依存インターフェースの束や。
// mutex で守る実行時状態はここへ混ぜず、専用の状態構造体に置くんやで。
type serverDeps struct {
	dat datFetcher

	// subject は板ページ (/board) の裏側や; nil → 板ページ
	// 無効。dat と同じ dat.Service からセットするで
	subject subjectFetcher
	// menu は BBS メニューブラウザ (/boards/menu) の裏側や;
	// nil → メニューブラウザ無効。同じ dat.Service から
	// セットするで
	menu menuFetcher
	// thumbs は画像サムネイル中継 (/thumb) の裏側や
	// (WishList 13); nil → サムネイル無効。SetThumbService
	// 経由でセットするで
	thumbs thumbService
	// llm は AI 要約（未読分）の裏側や; nil → 機能無効（導線なし）。
	// SetLLMService 経由でセットするで。
	llm threadSummarizer
	// mail はサインアップ・パスワード再設定・メールアドレス変更のメール送信基盤や。
	// nil → これら 3 機能を無効化するで。SetMailSender 経由でセットする。
	mail mailer.Sender
}

type summarizeState struct {
	mu    sync.Mutex
	jobs  map[string]*summarizeJob
	epoch map[string]int64
}

// posterState はユーザーごとの書き込みサービスを守る状態や (WishList 06)。
// factory が nil やったら書き込み全体が無効や。SetPosterFactory 経由でセットするで
type posterState struct {
	mu      sync.Mutex
	byUser  map[string]threadPoster
	factory posterFactory
}

// freshCheckState はオンデマンドの新着チェックジョブの状態を守るやつや
// (freshcheck.go)。状態はユーザー別や (WishList 06):
// 同時実行は全体で1つやけど、ステータスは自分のもんだけ見えるんやで
type freshCheckState struct {
	mu      sync.Mutex
	status  map[string]freshCheckStatus
	running bool
	// epoch はユーザー削除で進む世代番号や。削除前に始まった
	// ジョブが、削除後に状態を書き戻して復活させへんようにする
	// んやで (同名再作成で前任者の結果が見えたらあかん)。
	epoch map[string]int64
}

// lifecycleState はサーバー全体のライフサイクル context を守るやつや。
// ListenAndServe がセットして、新着チェック等のバックグラウンド
// ゴルーチンがシャットダウン時に確実に止まるようにするで。
type lifecycleState struct {
	mu  sync.RWMutex
	ctx context.Context
}

type authFailState struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

// linkSecretState はレス内リンク経由の未登録スレ表示を
// サーバー発行リンクのみに限定するためのプロセス内 HMAC 秘密鍵や。
type linkSecretState struct {
	once   sync.Once
	secret []byte
}

type Server struct {
	cfg   config.Config
	store *store.Store
	serverDeps

	summarize   summarizeState
	poster      posterState
	userAdminMu sync.Mutex
	fresh       freshCheckState
	lifecycle   lifecycleState
	authFail    authFailState
	linkSecret  linkSecretState
}

func New(cfg config.Config, store *store.Store) *Server {
	return &Server{cfg: cfg, store: store}
}

func NewWithDat(cfg config.Config, store *store.Store, datService *dat.Service) *Server {
	server := New(cfg, store)
	if datService != nil {
		server.dat = datService
		server.subject = datService
		server.menu = datService
	}
	return server
}

func (s *Server) SetMailSender(sender mailer.Sender) {
	s.mail = sender
}

func (s *Server) mailEnabled() bool {
	return s.mail != nil
}

func (s *Server) SetPosterFactory(factory func(username string) (*post.Service, error)) {
	if factory == nil {
		s.poster.factory = nil
		return
	}
	s.poster.factory = func(username string) (threadPoster, error) {
		service, err := factory(username)
		if err != nil {
			return nil, err
		}
		return service, nil
	}
}

func (s *Server) posterFor(username string) threadPoster {
	s.poster.mu.Lock()
	defer s.poster.mu.Unlock()
	if poster, ok := s.poster.byUser[username]; ok {
		return poster
	}
	if s.poster.factory == nil {
		return nil
	}
	// 消えたユーザーのサービスは作らへんのや。削除前に認証を
	// 通ったリクエストが削除後にここへ来ても、残っとる jar を
	// 読み込んだサービスをキャッシュして、同名再作成ユーザーに
	// 前任者の投稿アイデンティティを渡したらあかんからな。
	// 環境変数アカウント（スーパー管理者・管理者）は DB 行が無くても
	// 認証が通るから対象外やで。
	if !s.cfg.IsEnvAccount(username) && s.store != nil {
		if _, found, err := s.store.GetUser(context.Background(), username); err != nil || !found {
			return nil
		}
	}
	poster, err := s.poster.factory(username)
	if err != nil {
		log.Printf("書き込みモジュール使えへんわ (ユーザー %s): %v; そのユーザーの書き込みは無効や", username, err)
		return nil
	}
	if s.poster.byUser == nil {
		s.poster.byUser = make(map[string]threadPoster)
	}
	s.poster.byUser[username] = poster
	return poster
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// handler はルーティング + セキュリティヘッダ + CSRF ミドルウェアや (テストが
// ミドルウェア込みで叩けるよう切り出しとるで)。
func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleAdminPage)
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.handleLogout)
	mux.HandleFunc("/signup", s.handleSignup)
	mux.HandleFunc("/signup/verify", s.handleSignupVerify)
	mux.HandleFunc("/signup/password", s.handleSignupPassword)
	mux.HandleFunc("/password-reset", s.handlePasswordReset)
	mux.HandleFunc("/password-reset/complete", s.handlePasswordResetComplete)
	mux.HandleFunc("/thread", s.handleThreadView)
	mux.HandleFunc("/thumb", s.handleThumb)
	mux.HandleFunc("/unread", s.handleUnreadRedirect)
	mux.HandleFunc("/boards", s.handleBoardsPage)
	mux.HandleFunc("/boards/menu", s.handleMenuPage)
	mux.HandleFunc("/board", s.handleBoardPage)
	mux.HandleFunc("/trash", s.handleTrashPage)
	mux.HandleFunc("/history", s.handleHistoryPage)
	mux.HandleFunc("/settings", s.handleSettings)
	mux.HandleFunc("/settings/email", s.handleSettingsEmail)
	mux.HandleFunc("/settings/email/verify", s.handleSettingsEmailVerify)
	mux.HandleFunc("/settings/theme", s.handleSettingsTheme)
	mux.HandleFunc("/settings/users", s.handleUsers)
	mux.HandleFunc("/settings/ng/add", s.handleNGAdd)
	mux.HandleFunc("/settings/ng/delete", s.handleNGDelete)
	mux.HandleFunc("/threads/check-fresh", s.handleFreshCheckStart)
	mux.HandleFunc("/threads/check-fresh/status", s.handleFreshCheckStatus)
	mux.HandleFunc("/threads/summarize", s.handleSummarizeStart)
	mux.HandleFunc("/threads/summarize/status", s.handleSummarizeStatus)
	mux.HandleFunc("/threads/viewed", s.handleThreadViewed)
	mux.HandleFunc("/threads/post", s.handlePost)
	mux.HandleFunc("/threads/post/confirm", s.handlePostConfirm)
	mux.HandleFunc("/threads/new", s.handleNewThread)
	mux.HandleFunc("/threads/new/confirm", s.handleNewThreadConfirm)
	mux.HandleFunc("/threads/add", s.handleAddThread)
	mux.HandleFunc("/threads/delete", s.handleDeleteThread)
	mux.HandleFunc("/threads/star", s.handleStarChange)
	mux.HandleFunc("/threads/folder/move", s.handleFolderMove)
	mux.HandleFunc("/threads/folder/delete", s.handleFolderDelete)
	mux.HandleFunc("/threads/show-archived", s.handleShowArchived)
	mux.HandleFunc("/threads/update", s.handleUpdateThread)
	mux.HandleFunc("/threads/restore", s.handleRestoreThread)
	mux.HandleFunc("/threads/purge", s.handlePurgeThread)
	mux.HandleFunc("/api/sync", s.handleSync)
	mux.HandleFunc("/api/sync1", s.handleSync)
	mux.HandleFunc("/api/sync3", s.handleSync)
	return securityHeadersMiddleware(s.csrfProtect(mux))
}

// CollectStartupWarnings は起動時にログへ出すべき設定・アカウント重複の警告を集めるで。
// 連番ペアと DB ユーザーの重なりは警告し、主ペアと DB ユーザーの残置行は対象外とする（決定）。
func (s *Server) CollectStartupWarnings(ctx context.Context) []string {
	warnings := make([]string, 0, len(s.cfg.Warnings))
	warnings = append(warnings, s.cfg.Warnings...)
	if s.store == nil {
		return warnings
	}
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("警告やで: 起動時の DB ユーザー確認に失敗したわ (%v)", err))
		return warnings
	}
	for _, acc := range s.cfg.AllEnvAccounts() {
		if acc.IsSuperAdmin {
			continue
		}
		accKey := store.UsernameCollisionKey(acc.Username)
		for _, u := range users {
			if store.UsernameCollisionKey(u.Username) == accKey {
				warnings = append(warnings, fmt.Sprintf("警告やで: 環境変数管理者 %q が DB ユーザー %q と重なっとるで（環境変数側が優先される）", acc.Username, u.Username))
			}
		}
	}
	return warnings
}

// LogStartupWarnings は CollectStartupWarnings の結果を標準ログへ出力するで。
func (s *Server) LogStartupWarnings(ctx context.Context) {
	for _, msg := range s.CollectStartupWarnings(ctx) {
		log.Print(msg)
	}
}

func (s *Server) ListenAndServe(ctx context.Context) error {
	s.lifecycle.mu.Lock()
	s.lifecycle.ctx = ctx
	s.lifecycle.mu.Unlock()

	httpServer := &http.Server{
		Addr:              s.cfg.Addr,
		Handler:           loggingMiddleware(s.handler()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			log.Printf("http のシャットダウンでエラーや: %v", err)
		}
	}()

	log.Printf("待ち受け中やで (%s)", s.cfg.Addr)
	err := httpServer.ListenAndServe()
	if err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("listen and serve: %w", err)
	}
	return nil
}

// handleUnreadRedirect は古い /unread を /?unread=1 へ送るやつや
// (一時的なリダイレクト 302 や。恒久化はあとで決める)。
func (s *Server) handleUnreadRedirect(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticateSession(w, r); !ok {
		return
	}
	http.Redirect(w, r, "/?unread=1", http.StatusFound)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	if err := s.store.HealthCheck(r.Context()); err != nil {
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}
