package app

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"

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
	Running    bool      `json:"running"`
	Total      int       `json:"total"`
	Checked    int       `json:"checked"`
	WithNew    int       `json:"with_new"`
	Failed     int       `json:"failed"`
	StartedAt  time.Time `json:"-"`
	FinishedAt time.Time `json:"-"`
	EverRan    bool      `json:"-"` // 少なくとも1回は実行が終わっとるかどうかや
}

// freshStatusSnapshot は username の新着チェック状態を返すんや。
// 他人の状態は見えへん (WishList 06)。
func (s *Server) freshStatusSnapshot(username string) freshCheckStatus {
	s.freshMu.Lock()
	defer s.freshMu.Unlock()
	return s.fresh[username]
}

func (s *Server) updateFreshStatus(username string, fn func(*freshCheckStatus)) {
	s.updateFreshStatusEpoch(username, s.freshEpochOf(username), fn)
}

func (s *Server) freshEpochOf(username string) int64 {
	s.freshMu.Lock()
	defer s.freshMu.Unlock()
	return s.freshEpoch[username]
}

// updateFreshStatusEpoch は、世代が進んどったら (ユーザーが
// 消されたら) 何も書かへんのや。
func (s *Server) updateFreshStatusEpoch(username string, epoch int64, fn func(*freshCheckStatus)) {
	s.freshMu.Lock()
	defer s.freshMu.Unlock()
	if s.freshEpoch[username] != epoch {
		return
	}
	if s.fresh == nil {
		s.fresh = make(map[string]freshCheckStatus)
	}
	status := s.fresh[username]
	fn(&status)
	s.fresh[username] = status
}

// forgetFreshStatus はユーザーの新着チェック状態を消して世代を
// 進めるんや (ユーザー削除時や)。実行中のジョブの書き戻しも
// 世代不一致で止まるで。
func (s *Server) forgetFreshStatus(username string) {
	s.freshMu.Lock()
	defer s.freshMu.Unlock()
	delete(s.fresh, username)
	if s.freshEpoch == nil {
		s.freshEpoch = make(map[string]int64)
	}
	s.freshEpoch[username]++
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
	s.freshMu.Lock()
	if s.freshRunning {
		s.freshMu.Unlock()
		return false
	}
	s.freshRunning = true
	if s.fresh == nil {
		s.fresh = make(map[string]freshCheckStatus)
	}
	s.fresh[username] = freshCheckStatus{Running: true, StartedAt: time.Now()}
	s.freshMu.Unlock()

	epoch := s.freshEpochOf(username)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), freshCheckTimeout)
		defer cancel()
		s.runFreshCheck(ctx, username, epoch)
	}()
	return true
}

func (s *Server) runFreshCheck(ctx context.Context, username string, epoch int64) {
	defer func() {
		s.freshMu.Lock()
		s.freshRunning = false
		s.freshMu.Unlock()
		s.updateFreshStatusEpoch(username, epoch, func(st *freshCheckStatus) {
			st.Running = false
			st.FinishedAt = time.Now()
			st.EverRan = true
		})
	}()

	threads, err := s.store.ListThreads(ctx, username)
	if err != nil {
		log.Printf("新着チェック: スレ一覧取れんかったわ: %v", err)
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
					st.Checked++
					switch outcome {
					case freshOutcomeNew:
						st.WithNew++
					case freshOutcomeFailed:
						st.Failed++
					}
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
)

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
	outcome := freshOutcomeNone
	if total > record.Count {
		outcome = freshOutcomeNew
	}
	if _, err := s.store.UpdateThreadProgress(ctx, username, record.URL, record.Read, record.Now, total); err != nil {
		log.Printf("新着チェック: %s 更新できんかったわ: %v", record.URL, err)
		return freshOutcomeFailed
	}
	return outcome
}

func (s *Server) handleFreshCheckStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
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
	http.Redirect(w, r, "/?message="+url.QueryEscape(message), http.StatusSeeOther)
}

func (s *Server) handleFreshCheckStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.freshStatusSnapshot(username))
}
