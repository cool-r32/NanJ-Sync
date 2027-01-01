package app

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/dbopen"
	"github.com/romtenma/monasync/pkg/store"
)

const (
	// freshCheckConcurrency は新着チェック中に同時に走る DAT
	// 取得の上限。お気に入りリストは ~90 スレ; すべて並列で
	// 5ch へアクセスするのは行儀が悪く 403 の危険もあるため、チェックは
	// 小さなプールでリストを巡回する。
	freshCheckConcurrency = 4
	// freshCheckTimeout はチェック1回全体の上限。個々の取得は
	// pkg/dat の中でより短い独自の上限を持つ; この
	// 上限は異常な実行が居座るのを止めるだけのもの。
	freshCheckTimeout = 3 * time.Minute
)

// freshCheckStatus はオンデマンドの「新着チェック」ジョブの
// ユーザーごとの状態 (WishList 06)。メモリ内のみに保持する:
// ジョブは純粋に管理画面の
// 便利機能であり、サーバー再起動で最後の結果が消えても構わない。
// チェックは常にボタン操作から始まる — スケジュールや
// 自動の巡回は無い。
type freshCheckStatus struct {
	Running bool `json:"running"`
	Total   int  `json:"total"`
	Checked int  `json:"checked"`
	WithNew int  `json:"with_new"`
	Failed  int  `json:"failed"`
	// FailedDB は Failed の内数で、DB ロック失敗だけを数える。
	// Failed は合計のまま（fetch 失敗＋Stale＋DB エラー）。
	FailedDB    int       `json:"failed_db"`
	AutoAdded   int       `json:"auto_added"`
	StartedAt   time.Time `json:"-"`
	FinishedAt  time.Time `json:"-"`
	EverRan     bool      `json:"-"` // 少なくとも1回は実行が終わっているかどうか
	ResultShown bool      `json:"-"` // 完了結果バナーを表示済みかどうか (WishList 48)
}

// freshStatusSnapshot は username の新着チェック状態を返す。
// 他人の状態は見えない (WishList 06)。
func (s *Server) freshStatusSnapshot(username string) freshCheckStatus {
	s.fresh.mu.Lock()
	defer s.fresh.mu.Unlock()
	return s.fresh.status[username]
}

// consumeFreshStatusForDisplay は管理画面の描画用に新着チェック状態を返す。
// 完了済みかつ未表示の結果があるとき、今回だけ表示するスナップショット（ResultShown=false）
// を返し、サーバー側の状態は表示済み（ResultShown=true）へ進める（WishList 48）。
// 実行中（Running=true）の間は消費しない。
func (s *Server) consumeFreshStatusForDisplay(username string) freshCheckStatus {
	s.fresh.mu.Lock()
	defer s.fresh.mu.Unlock()
	st, ok := s.fresh.status[username]
	if !ok {
		return freshCheckStatus{}
	}
	if !st.Running && st.EverRan && !st.ResultShown {
		shown := st
		shown.ResultShown = true
		s.fresh.status[username] = shown
	}
	return st
}

func (s *Server) updateFreshStatus(username string, fn func(*freshCheckStatus)) {
	s.updateFreshStatusEpoch(username, s.freshEpochOf(username), fn)
}

func (s *Server) freshEpochOf(username string) int64 {
	s.fresh.mu.Lock()
	defer s.fresh.mu.Unlock()
	return s.fresh.epoch[username]
}

// updateFreshStatusEpoch は、世代が進んでいたら (ユーザーが
// 削除されていたら) 何も書き込まない。
func (s *Server) updateFreshStatusEpoch(username string, epoch int64, fn func(*freshCheckStatus)) {
	s.fresh.mu.Lock()
	defer s.fresh.mu.Unlock()
	if s.fresh.epoch[username] != epoch {
		return
	}
	if s.fresh.status == nil {
		s.fresh.status = make(map[string]freshCheckStatus)
	}
	status := s.fresh.status[username]
	fn(&status)
	s.fresh.status[username] = status
}

// forgetFreshStatus はユーザーの新着チェック状態を消して世代を
// 進める (ユーザー削除時)。実行中のジョブの書き戻しも
// 世代不一致で止まる。
func (s *Server) forgetFreshStatus(username string) {
	s.fresh.mu.Lock()
	defer s.fresh.mu.Unlock()
	delete(s.fresh.status, username)
	if s.fresh.epoch == nil {
		s.fresh.epoch = make(map[string]int64)
	}
	s.fresh.epoch[username]++
}

// startFreshCheck は、既に実行中か DAT サービスが利用できない
// 場合を除いてバックグラウンドジョブを起動し、新しい
// ジョブが始まったかどうかを返す。ジョブはどの
// リクエストからも切り離して走る: 取得するお気に入りが
// ~90 件あると HTTP サーバーの 15s WriteTimeout に収まらない
// ため、開始ハンドラは即座に返り、管理画面が代わりに
// ステータスエンドポイントをポーリングする。
func (s *Server) startFreshCheck(username string) bool {
	if s.dat == nil {
		return false
	}
	// 同時実行は全体で1つだけ (5ch へアクセスするプールは共有のため)。
	// 実行中なのが他人のジョブでも、自分の開始は断られる —
	// ただしステータス表示は自分の分だけのため、他人の
	// ジョブの中身は見えない (WishList 06)。
	s.fresh.mu.Lock()
	if s.fresh.running {
		s.fresh.mu.Unlock()
		return false
	}
	s.fresh.running = true
	if s.fresh.status == nil {
		s.fresh.status = make(map[string]freshCheckStatus)
	}
	s.fresh.status[username] = freshCheckStatus{Running: true, StartedAt: time.Now()}
	epoch := s.fresh.epoch[username]
	s.fresh.mu.Unlock()

	baseCtx := s.serverBaseContext()
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, freshCheckTimeout)
		defer cancel()
		s.runFreshCheck(ctx, username, epoch)
	}()
	return true
}

func (s *Server) serverBaseContext() context.Context {
	s.lifecycle.mu.RLock()
	ctx := s.lifecycle.ctx
	s.lifecycle.mu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (s *Server) runFreshCheck(ctx context.Context, username string, epoch int64) {
	defer func() {
		s.fresh.mu.Lock()
		s.fresh.running = false
		if s.fresh.epoch[username] == epoch && s.fresh.status != nil {
			st := s.fresh.status[username]
			st.Running = false
			st.FinishedAt = time.Now()
			st.EverRan = true
			st.ResultShown = false
			s.fresh.status[username] = st
		}
		s.fresh.mu.Unlock()
	}()

	threads, err := s.store.ListThreads(ctx, username)
	if err != nil {
		log.Printf("新着チェック: スレ一覧取れんかったわ: %v", err)
		s.updateFreshStatusEpoch(username, epoch, func(st *freshCheckStatus) {
			st.Failed++
			st.FailedDB++
		})
		return
	}
	s.updateFreshStatusEpoch(username, epoch, func(st *freshCheckStatus) { st.Total = len(threads) })

	// 返信検出用データ（自分の確定済みレス番号と NG 設定）をジョブ開始時に 1 回だけ集約する。
	threadURLs := make([]string, len(threads))
	for i, record := range threads {
		threadURLs[i] = record.URL
	}
	ownByThread, ownErr := s.store.ListUserPostNumbersByThreads(ctx, username, threadURLs)
	if ownErr != nil {
		log.Printf("新着チェック: 自分のレス番号取得失敗: %v", ownErr)
	}
	ngSnap := s.loadReplyNGSnapshot(ctx, username)

	jobs := make(chan store.ThreadRecord)
	var wg sync.WaitGroup
	for i := 0; i < freshCheckConcurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for record := range jobs {
				ownNums := ownByThread[dat.CanonicalThreadIdentity(record.URL)]
				outcome, _, _ := s.checkThreadFreshInternal(ctx, username, record, ownNums, ngSnap, true)
				s.updateFreshStatusEpoch(username, epoch, func(st *freshCheckStatus) {
					applyFreshOutcome(st, outcome)
				})
			}
		}()
	}

feed:
	for _, record := range threads {
		select {
		case jobs <- record:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	s.runAutoNextSearchForBulk(ctx, username, epoch)
}

type freshOutcome int

const (
	freshOutcomeNone freshOutcome = iota
	freshOutcomeNew
	freshOutcomeFailed
	// freshOutcomeDBError は DB ロック失敗だけの分類。
	// Stale は freshOutcomeFailed のまま（Failed の意味は変えない）。
	freshOutcomeDBError
)

// applyFreshOutcome は outcome 1 件をステータスに反映する。
// Failed は合計のまま残し、DB エラーだけ FailedDB にも数える。
func applyFreshOutcome(st *freshCheckStatus, outcome freshOutcome) {
	st.Checked++
	switch outcome {
	case freshOutcomeNew:
		st.WithNew++
	case freshOutcomeFailed:
		st.Failed++
	case freshOutcomeDBError:
		st.Failed++
		st.FailedDB++
	}
}

// isFreshDBLockedError は DB ロック失敗かどうかを判定する。
func isFreshDBLockedError(err error) bool {
	return dbopen.IsBusy(err)
}

// checkThreadFresh は1スレの DAT を取得し、ライブなレス数を
// UpdateThreadProgress 経由で store に反映する。
func (s *Server) checkThreadFresh(ctx context.Context, username string, record store.ThreadRecord) freshOutcome {
	outcome, _ := s.checkThreadFreshWithDelta(ctx, username, record)
	return outcome
}

// checkThreadFreshWithDelta は1スレの DAT を取得し、ライブなレス数を
// UpdateThreadProgress 経由で store に反映した上で、判定結果と増加レス数を返す。
// 増加させてよいのは Count（既知の総数）だけで、Read と Now はそのまま渡す。
// 各カウンタは max-merge のため、ChMate の同期がカウンタを進めていても後退しない。
func (s *Server) checkThreadFreshWithDelta(ctx context.Context, username string, record store.ThreadRecord) (freshOutcome, int64) {
	ownNums, err := s.store.ListUserThreadPostNumbers(ctx, username, record.URL)
	if err != nil {
		log.Printf("新着チェック: %s 自分のレス番号取得失敗: %v", record.URL, err)
	}
	var ngSnap replyNGSnapshot
	if len(ownNums) > 0 {
		ngSnap = s.loadReplyNGSnapshot(ctx, username)
	}
	outcome, delta, _ := s.checkThreadFreshInternal(ctx, username, record, ownNums, ngSnap, true)
	return outcome, delta
}

func (s *Server) checkThreadFreshInternal(ctx context.Context, username string, record store.ThreadRecord, ownNums []int, ngSnap replyNGSnapshot, updateReplies bool) (freshOutcome, int64, *dat.Result) {
	result, err := s.dat.Fetch(ctx, record.URL)
	if err != nil {
		log.Printf("新着チェック: %s 取れんかったわ: %v", record.URL, err)
		return freshOutcomeFailed, 0, nil
	}
	if result.Stale {
		// 古い内容はキャッシュの残りであり、ライブなスレの証拠
		// ではない; 「新着なし」ではなく未確認として数える
		return freshOutcomeFailed, 0, nil
	}

	// 総数は最後のレスの番号であって、残存しているレスの数ではない:
	// store のカウンタ (および ChMate のもの) はレス番号単位であり、
	// 生データが削除レスの行を落とす板 (したらば) では両者は
	// 食い違う。
	total := int64(result.Thread.LastPostNumber())

	// DAT落ちの印を記録する (スレ一覧の表示フィルタ用): 現行 DAT
	// が無く過去ログ倉庫 (oyster) から取得できたら立て、現行 DAT が
	// 取得できたら外す。総数が 1000 に届いている場合も立てる —
	// 1000件に達したスレはもう書き込めないため DAT落ち扱いとする
	// (したらばには過去ログ倉庫が無いため、この条件だけが
	// したらばの DAT落ち判定になる)。Stale (取得失敗でキャッシュ)
	// のときは上で弾いているため、ここでは触らず不明なまま
	// 残す。
	// ここでの失敗はログのみで Failed には数えない: DAT落ち印の
	// 付け外しだけで、カウンタの新着判定には影響しないため。
	if err := s.store.SetThreadArchived(ctx, username, record.URL, result.Source == dat.SourceOyster || total >= 1000); err != nil {
		log.Printf("新着チェック: %s DAT落ちの印付けられんかったわ: %v", record.URL, err)
	}
	outcome := freshOutcomeNone
	var delta int64
	if total > record.Count {
		outcome = freshOutcomeNew
		delta = total - record.Count
	}
	if _, err := s.store.UpdateThreadProgress(ctx, username, record.URL, record.Read, record.Now, total); err != nil {
		log.Printf("新着チェック: %s 更新できんかったわ: %v", record.URL, err)
		// DB ロック失敗だけ別分類にする。ctx キャンセルや
		// その他の DB エラーは従来通り Failed とする。
		if isFreshDBLockedError(err) {
			return freshOutcomeDBError, 0, result
		}
		return freshOutcomeFailed, 0, result
	}
	if updateReplies {
		s.updateThreadRepliesFromDAT(ctx, username, record.URL, result.Thread.Posts, ownNums, ngSnap)
	}
	return outcome, delta, result
}

func (s *Server) cachedLastPostNumber(ctx context.Context, threadURL string) int {
	if s.dat == nil || threadURL == "" {
		return 0
	}
	cached, found, err := s.dat.FetchCached(ctx, threadURL)
	if err != nil || !found || cached == nil || cached.Thread == nil {
		return 0
	}
	return cached.Thread.LastPostNumber()
}

// refreshThreadAfterPost は書き込み成功後にそのスレの最新 DAT を再取得して
// キャッシュと総レス数を更新し、送信本文に一致した自分のレス番号と取得結果を返す（特定不能時は 0）。
// 失敗時は (0, nil) を返し、書き込み成功応答を妨げない。
func (s *Server) refreshThreadAfterPost(ctx context.Context, username, threadURL, postedBody string, prevCachedLast int) (int, *dat.Result) {
	if s.dat == nil || s.store == nil || threadURL == "" {
		return 0, nil
	}
	record, found, err := s.store.GetThread(ctx, username, threadURL)
	if err != nil {
		log.Printf("書き込み後の再取得: スレ取得失敗 %s: %v", threadURL, err)
		return 0, nil
	}
	if !found {
		return 0, nil
	}
	_, _, result := s.checkThreadFreshInternal(ctx, username, record, nil, replyNGSnapshot{}, false)
	if result == nil || result.Stale || result.Thread == nil {
		return 0, nil
	}
	return dat.MatchPostedNumber(result.Thread.Posts, postedBody, prevCachedLast, dat.IsShitarabaURL(threadURL)), result
}

// handleSingleFreshCheck は登録済みスレ1件だけを対象に同期的に新着チェックを実行する。
// 一括チェックの実行状態（s.fresh.running / s.fresh.status）には一切干渉しない。
func (s *Server) handleSingleFreshCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	threadURL := strings.TrimSpace(r.FormValue("url"))
	if threadURL == "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	record, found, err := s.store.GetThread(r.Context(), username, threadURL)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		log.Printf("単一新着チェック: スレ取得失敗: %v", err)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}

	message := "新着チェックはこのサーバーでは使えんのや"
	if s.dat != nil {
		outcome, delta := s.checkThreadFreshWithDelta(r.Context(), username, record)
		switch outcome {
		case freshOutcomeNew:
			message = fmt.Sprintf("新着チェックしたで（新着 %d 件や）", delta)
		case freshOutcomeNone:
			message = "新着チェックしたで（新着なしや）"
		default:
			message = "新着取れんかったわ…"
		}
		if latest, found, lerr := s.store.GetThread(r.Context(), username, threadURL); lerr == nil && found && latest.IsDead() {
			if added := s.runAutoNextSearchForSingle(r.Context(), username, latest); len(added) > 0 {
				if len(added) == 1 {
					message += "（次スレ「" + added[0] + "」を自動追加したで）"
				} else {
					message += fmt.Sprintf("（次スレ %d 件を自動追加したで）", len(added))
				}
			}
		}
	}

	base := "/thread?url=" + url.QueryEscape(threadURL)
	filterKind := strings.TrimSpace(r.FormValue("filter"))
	filterValue := r.FormValue("fv")
	if filterValue != "" && (filterKind == "id" || filterKind == "watchoi" || filterKind == "name" || filterKind == "trip") {
		base += "&filter=" + url.QueryEscape(filterKind) + "&fv=" + url.QueryEscape(filterValue)
	}
	redirectWithFlash(w, r, base, "message", message)
}

func (s *Server) handleFreshCheckStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	message := "新着チェック始めたで"
	switch {
	case s.dat == nil:
		message = "新着チェックはこのサーバーでは使えんのや"
	case !s.startFreshCheck(username):
		message = "新着チェックはもう走っとるで"
	}
	http.Redirect(w, r, redirectTarget(r, message), http.StatusSeeOther)
}

func (s *Server) handleFreshCheckStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticateSession(w, r)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, s.freshStatusSnapshot(username))
}
