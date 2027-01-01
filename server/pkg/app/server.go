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

// threadSummarizer は AI 要約機能が使う llm.Client の部分。
// テストでスタブに差し替えられるようインターフェースにしている。
type threadSummarizer interface {
	Summarize(ctx context.Context, input llm.SummarizeInput) (string, error)
}

// datFetcher は viewer が使う dat.Service の部分。テストが
// スタブに差し替えられるようインターフェースにしている。
type datFetcher interface {
	Fetch(ctx context.Context, threadURL string) (*dat.Result, error)
	FetchCached(ctx context.Context, threadURL string) (*dat.Result, bool, error)
}

// subjectFetcher は板ページが使う dat.Service の部分:
// 板の subject.txt (ライブなスレ一覧) の取得。
type subjectFetcher interface {
	FetchSubject(ctx context.Context, threadURL string) ([]dat.SubjectThread, error)
	FetchSubjectForBoard(ctx context.Context, loc dat.Location) ([]dat.SubjectThread, error)
}

// menuFetcher はメニューブラウザが使う dat.Service の部分:
// 設定済み BBS メニューをブラウズ形式で、メニューごとに
// 1セクション (WishList 05; メニューごとのセクションは
// WishList 10 から)。
type menuFetcher interface {
	FetchMenus(ctx context.Context, configuredRaw string) []dat.MenuSource
}

type posterFactory func(username string) (threadPoster, error)

// threadPoster は WebUI が書き込み機能に使う post.Service の
// 部分。テストでスタブに差し替えられるようインターフェース
// にしている。書き込みモジュールは設計上、読み取りと同期から
// 独立している: poster が nil の場合は書き込みだけが無効になり、
// 他には何も影響しない。
type threadPoster interface {
	Post(ctx context.Context, threadURL, name, mail, message string) (*post.Result, error)
	PostWithOptions(ctx context.Context, threadURL, name, mail, message string, opts post.PostOptions) (*post.Result, error)
	Confirm(ctx context.Context, token string) (*post.Result, error)
	CreateThread(ctx context.Context, boardURL, subject, name, mail, message string, opts post.PostOptions) (*post.Result, error)
	// UpliftEnabled は UPLIFT 会員が設定済みかどうかを返す。
	// それが書き込みフォームにレスごとのチェック
	// ボックスを出す条件になる (WishList 08)。
	UpliftEnabled() bool
	// DonguriEnabled はどんぐり警備員●が設定済みかどうかを
	// 返す。それが書き込みフォームにレスごとのチェック
	// ボックスを出す条件になる (WishList 12)。
	DonguriEnabled() bool
	// Invalidate はユーザー削除時にサービスを止める。
	// 削除前に始まった投稿が jar を書き戻して復活させない
	// ようにする (post.Service.Invalidate を参照)。
	Invalidate()
}

// serverDeps は setter 経由で差される無状態な依存インターフェースの束。
// mutex で守る実行時状態はここへ混ぜず、専用の状態構造体に置く。
type serverDeps struct {
	dat datFetcher

	// subject は板ページ (/board) の裏側; nil → 板ページ
	// 無効。dat と同じ dat.Service からセットする。
	subject subjectFetcher
	// menu は BBS メニューブラウザ (/boards/menu) の裏側;
	// nil → メニューブラウザ無効。同じ dat.Service から
	// セットする。
	menu menuFetcher
	// thumbs は画像サムネイル中継 (/thumb) の裏側
	// (WishList 13); nil → サムネイル無効。SetThumbService
	// 経由でセットする。
	thumbs thumbService
	// llm は AI 要約（未読分）の裏側; nil → 機能無効（導線なし）。
	// SetLLMService 経由でセットする。
	llm threadSummarizer
	// mail はサインアップ・パスワード再設定・メールアドレス変更のメール送信基盤。
	// nil → これら 3 機能を無効化する。SetMailSender 経由でセットする。
	mail mailer.Sender
}

type summarizeState struct {
	mu    sync.Mutex
	jobs  map[string]*summarizeJob
	epoch map[string]int64
}

// posterState はユーザーごとの書き込みサービスを守る状態 (WishList 06)。
// factory が nil の場合は書き込み全体が無効。SetPosterFactory 経由でセットする。
type posterState struct {
	mu      sync.Mutex
	byUser  map[string]threadPoster
	factory posterFactory
}

type postLimitState struct {
	mu     sync.Mutex
	byUser map[string]*sync.Mutex
}

// freshCheckState はオンデマンドの新着チェックジョブの状態を守る
// (freshcheck.go)。状態はユーザー別 (WishList 06):
// 同時実行は全体で1つだが、ステータスは自分のものだけ見える。
type freshCheckState struct {
	mu      sync.Mutex
	status  map[string]freshCheckStatus
	running bool
	// epoch はユーザー削除で進む世代番号。削除前に始まった
	// ジョブが、削除後に状態を書き戻して復活させないよう防ぐ
	// (同名再作成で前任者の結果が見えてはならないため)。
	epoch map[string]int64
}

// lifecycleState はサーバー全体のライフサイクル context を守る。
// ListenAndServe がセットし、新着チェック等のバックグラウンド
// ゴルーチンがシャットダウン時に確実に止まるようにする。
type lifecycleState struct {
	mu  sync.RWMutex
	ctx context.Context
}

type authFailState struct {
	mu    sync.Mutex
	fails map[string][]time.Time
}

// linkSecretState はレス内リンク経由の未登録スレ表示を
// サーバー発行リンクのみに限定するためのプロセス内 HMAC 秘密鍵。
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
	postLimit   postLimitState
	userAdminMu sync.Mutex
	fresh       freshCheckState
	lifecycle   lifecycleState
	authFail      authFailState
	linkSecret    linkSecretState
	searchSemOnce sync.Once
	searchSem     chan struct{}
}

func New(cfg config.Config, store *store.Store) *Server {
	return &Server{cfg: cfg, store: store, searchSem: make(chan struct{}, searchMaxConcurrency)}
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

func (s *Server) lockUserPost(username string) func() {
	s.postLimit.mu.Lock()
	if s.postLimit.byUser == nil {
		s.postLimit.byUser = make(map[string]*sync.Mutex)
	}
	mu := s.postLimit.byUser[username]
	if mu == nil {
		mu = &sync.Mutex{}
		s.postLimit.byUser[username] = mu
	}
	s.postLimit.mu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// postAccess は書き込み権限の単一判定入口。
// unavailable=true は書き込み機能全体が無効（503）、allowed=false は未解禁（403）を示す。
func (s *Server) postAccess(ctx context.Context, username string) (isEnv bool, allowed bool, unavailable bool, err error) {
	if s.poster.factory == nil {
		return false, false, true, nil
	}
	if s.cfg.IsEnvAccount(username) {
		return true, true, false, nil
	}
	if s.store == nil {
		return false, false, true, nil
	}
	user, found, err := s.store.GetUser(ctx, username)
	if err != nil {
		return false, false, false, err
	}
	return false, found && user.PostEnabled, false, nil
}

func (s *Server) posterFor(username string) threadPoster {
	s.poster.mu.Lock()
	defer s.poster.mu.Unlock()
	if s.poster.factory == nil {
		return nil
	}
	// 削除済み・未解禁の一般 DB ユーザーのサービスは返さず、作りもしない。
	// 環境変数アカウントは DB 行が無くても従来どおり許可する。
	if !s.cfg.IsEnvAccount(username) && s.store != nil {
		user, found, err := s.store.GetUser(context.Background(), username)
		if err != nil || !found || !user.PostEnabled {
			return nil
		}
	}
	if poster, ok := s.poster.byUser[username]; ok {
		return poster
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

// handler はルーティング + セキュリティヘッダ + CSRF ミドルウェア (テストが
// ミドルウェア込みで呼び出せるよう切り出している)。
func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleAdminPage)
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/favicon.ico", s.handleFaviconICO)
	mux.HandleFunc("/favicon-512.png", s.handleFaviconPNG)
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
	mux.HandleFunc("/replies", s.handleRepliesPage)
	mux.HandleFunc("/search", s.handleSearchPage)
	mux.HandleFunc("/settings", s.handleSettings)
	mux.HandleFunc("/settings/email", s.handleSettingsEmail)
	mux.HandleFunc("/settings/email/verify", s.handleSettingsEmailVerify)
	mux.HandleFunc("/settings/withdraw", s.handleSettingsWithdraw)
	mux.HandleFunc("/withdraw/confirm", s.handleWithdrawConfirm)
	mux.HandleFunc("/settings/theme", s.handleSettingsTheme)
	mux.HandleFunc("/settings/snapshots", s.handleSnapshotsPage)
	mux.HandleFunc("/settings/snapshots/restore", s.handleSnapshotRestore)
	mux.HandleFunc("/settings/api-password", s.handleAPIPassword)
	mux.HandleFunc("/settings/users", s.handleUsers)
	mux.HandleFunc("/help", s.handleHelpPage)
	mux.HandleFunc("/about", s.handleAboutPage)
	mux.HandleFunc("/settings/ng/add", s.handleNGAdd)
	mux.HandleFunc("/settings/ng/delete", s.handleNGDelete)
	mux.HandleFunc("/settings/ng/import", s.handleNGImport)
	mux.HandleFunc("/settings/ng/export", s.handleNGExport)
	mux.HandleFunc("/settings/post-defaults/save", s.handlePostDefaultSave)
	mux.HandleFunc("/settings/post-defaults/delete", s.handlePostDefaultDelete)
	mux.HandleFunc("/threads/check-fresh", s.handleFreshCheckStart)
	mux.HandleFunc("/threads/check-fresh-one", s.handleSingleFreshCheck)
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

// CollectStartupWarnings は起動時にログへ出すべき設定・アカウント重複の警告を集める。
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

// LogStartupWarnings は CollectStartupWarnings の結果を標準ログへ出力する。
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

// handleUnreadRedirect は古い /unread を /?unread=1 へ送る
// (一時的なリダイレクト 302。恒久化はあとで決める)。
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
