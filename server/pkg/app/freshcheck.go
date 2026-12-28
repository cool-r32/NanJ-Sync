package app

import (
	"context"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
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
	FailedDB   int       `json:"failed_db"`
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

	jobs := make(chan store.ThreadRecord)
	var wg sync.WaitGroup
	for i := 0; i < freshCheckConcurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for record := range jobs {
				outcome := s.checkThreadFresh(ctx, username, record)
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

// isFreshDBLockedError は DB ロック失敗かどうかを判定する。store 層の
// isDatabaseLockedError と同じ判定文字列（store の非公開関数を
// app からは呼べないため直書きしている。変更時は両方同時に
// 変更する）。
func isFreshDBLockedError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "SQLITE_BUSY")
}

// checkThreadFresh は1スレの DAT を取得し、ライブなレス数を
// UpdateThreadProgress 経由で store に反映する。増加させて
// よいのは Count — 既知の総数 — だけである: チェックはサーバーが
// レスを学習しているだけで、誰かが読んでいるわけではないため、
// Read と Now (読み位置) はそのまま渡す。各カウンタは
// max-merge のため、この実行のスナップショット取得後に
// ChMate の同期がカウンタを進めていても、チェックが値を
// 後退させることは決してない。
func (s *Server) checkThreadFresh(ctx context.Context, username string, record store.ThreadRecord) freshOutcome {
	result, err := s.dat.Fetch(ctx, record.URL)
	if err != nil {
		log.Printf("新着チェック: %s 取れんかったわ: %v", record.URL, err)
		return freshOutcomeFailed
	}
	if result.Stale {
		// 古い内容はキャッシュの残りであり、ライブなスレの証拠
		// ではない; 「新着なし」ではなく未確認として数える
		return freshOutcomeFailed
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
	if total > record.Count {
		outcome = freshOutcomeNew
	}
	if _, err := s.store.UpdateThreadProgress(ctx, username, record.URL, record.Read, record.Now, total); err != nil {
		log.Printf("新着チェック: %s 更新できんかったわ: %v", record.URL, err)
		// DB ロック失敗だけ別分類にする。ctx キャンセルや
		// その他の DB エラーは従来通り Failed とする。
		if isFreshDBLockedError(err) {
			return freshOutcomeDBError
		}
		return freshOutcomeFailed
	}
	return outcome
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
