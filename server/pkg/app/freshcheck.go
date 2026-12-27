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
	// 取得の上限や。お気に入りリストは ~90 スレ; 全部並列で
	// 5ch を叩くのは行儀悪いし 403 の危険もあるから、チェックは
	// 小さなプールでリストを歩くで
	freshCheckConcurrency = 4
	// freshCheckTimeout はチェック1回全体の上限や。個々の取得は
	// pkg/dat の中で自分の (ずっと短い) 予算を持っとる; この
	// 上限は病的な実行が居座るのを止めるだけやで
	freshCheckTimeout = 3 * time.Minute
)

// freshCheckStatus はオンデマンドの「新着チェック」ジョブの
// ユーザーごとの状態や (WishList 06)。メモリの中だけに住む:
// ジョブは純粋に管理画面の
// 便利機能やから、サーバー再起動で最後の結果が消えても構わん
// のや。チェックは常にボタンから始まる — スケジュールや
// 自動の巡回はあらへんで
type freshCheckStatus struct {
	Running bool `json:"running"`
	Total   int  `json:"total"`
	Checked int  `json:"checked"`
	WithNew int  `json:"with_new"`
	Failed  int  `json:"failed"`
	// FailedDB は Failed の内数で、DB ロック失敗だけを数えるんや。
	// Failed は合計のまま（fetch 失敗＋Stale＋DB エラー）やで。
	FailedDB   int       `json:"failed_db"`
	StartedAt   time.Time `json:"-"`
	FinishedAt  time.Time `json:"-"`
	EverRan     bool      `json:"-"` // 少なくとも1回は実行が終わっとるかどうかや
	ResultShown bool      `json:"-"` // 完了結果バナーを表示済みかどうかや (WishList 48)
}

// freshStatusSnapshot は username の新着チェック状態を返すんや。
// 他人の状態は見えへん (WishList 06)。
func (s *Server) freshStatusSnapshot(username string) freshCheckStatus {
	s.fresh.mu.Lock()
	defer s.fresh.mu.Unlock()
	return s.fresh.status[username]
}

// consumeFreshStatusForDisplay は管理画面の描画用に新着チェック状態を返すで。
// 完了済みかつ未表示の結果があるとき、今回だけ表示するスナップショット（ResultShown=false）
// を返し、サーバー側の状態は表示済み（ResultShown=true）へ進めるんや（WishList 48）。
// 実行中（Running=true）の間は消費せえへん。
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

// updateFreshStatusEpoch は、世代が進んどったら (ユーザーが
// 消されたら) 何も書かへんのや。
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
// 進めるんや (ユーザー削除時や)。実行中のジョブの書き戻しも
// 世代不一致で止まるで。
func (s *Server) forgetFreshStatus(username string) {
	s.fresh.mu.Lock()
	defer s.fresh.mu.Unlock()
	delete(s.fresh.status, username)
	if s.fresh.epoch == nil {
		s.fresh.epoch = make(map[string]int64)
	}
	s.fresh.epoch[username]++
}

// startFreshCheck は、既に走っとるか DAT サービスが使えん
// 場合を除いてバックグラウンドジョブを起動して、新しい
// ジョブが始まったかどうかを返すやつや。ジョブはどの
// リクエストからも切り離して走る: 取得するお気に入りが
// ~90 件あると HTTP サーバーの 15s WriteTimeout には収まらん
// から、開始ハンドラは即座に戻って、管理画面が代わりに
// ステータスエンドポイントをポーリングするで
func (s *Server) startFreshCheck(username string) bool {
	if s.dat == nil {
		return false
	}
	// 同時実行は全体で1つだけや (5ch を叩くプールは共有やからな)。
	// 走っとるのが他人のジョブでも、自分の開始は断られるんや —
	// ただしステータス表示は自分のもんだけやから、他人の
	// ジョブの中身は見えへんで (WishList 06)。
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
	// freshOutcomeDBError は DB ロック失敗だけの分類や。
	// Stale は freshOutcomeFailed のまま（Failed の意味は変えへん）。
	freshOutcomeDBError
)

// applyFreshOutcome は outcome 1 件をステータスに畳み込むんや。
// Failed は合計のまま残して、DB エラーだけ FailedDB にも数えるで。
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

// isFreshDBLockedError は DB ロック失敗かどうかや。store 層の
// isDatabaseLockedError と同じ判定文字列や（store の非公開関数を
// app からは呼べへんから、直書きしとるで。変えるときは両方いっしょに
// 変えるんや）。
func isFreshDBLockedError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "SQLITE_BUSY")
}

// checkThreadFresh は1スレの DAT を取って、ライブなレス数を
// UpdateThreadProgress 経由で store に畳み込むやつや。上がって
// ええのは Count — 既知の総数 — だけや: チェックはサーバーが
// レスを学習しとるだけで、誰かが読んどるわけやないから、
// Read と Now (読み位置) はそのまま通す。どのカウンタも
// max-merge やから、この実行のスナップショットを取った後に
// ChMate の同期がカウンタを上げとっても、チェックが何かを
// 後退させることは絶対あらへんで
func (s *Server) checkThreadFresh(ctx context.Context, username string, record store.ThreadRecord) freshOutcome {
	result, err := s.dat.Fetch(ctx, record.URL)
	if err != nil {
		log.Printf("新着チェック: %s 取れんかったわ: %v", record.URL, err)
		return freshOutcomeFailed
	}
	if result.Stale {
		// 古い中身はキャッシュの残りもんで、ライブなスレの証拠
		// やない; 「新着なし」やなく未確認として数えるで
		return freshOutcomeFailed
	}

	// 総数は最後のレスの番号であって、生き残ったレスの数やない:
	// store のカウンタ (と ChMate のも) はレス番号単位やし、
	// 生の形が削除レスの行を落とす板 (したらば) では両者は
	// 食い違うんや
	total := int64(result.Thread.LastPostNumber())

	// DAT落ちの印を記録するで (スレ一覧の表示フィルタ用): 現行 DAT
	// が無くて過去ログ倉庫 (oyster) から取れたら立つ、現行 DAT が
	// 取れたら外れる。総数が 1000 に届いとったらそれも立つ —
	// 1000件いったスレはもう書き込めへんから DAT落ち扱いや
	// (したらばには過去ログ倉庫があらへんから、こっちの条件だけが
	// したらばの DAT落ち判定になるで)。Stale (取得失敗でキャッシュ)
	// のときは上で弾いとるから、ここでは触らへん — 不明なまま
	// 残すで。
	// ここの失敗はログだけで Failed には数えへん：DAT落ち印の
	// 付け外しだけで、カウンタの新着判定には影響せえへんからな。
	if err := s.store.SetThreadArchived(ctx, username, record.URL, result.Source == dat.SourceOyster || total >= 1000); err != nil {
		log.Printf("新着チェック: %s DAT落ちの印付けられんかったわ: %v", record.URL, err)
	}
	outcome := freshOutcomeNone
	if total > record.Count {
		outcome = freshOutcomeNew
	}
	if _, err := s.store.UpdateThreadProgress(ctx, username, record.URL, record.Read, record.Now, total); err != nil {
		log.Printf("新着チェック: %s 更新できんかったわ: %v", record.URL, err)
		// DB ロック失敗だけ別分類にするんや。ctx キャンセルや
		// その他の DB エラーは今まで通り Failed やで。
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
