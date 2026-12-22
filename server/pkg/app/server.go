package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/llm"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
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
	// FetchCached はキャッシュにある DAT だけを返すやつや:
	// ネットワークには一切触らへん。無かったら (nil, false, nil) やで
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
	// FetchMenus は configuredRaw (リクエストユーザーの
	// bbsmenu_urls 設定値) のメニューを閲覧形式で返すんや
	// (WishList 06: 設定はユーザー別や)。
	FetchMenus(ctx context.Context, configuredRaw string) []dat.MenuSource
}

// posterFactory はユーザー1人分の書き込みサービスを作るやつや
// (WishList 06: cookie jar も UPLIFT・どんぐり資格もユーザー別や)。
// ユーザーは管理画面で後から増えるから、起動時に全部作るんや
// なくて、初めて書き込むときに作ってキャッシュするんやで。
// 作れんかったら (cookie ファイルが使えん等) エラーを返して、
// そのユーザーの書き込みだけ無効になるで。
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
	// CreateThread は板に新しいスレッドを立てるやつや
	// (WishList 16)。boardURL は板トップ URL や。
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

type Server struct {
	cfg   config.Config
	store *store.Store
	dat   datFetcher // nil → スレ viewer 無効や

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
	llm            threadSummarizer
	summarizeMu    sync.Mutex
	summarizeJobs  map[string]*summarizeJob
	summarizeEpoch map[string]int64

	// posters はユーザーごとの書き込みサービスや (WishList 06)。
	// posterFactory が nil やったら書き込み全体が無効や。
	// SetPosterFactory 経由でセットするで
	postersMu     sync.Mutex
	posters       map[string]threadPoster
	posterFactory posterFactory

	// userAdminMu はユーザー管理操作 (作成・削除等) を直列化
	// するんや。作成時の残存 jar 掃除と削除時の jar 消去が
	// 競合して、前任者の jar が新ユーザーに渡らんようにやで。
	userAdminMu sync.Mutex

	// fresh はオンデマンドの新着チェックジョブの状態を守るやつや
	// (freshcheck.go)。状態はユーザー別や (WishList 06):
	// 同時実行は全体で1つやけど、ステータスは自分のもんだけ
	// 見えるんやで
	freshMu      sync.Mutex
	fresh        map[string]freshCheckStatus
	freshRunning bool
	// freshEpoch はユーザー削除で進む世代番号や。削除前に始まった
	// ジョブが、削除後に状態を書き戻して復活させへんようにする
	// んやで (同名再作成で前任者の結果が見えたらあかん)。
	freshEpoch map[string]int64

	// baseCtx はサーバー全体のライフサイクル context や。
	// ListenAndServe がセットして、新着チェック等のバックグラウンド
	// ゴルーチンがシャットダウン時に確実に止まるようにするで。
	baseCtxMu sync.RWMutex
	baseCtx   context.Context

	// authFailMu / authFails は Basic 認証失敗の IP 別レート制限や。
	authFailMu sync.Mutex
	authFails  map[string][]time.Time

	// linkSecretOnce / linkSecret はレス内リンク経由の未登録スレ表示を
	// サーバー発行リンクのみに限定するためのプロセス内 HMAC 秘密鍵や。
	linkSecretOnce sync.Once
	linkSecret     []byte
}

func New(cfg config.Config, store *store.Store) *Server {
	return &Server{cfg: cfg, store: store}
}

// NewWithDat は New にスレ viewer の裏側の DAT サービスを足したやつや
func NewWithDat(cfg config.Config, store *store.Store, datService *dat.Service) *Server {
	server := New(cfg, store)
	if datService != nil {
		server.dat = datService
		server.subject = datService
		server.menu = datService
	}
	return server
}

// SetPosterFactory はユーザーごとの書き込みサービス生成を
// 有効化するやつや (WishList 06)。コンストラクタと別になっとる
// のは書き込みが独立モジュールやからや: main は配線して、
// 無い場合は書き込みだけが無効になるで。
func (s *Server) SetPosterFactory(factory func(username string) (*post.Service, error)) {
	if factory == nil {
		s.posterFactory = nil
		return
	}
	s.posterFactory = func(username string) (threadPoster, error) {
		service, err := factory(username)
		if err != nil {
			return nil, err
		}
		return service, nil
	}
}

// posterFor は username の書き込みサービスを返すんや。初回に
// factory で作ってキャッシュするで。書き込みが無効か、
// そのユーザーのサービスを作れんかったら nil や —
// 呼び出し側は書き込みだけ無効として扱うんやで。
func (s *Server) posterFor(username string) threadPoster {
	s.postersMu.Lock()
	defer s.postersMu.Unlock()
	if poster, ok := s.posters[username]; ok {
		return poster
	}
	if s.posterFactory == nil {
		return nil
	}
	// 消えたユーザーのサービスは作らへんのや。削除前に認証を
	// 通ったリクエストが削除後にここへ来ても、残っとる jar を
	// 読み込んだサービスをキャッシュして、同名再作成ユーザーに
	// 前任者の投稿アイデンティティを渡したらあかんからな。
	// 環境変数ユーザー (スーパー管理者) は DB 行が無くても
	// 認証が通るから対象外やで。
	if username != s.cfg.User && s.store != nil {
		if _, found, err := s.store.GetUser(context.Background(), username); err != nil || !found {
			return nil
		}
	}
	poster, err := s.posterFactory(username)
	if err != nil {
		log.Printf("書き込みモジュール使えへんわ (ユーザー %s): %v; そのユーザーの書き込みは無効や", username, err)
		return nil
	}
	if s.posters == nil {
		s.posters = make(map[string]threadPoster)
	}
	s.posters[username] = poster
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
	mux.HandleFunc("/thread", s.handleThreadView)
	mux.HandleFunc("/thumb", s.handleThumb)
	mux.HandleFunc("/unread", s.handleUnreadRedirect)
	mux.HandleFunc("/boards", s.handleBoardsPage)
	mux.HandleFunc("/boards/menu", s.handleMenuPage)
	mux.HandleFunc("/board", s.handleBoardPage)
	mux.HandleFunc("/trash", s.handleTrashPage)
	mux.HandleFunc("/history", s.handleHistoryPage)
	mux.HandleFunc("/settings", s.handleSettings)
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

func (s *Server) ListenAndServe(ctx context.Context) error {
	s.baseCtxMu.Lock()
	s.baseCtx = ctx
	s.baseCtxMu.Unlock()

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

const (
	maxSyncCompressedBytes = 16 << 20 // 同期リクエスト圧縮ボディ上限 (16 MiB)
	maxSyncXMLBytes        = 32 << 20 // 同期リクエスト展開後 XML 上限 (32 MiB)
	authFailWindow         = time.Minute
	authFailMaxPerWindow   = 30
)

func isCrossSiteSyncRequest(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return true
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if strings.EqualFold(origin, "null") {
			return true
		}
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host == "" || !strings.EqualFold(parsed.Host, r.Host) {
			return true
		}
	}
	return false
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	if isCrossSiteSyncRequest(r) {
		log.Printf("同期のクロスサイトリクエストを拒否したで: sec-fetch-site=%q origin=%q host=%q remote=%s",
			r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin"), r.Host, r.RemoteAddr)
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxSyncCompressedBytes)
	bodyReader, closeBody, err := decodeRequestBody(r)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
		log.Printf("同期リクエストの展開あかんかったわ (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	defer closeBody()
	bodyBytes, err := io.ReadAll(io.LimitReader(bodyReader, maxSyncXMLBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
		log.Printf("同期リクエストの読み取りあかんかったわ (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if len(bodyBytes) > maxSyncXMLBytes {
		http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
		return
	}
	s.logXML("request", bodyBytes)

	var req syncxml.Request
	if err := xml.NewDecoder(bytes.NewReader(bodyBytes)).Decode(&req); err != nil {
		log.Printf("同期 XML パースあかんかったわ (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	records, clientState, err := s.store.ReplaceSnapshot(r.Context(), username, req, s.cfg.DailyLimit)
	if err != nil {
		if errors.Is(err, store.ErrSyncLimitExceeded) {
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		if errors.Is(err, store.ErrInvalidSyncNumber) {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}
		log.Printf("同期ストア保存エラーや (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	if extra := extractExtraGroups(bodyBytes); extra != "" {
		if err := s.store.SaveExtraGroups(r.Context(), username, extra); err != nil {
			log.Printf("extra groups 保存エラーや (ユーザー %s): %v", username, err)
		}
	}

	response := buildResponse(records, clientState)
	responseBytes, err := marshalResponse(r.URL.Path, response, records, clientState)
	if err != nil {
		log.Printf("同期応答 XML 生成エラーや (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	s.logXML("response", responseBytes)

	writer, closeWriter, err := encodeResponseWriter(w, r)
	if err != nil {
		log.Printf("同期応答の圧縮準備エラーや (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	defer closeWriter()

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Vary", "Accept-Encoding")
	w.WriteHeader(http.StatusOK)
	_, _ = writer.Write(responseBytes)
}

// buildResponse は素の MonaSync の sync3 レスポンス組み立てで、
// 上流とバイト単位で等価に保っとる: account_type 属性なし、
// <bd> 板 entities なし、rt/pt 出力なし、refs は保存された
// 通りの record の dir でグループ化して <dir> 要素の中に
// 入れる。フォークの sync3 追加分は 2026-12-04 に巻き戻した
// (Phase 0-C で ChMate は entities 形式をまったく取り込めん
// ことが分かったから、このパスで直すもんは残っとらんかった
// んや; 本番は legacy レスポンスを使うで)
func buildResponse(records []store.ThreadRecord, state store.ClientState) syncxml.Response {
	type groupedThread struct {
		id     string
		record store.ThreadRecord
	}

	groups := map[string][]groupedThread{}
	entities := make([]syncxml.ResponseThread, 0, len(records))
	for index, record := range records {
		id := fmt.Sprintf("%d", index)
		groups[record.Dir] = append(groups[record.Dir], groupedThread{id: id, record: record})
		thread := syncxml.ResponseThread{
			ID:    id,
			URL:   record.URL,
			State: record.State,
		}
		if record.State == "a" || record.State == "u" {
			thread.Title = record.Title
			thread.Read = int64Ptr(record.Read)
			thread.Now = int64Ptr(record.Now)
			thread.Count = int64Ptr(record.Count)
		}
		entities = append(entities, thread)
	}

	dirNames := make([]string, 0, len(groups))
	for dirName := range groups {
		dirNames = append(dirNames, dirName)
	}
	sort.Strings(dirNames)

	dirs := make([]syncxml.ResponseDir, 0, len(dirNames))
	for _, dirName := range dirNames {
		threads := groups[dirName]
		sort.Slice(threads, func(i int, j int) bool {
			return strings.Compare(threads[i].record.URL, threads[j].record.URL) < 0
		})
		refs := make([]syncxml.ResponseThreadRef, 0, len(threads))
		for _, thread := range threads {
			refs = append(refs, syncxml.ResponseThreadRef{ID: thread.id})
		}
		dirs = append(dirs, syncxml.ResponseDir{Name: dirName, Threads: refs})
	}

	return syncxml.Response{
		Result:     "ok",
		ClientID:   state.ClientID,
		SyncNumber: state.SyncNumber,
		Remain:     state.Remain,
		Entities:   []syncxml.ResponseItems{{Threads: entities}},
		ThreadGroup: []syncxml.ResponseGroup{{
			Category: "favorite",
			Struct:   "default",
			Dirs:     dirs,
		}},
	}
}

func buildLegacyResponse(records []store.ThreadRecord, state store.ClientState) syncxml.LegacyResponse {
	groups := make(map[string][]store.ThreadRecord)
	for _, record := range records {
		groups[record.Dir] = append(groups[record.Dir], record)
	}

	dirNames := make([]string, 0, len(groups))
	for dirName := range groups {
		dirNames = append(dirNames, dirName)
	}
	sort.Strings(dirNames)

	dirs := make([]syncxml.LegacyResponseDir, 0, len(dirNames))
	for _, dirName := range dirNames {
		threads := groups[dirName]
		sort.Slice(threads, func(i int, j int) bool {
			return strings.Compare(threads[i].URL, threads[j].URL) < 0
		})

		items := make([]syncxml.LegacyResponseThread, 0, len(threads))
		for _, record := range threads {
			thread := syncxml.LegacyResponseThread{
				URL:   record.URL,
				State: record.State,
			}
			if record.State == "a" || record.State == "u" {
				thread.Title = record.Title
				thread.Read = int64Ptr(record.Read)
				thread.Now = int64Ptr(record.Now)
				thread.Count = int64Ptr(record.Count)
			}
			items = append(items, thread)
		}

		dirs = append(dirs, syncxml.LegacyResponseDir{
			Name:    dirName,
			Threads: items,
		})
	}

	return syncxml.LegacyResponse{
		SyncNumber: state.SyncNumber,
		ThreadGroup: []syncxml.LegacyResponseDir{{
			Category: "favorite",
			Dirs:     dirs,
		}},
	}
}

func marshalResponse(path string, response syncxml.Response, records []store.ThreadRecord, state store.ClientState) ([]byte, error) {
	if useLegacyResponse(path) {
		payload, err := xml.MarshalIndent(buildLegacyResponse(records, state), "", "  ")
		if err != nil {
			return nil, err
		}
		return append([]byte(xml.Header), rewriteEmptyElements(payload)...), nil
	}

	payload, err := xml.MarshalIndent(response, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), rewriteEmptyElements(payload)...), nil
}

func useLegacyResponse(path string) bool {
	return path == "/api/sync" || path == "/api/sync1"
}

var emptyThElementPattern = regexp.MustCompile(`<th([^>]*)></th>`)
var emptyThreadElementPattern = regexp.MustCompile(`<thread([^>]*)></thread>`)
var responseElementOrderPattern = regexp.MustCompile(`(?s)(\s*)(<thread_group\b[^>]*>.*?</thread_group>)(\s*)(<entities\b[^>]*>.*?</entities>)`)

func rewriteEmptyElements(payload []byte) []byte {
	payload = emptyThElementPattern.ReplaceAll(payload, []byte(`<th$1 />`))
	payload = emptyThreadElementPattern.ReplaceAll(payload, []byte(`<thread$1 />`))
	return responseElementOrderPattern.ReplaceAll(payload, []byte(`$1$4$3$2`))
}

func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

func int64Ptr(value int64) *int64 {
	return &value
}

// 認証済みユーザーをリクエストコンテキストに載せるキーや。
// fontStyle みたいな「描画のたびに要るけど引数で引き回すには
// 深い」場所が、認証済みユーザー名と管理者フラグをここから
// 読むんやで (WishList 06)。
type authContextKey struct{}

type authInfo struct {
	username string
	isAdmin  bool
}

func usernameFromContext(ctx context.Context) string {
	if info, ok := ctx.Value(authContextKey{}).(authInfo); ok {
		return info.username
	}
	return ""
}

func isAdminFromContext(ctx context.Context) bool {
	if info, ok := ctx.Value(authContextKey{}).(authInfo); ok {
		return info.isAdmin
	}
	return false
}

// authenticate は Basic 認証を検証するやつや (WishList 06)。
// 照合先は2つあるんや:
//
//   - 環境変数の組 (MONASYNC_USER / MONASYNC_PASSWORD): 現在の
//     ユーザーや。移行後はフォールバック (復旧手段) として残って、
//     この組でも管理者としてログインできるんや。既存端末
//     (ChMate/Siki) の設定がそのまま動くのもこの経路のおかげやで。
//   - DB の users テーブル: 管理画面で作ったユーザーや。
//     パスワードは Argon2id ハッシュと照合するんや。
//
// 比較は定数時間や。成功したら認証情報をリクエスト
// コンテキストにも載せるで。
const authFailMaxBuckets = 1024

func clientIPKey(remoteAddr string) string {
	trimmed := strings.TrimSpace(remoteAddr)
	host, _, err := net.SplitHostPort(trimmed)
	if err != nil || host == "" {
		host = trimmed
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if addr.Is6() {
			return netip.PrefixFrom(addr, 64).Masked().String()
		}
		return addr.String()
	}
	return host
}

func (s *Server) authRateLimited(ip string) bool {
	if ip == "" {
		return false
	}
	now := time.Now()
	cutoff := now.Add(-authFailWindow)
	s.authFailMu.Lock()
	defer s.authFailMu.Unlock()
	hits := s.authFails[ip]
	if len(hits) == 0 {
		return false
	}
	kept := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(s.authFails, ip)
		return false
	}
	s.authFails[ip] = kept
	return len(kept) >= authFailMaxPerWindow
}

func (s *Server) recordAuthFailure(ip string) {
	if ip == "" {
		return
	}
	now := time.Now()
	cutoff := now.Add(-authFailWindow)
	s.authFailMu.Lock()
	defer s.authFailMu.Unlock()
	if s.authFails == nil {
		s.authFails = make(map[string][]time.Time)
	}
	if _, exists := s.authFails[ip]; !exists && len(s.authFails) >= authFailMaxBuckets {
		for k, v := range s.authFails {
			if len(v) == 0 || !v[len(v)-1].After(cutoff) {
				delete(s.authFails, k)
			}
		}
		// それでも上限に達しとったら最古のエントリを追い出してメモリ上限を守るで。
		for len(s.authFails) >= authFailMaxBuckets {
			var oldestKey string
			var oldestTime time.Time
			first := true
			for k, v := range s.authFails {
				var ts time.Time
				if len(v) > 0 {
					ts = v[len(v)-1]
				}
				if first || ts.Before(oldestTime) {
					oldestKey = k
					oldestTime = ts
					first = false
				}
			}
			delete(s.authFails, oldestKey)
		}
	}
	hits := s.authFails[ip]
	kept := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	s.authFails[ip] = append(kept, now)
}

func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (string, bool) {
	username, password, ok := r.BasicAuth()
	ip := clientIPKey(r.RemoteAddr)
	if ok {
		if s.authRateLimited(ip) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return "", false
		}
		if s.cfg.User != "" &&
			subtle.ConstantTimeCompare([]byte(username), []byte(s.cfg.User)) == 1 &&
			subtle.ConstantTimeCompare([]byte(password), []byte(s.cfg.Password)) == 1 {
			*r = *r.WithContext(context.WithValue(r.Context(), authContextKey{},
				authInfo{username: username, isAdmin: true}))
			return username, true
		}
		if username != "" {
			user, verified, err := s.store.VerifyUserPassword(r.Context(), username, password)
			if err != nil {
				log.Printf("認証の照合でエラーや: %v", err)
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return "", false
			}
			if verified {
				*r = *r.WithContext(context.WithValue(r.Context(), authContextKey{},
					authInfo{username: user.Username, isAdmin: user.IsAdmin}))
				return user.Username, true
			}
		}
		s.recordAuthFailure(ip)
	}
	log.Printf("認証失敗や: ユーザー %q（接続元 %s）", username, r.RemoteAddr)
	w.Header().Set("WWW-Authenticate", `Basic realm="MonaSync"`)
	http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
	return "", false
}

// authenticateAdmin は authenticate に管理者チェックを足した
// やつや (WishList 06: ユーザー管理は管理者だけや)。通常
// ユーザーは 403 やで。
func (s *Server) authenticateAdmin(w http.ResponseWriter, r *http.Request) (string, bool) {
	username, ok := s.authenticate(w, r)
	if !ok {
		return "", false
	}
	if !isAdminFromContext(r.Context()) {
		http.Error(w, "ユーザー管理は管理者だけやで", http.StatusForbidden)
		return "", false
	}
	return username, true
}

func (s *Server) logXML(direction string, payload []byte) {
	if !s.cfg.DumpXML {
		return
	}
	log.Printf("同期 %s の xml やで:\n%s", direction, string(payload))
}

func decodeRequestBody(r *http.Request) (io.Reader, func(), error) {
	encoding := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	if encoding == "" {
		encoding = strings.ToLower(strings.TrimSpace(r.Header.Get("Encoding")))
	}
	if !strings.Contains(encoding, "gzip") {
		return r.Body, func() {
			_ = r.Body.Close()
		}, nil
	}

	gzipReader, err := gzip.NewReader(r.Body)
	if err != nil {
		return nil, nil, err
	}
	return gzipReader, func() {
		_ = gzipReader.Close()
		_ = r.Body.Close()
	}, nil
}

func encodeResponseWriter(w http.ResponseWriter, r *http.Request) (io.Writer, func(), error) {
	if !strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") {
		return w, func() {}, nil
	}

	w.Header().Set("Content-Encoding", "gzip")
	gzipWriter := gzip.NewWriter(w)
	return gzipWriter, func() {
		_ = gzipWriter.Close()
	}, nil
}

// extractExtraGroups は、リクエスト内の category が "favorite"
// やない全 thread_group の生 XML を改行で連結して返すやつや。
// 自己閉じタグ (<thread_group ... />) や単一引用符属性も正確に扱うため
// encoding/xml.Decoder のトークン走査で切り出すで。
func extractExtraGroups(body []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(body))
	var kept []string
	for {
		before := dec.InputOffset()
		tok, err := dec.Token()
		if err != nil {
			break
		}
		start, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(start.Name.Local, "thread_group") {
			continue
		}
		isFavorite := false
		for _, attr := range start.Attr {
			if strings.EqualFold(attr.Name.Local, "category") &&
				strings.EqualFold(strings.TrimSpace(attr.Value), "favorite") {
				isFavorite = true
				break
			}
		}
		if err := dec.Skip(); err != nil {
			break
		}
		after := dec.InputOffset()
		if isFavorite || before < 0 || after > int64(len(body)) || after <= before {
			continue
		}
		raw := body[before:after]
		if idx := bytes.IndexByte(raw, '<'); idx >= 0 {
			raw = raw[idx:]
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, "\n")
}
