package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/syncxml"
)

// mapDatFetcher は新着チェック用に URL ごとの固定結果を返す。
type mapDatFetcher struct {
	results map[string]*dat.Result
	errs    map[string]error
}

func (m mapDatFetcher) Fetch(_ context.Context, threadURL string) (*dat.Result, error) {
	if err, ok := m.errs[threadURL]; ok {
		return nil, err
	}
	if result, ok := m.results[threadURL]; ok {
		return result, nil
	}
	return nil, errors.New("unexpected fetch: " + threadURL)
}

func (m mapDatFetcher) FetchCached(_ context.Context, threadURL string) (*dat.Result, bool, error) {
	if result, ok := m.results[threadURL]; ok {
		return result, true, nil
	}
	return nil, false, nil
}

func datResultWithPosts(n int) *dat.Result {
	posts := make([]dat.Post, 0, n)
	for i := 1; i <= n; i++ {
		posts = append(posts, dat.Post{Number: i, Name: "名無しさん", Body: "x"})
	}
	return &dat.Result{Thread: &dat.Thread{Title: "t", Posts: posts}, Source: dat.SourceDat}
}

const (
	freshThreadNew   = "https://example.com/test/read.cgi/board/101/"
	freshThreadAhead = "https://example.com/test/read.cgi/board/102/"
	freshThreadKnown = "https://example.com/test/read.cgi/board/103/"
	freshThreadErr   = "https://example.com/test/read.cgi/board/104/"
	freshThreadStale = "https://example.com/test/read.cgi/board/105/"
)

// seed は ChMate の形：Now は Read のミラー（読み位置）で、
// Count が既知の総数を運ぶ。
func seedFreshThreads(t *testing.T, srv *Server) {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: freshThreadNew, Title: "has news", Read: 2, Now: 2, Count: 2},
			{ID: "2", URL: freshThreadAhead, Title: "store ahead", Read: 1, Now: 1, Count: 10},
			{ID: "3", URL: freshThreadKnown, Title: "known total covers dat", Read: 3, Now: 3, Count: 8},
			{ID: "4", URL: freshThreadErr, Title: "fetch fails", Read: 0, Now: 0, Count: 1},
			{ID: "5", URL: freshThreadStale, Title: "stale cache", Read: 3, Now: 3, Count: 3},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1,2,3,4,5"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
}

// 新着チェックは、生きているレス総数を max ガード付き進捗更新で
// Count に畳み込む：Count は上がってもよいが、Read と Now —
// つまり読み位置 — は絶対に動かず、何も後ろには戻らない。
// 「新着」の判定は既知総数の Count に対して行う：DAT が
// Now より大きくても Count 以下なら新着ではない。Now は読者が
// 止まった位置のミラーに過ぎないためである。
func TestRunFreshCheck(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	stale := datResultWithPosts(3)
	stale.Stale = true
	srv.dat = mapDatFetcher{
		results: map[string]*dat.Result{
			freshThreadNew:   datResultWithPosts(5),
			freshThreadAhead: datResultWithPosts(4),
			freshThreadKnown: datResultWithPosts(6),
			freshThreadStale: stale,
		},
		errs: map[string]error{
			freshThreadErr: errors.New("boom"),
		},
	}
	seedFreshThreads(t, srv)

	srv.runFreshCheck(context.Background(), "user", srv.freshEpochOf("user"))

	status := srv.freshStatusSnapshot("user")
	if status.Running {
		t.Fatal("job should be finished after runFreshCheck returns")
	}
	if status.Total != 5 || status.Checked != 5 {
		t.Fatalf("total/checked = %d/%d, want 5/5", status.Total, status.Checked)
	}
	if status.WithNew != 1 {
		t.Fatalf("with_new = %d, want 1 (only the count 2→5 thread)", status.WithNew)
	}
	if status.Failed != 2 {
		t.Fatalf("failed = %d, want 2 (fetch error + stale)", status.Failed)
	}

	ctx := context.Background()
	assertCounters := func(url string, read, now, count int64) {
		t.Helper()
		record, found, err := srv.store.GetThread(ctx, "user", url)
		if err != nil || !found {
			t.Fatalf("GetThread %s: found=%v err=%v", url, found, err)
		}
		if record.Read != read || record.Now != now || record.Count != count {
			t.Fatalf("%s counters = %d/%d/%d, want %d/%d/%d", url, record.Read, record.Now, record.Count, read, now, count)
		}
	}
	// 新着レスは Count にだけ畳み込む。読み位置
	// （Read/Now）には触らない — チェックで既読にしたり、
	// 読者が進んだ扱いにしたりしてはならない。
	assertCounters(freshThreadNew, 2, 2, 5)
	// store の既知総数は DAT より先行していた（10 > 4）：
	// max ガードが 10 を守る。
	assertCounters(freshThreadAhead, 1, 1, 10)
	// DAT（6）は Now（3）を超えるが既知総数（8）は超えない：
	// 新着ではなく、Count は 8 のまま。
	assertCounters(freshThreadKnown, 3, 3, 8)
	// 失敗したらレコードはそのまま。
	assertCounters(freshThreadErr, 0, 0, 1)
	assertCounters(freshThreadStale, 3, 3, 3)
}

// blockingDatFetcher は解放されるまで全 fetch を止める。そのためテストが
// 実行中のジョブを観察できる。
type blockingDatFetcher struct {
	release chan struct{}
}

func (b blockingDatFetcher) Fetch(ctx context.Context, _ string) (*dat.Result, error) {
	select {
	case <-b.release:
		return datResultWithPosts(1), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b blockingDatFetcher) FetchCached(_ context.Context, _ string) (*dat.Result, bool, error) {
	return nil, false, nil
}

func TestFreshCheckStartRejectsConcurrentRunAndReportsStatus(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	fetcher := blockingDatFetcher{release: make(chan struct{})}
	srv.dat = fetcher
	seedFreshThreads(t, srv)

	if !srv.startFreshCheck("user") {
		t.Fatal("first startFreshCheck should start the job")
	}
	if srv.startFreshCheck("user") {
		t.Fatal("second startFreshCheck must be rejected while a job is running")
	}

	// ステータスエンドポイントは実行中のジョブを JSON で報告する。
	req := httptest.NewRequest(http.MethodGet, "/threads/check-fresh/status", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleFreshCheckStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status endpoint = %d, want 200", rec.Code)
	}
	var decoded freshCheckStatus
	if err := json.NewDecoder(rec.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !decoded.Running {
		t.Fatal("status should report running=true while the job is parked")
	}

	close(fetcher.release)
	deadline := time.Now().Add(5 * time.Second)
	for srv.freshStatusSnapshot("user").Running {
		if time.Now().After(deadline) {
			t.Fatal("job did not finish after the fetcher was released")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := srv.freshStatusSnapshot("user").Checked; got != 5 {
		t.Fatalf("checked = %d, want 5 after release", got)
	}

	// 開始ハンドラは管理画面へリダイレクトで戻る（fetcher は
	// 既に解放済みのため、別のジョブも起動する）。
	post := httptest.NewRequest(http.MethodPost, "/threads/check-fresh", nil)
	attachDefaultSession(t, srv, post)
	postRec := httptest.NewRecorder()
	srv.handleFreshCheckStart(postRec, post)
	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("start handler = %d, want 303", postRec.Code)
	}
	// store を閉じる前に、ハンドラが始めたジョブを完了させる。
	deadline = time.Now().Add(5 * time.Second)
	for srv.freshStatusSnapshot("user").Running {
		if time.Now().After(deadline) {
			t.Fatal("handler-started job did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 管理画面そのものの H1 + チェックボタン：未読数はバッジで出て、
// ボタンは DAT が配線されている時だけ出る。
func TestAdminPageShowsUnreadBadgeAndFreshButton(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv) // B: 既読 1 / レス数 4 → 未読 3； C: 既読 0 / レス数 3 → 未読 3

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleAdminPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// （描画された <span> 形式で数える：裸のクラス名はページの
	// CSS と保存スクリプトにも出てくるため。）
	if got := strings.Count(body, `<span class="unread-badge">3</span>`); got != 2 {
		t.Fatalf("unread badges showing 3 = %d, want 2 (threads B and C)", got)
	}
	if got := strings.Count(body, `class="thread-card has-unread"`); got != 2 {
		t.Fatalf("has-unread cards = %d, want 2", got)
	}
	if !strings.Contains(body, "新着チェック") {
		t.Fatal("admin page should show the fresh-check button when DAT is available")
	}
}

// isFreshDBLockedError は DB ロック失敗の文言だけ拾う。
func TestIsFreshDBLockedError(t *testing.T) {
	locked := []string{
		"update thread: database is locked (5) (SQLITE_BUSY)",
		"database is locked",
		"SQLITE_BUSY",
	}
	for _, msg := range locked {
		if !isFreshDBLockedError(errors.New(msg)) {
			t.Fatalf("isFreshDBLockedError(%q) = false, want true", msg)
		}
	}
	notLocked := []error{
		nil,
		errors.New("boom"),
		errors.New("sql: database is closed"),
		errors.New("context canceled"),
	}
	for _, err := range notLocked {
		if isFreshDBLockedError(err) {
			t.Fatalf("isFreshDBLockedError(%v) = true, want false", err)
		}
	}
}

// applyFreshOutcome は DB エラーを Failed の合計に残したまま、
// FailedDB にも数える。Stale・fetch 失敗は Failed だけ。
func TestApplyFreshOutcome(t *testing.T) {
	var st freshCheckStatus
	applyFreshOutcome(&st, freshOutcomeNew)
	applyFreshOutcome(&st, freshOutcomeFailed)
	applyFreshOutcome(&st, freshOutcomeDBError)
	applyFreshOutcome(&st, freshOutcomeNone)
	if st.Checked != 4 {
		t.Fatalf("checked = %d, want 4", st.Checked)
	}
	if st.WithNew != 1 {
		t.Fatalf("with_new = %d, want 1", st.WithNew)
	}
	if st.Failed != 2 {
		t.Fatalf("failed = %d, want 2 (failed + db error)", st.Failed)
	}
	if st.FailedDB != 1 {
		t.Fatalf("failed_db = %d, want 1", st.FailedDB)
	}
	// Failed は合計のまま：FailedDB はその内数。
	if st.FailedDB > st.Failed {
		t.Fatalf("failed_db (%d) must not exceed failed (%d)", st.FailedDB, st.Failed)
	}
}

// 新着チェック結果の表示は、DB エラーがあるときだけその件数を出す。
// DB エラーが 0 のときは従来通りの表示になる。
func TestFreshResultShowsDBErrorCount(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv)

	getBody := func() string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		srv.handleAdminPage(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		return rec.Body.String()
	}

	srv.fresh.status = map[string]freshCheckStatus{
		"user": {EverRan: true, Total: 5, Checked: 5, WithNew: 1, Failed: 2, FailedDB: 1},
	}
	if body := getBody(); !strings.Contains(body, "うち 1 件は DB の問題やった") {
		t.Fatalf("admin page should show the DB error count, got:\n%s", body)
	}

	srv.fresh.status = map[string]freshCheckStatus{
		"user": {EverRan: true, Total: 5, Checked: 5, WithNew: 1, Failed: 2, FailedDB: 0},
	}
	if body := getBody(); strings.Contains(body, "DB の問題") {
		t.Fatalf("admin page should not mention DB errors when FailedDB is 0, got:\n%s", body)
	}
}

// WishList 48: 新着チェック結果バナー (#fresh-result) は完了直後の 1 回だけ
// 表示し、以降の再読み込みでは出さない。新しいチェックが終わったら再び 1 回だけ
// 表示される。ポーリング・背景 fetch・先読み・実行中表示では消費しない。
func TestFreshResultShownOncePerRun(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	fetcher := blockingDatFetcher{release: make(chan struct{})}
	srv.dat = fetcher
	seedFreshThreads(t, srv)

	getAdmin := func(path string, headers map[string]string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		attachDefaultSession(t, srv, req)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		srv.handleAdminPage(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d", path, rec.Code)
		}
		return rec.Body.String()
	}

	// 1. 実行中はチェック中バナーが出て、結果バナーは出ず消費もされない。
	if !srv.startFreshCheck("user") {
		t.Fatal("startFreshCheck should succeed")
	}
	if body := getAdmin("/", nil); !strings.Contains(body, "新着チェック中やで…") || strings.Contains(body, `id="fresh-result"`) {
		t.Fatalf("while running, want checking banner only")
	}

	// 2. チェック完了を待つ。
	close(fetcher.release)
	deadline := time.Now().Add(5 * time.Second)
	for srv.freshStatusSnapshot("user").Running {
		if time.Now().After(deadline) {
			t.Fatal("fresh check did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 3. ステータスポーリング・背景 fetch・先読みでは結果を消費しない。
	pollReq := httptest.NewRequest(http.MethodGet, "/threads/check-fresh/status", nil)
	attachDefaultSession(t, srv, pollReq)
	pollRec := httptest.NewRecorder()
	srv.handleFreshCheckStatus(pollRec, pollReq)
	if pollRec.Code != http.StatusOK {
		t.Fatalf("status endpoint = %d", pollRec.Code)
	}
	_ = getAdmin("/", map[string]string{"Sec-Fetch-Dest": "empty"})
	_ = getAdmin("/", map[string]string{"Sec-Fetch-Dest": "EMPTY"})
	_ = getAdmin("/", map[string]string{"X-NanJSync-Background": "1"})
	_ = getAdmin("/", map[string]string{"Sec-Purpose": "prefetch"})
	if srv.freshStatusSnapshot("user").ResultShown {
		t.Fatal("polling / background fetch / prefetch must not consume the result banner")
	}

	// 4. 完了後 1 回目の通常描画（自動リロード相当）では #fresh-result が出る。
	if body := getAdmin("/", map[string]string{"Sec-Fetch-Dest": "document"}); !strings.Contains(body, `id="fresh-result"`) {
		t.Fatal("first reload after completion should display #fresh-result")
	}
	if !srv.freshStatusSnapshot("user").ResultShown {
		t.Fatal("ResultShown should be true after first display")
	}

	// 5. 2 回目以降の再読み込み（/ や /?unread=1）では #fresh-result は出ない。
	if body := getAdmin("/", map[string]string{"Sec-Fetch-Dest": "document"}); strings.Contains(body, `id="fresh-result"`) {
		t.Fatal("second reload must not display #fresh-result again")
	}
	if body := getAdmin("/?unread=1", nil); strings.Contains(body, `id="fresh-result"`) {
		t.Fatal("unread view reload must not display #fresh-result again")
	}

	// 6. 新しいチェックを実行して完了したら、再び 1 回だけ表示される。
	srv.dat = stubDatFetcher{result: datResultWithPosts(5)}
	if !srv.startFreshCheck("user") {
		t.Fatal("second startFreshCheck should succeed")
	}
	deadline = time.Now().Add(5 * time.Second)
	for srv.freshStatusSnapshot("user").Running {
		if time.Now().After(deadline) {
			t.Fatal("second fresh check did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if body := getAdmin("/", nil); !strings.Contains(body, `id="fresh-result"`) {
		t.Fatal("first reload after second run should display #fresh-result again")
	}
	if body := getAdmin("/", nil); strings.Contains(body, `id="fresh-result"`) {
		t.Fatal("second reload after second run must not display #fresh-result again")
	}
}

func TestFreshResultConsumptionIsolatedPerUser(t *testing.T) {
	srv := multiUserServer(t)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	for _, u := range []string{"alice", "bob"} {
		srv.updateFreshStatus(u, func(st *freshCheckStatus) {
			st.EverRan = true
			st.Total = 3
			st.Checked = 3
			st.WithNew = 1
		})
	}

	// alice が 1 回表示して消費しても、bob の未表示結果は残る。
	reqA := usersAuthedRequest(t, srv, http.MethodGet, "/", "alice", "alice-pass", nil)
	recA := httptest.NewRecorder()
	srv.handleAdminPage(recA, reqA)
	if !strings.Contains(recA.Body.String(), `id="fresh-result"`) {
		t.Fatal("alice should see #fresh-result once")
	}
	if srv.freshStatusSnapshot("bob").ResultShown {
		t.Fatal("consuming alice's result must not affect bob")
	}

	reqB := usersAuthedRequest(t, srv, http.MethodGet, "/", "bob", "bob-pass", nil)
	recB := httptest.NewRecorder()
	srv.handleAdminPage(recB, reqB)
	if !strings.Contains(recB.Body.String(), `id="fresh-result"`) {
		t.Fatal("bob should still see #fresh-result once")
	}
}

// WishList 49 続編: .notice の枠・背景が .notice-state と統一されたため、
// .fresh-checking の個別上書きとクラス付与を撤去する。
func TestFreshRunningBannerBackgroundUnified(t *testing.T) {
	srv := newTabBarTestServer(t)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	srv.updateFreshStatus("user", func(st *freshCheckStatus) {
		st.Running = true
		st.Checked = 2
		st.Total = 5
	})

	_, _, body := doGet(t, srv, "/", srv.handleAdminPage)
	if !strings.Contains(body, `<p class="notice notice-state">新着チェック中やで…`) {
		t.Errorf("admin page missing plain notice-state running banner")
	}
	if strings.Contains(body, "fresh-checking") {
		t.Errorf("admin page must not carry obsolete fresh-checking class or rule")
	}

	// テーマ共有ベース上で .notice と .notice-state の枠・背景が統一されている。
	const unifiedBody = "margin: 0 0 20px; padding: 10px; border: 1px solid var(--line); border-left: 4px solid var(--accent); background: var(--panel); border-radius: 0;"
	if !hasTopbarRule(".notice {", unifiedBody) {
		t.Errorf("base .notice rule must match unified .notice-state style")
	}
	if !hasTopbarRule(".notice-state {", unifiedBody) {
		t.Errorf("base .notice-state rule must remain unified style")
	}

	// 他画面の .notice-state にも fresh-checking が付かない。
	_, _, trashBody := doGet(t, srv, "/trash?error=err", srv.handleTrashPage)
	if strings.Contains(trashBody, "fresh-checking") {
		t.Errorf("trash page must not carry fresh-checking class or rule")
	}
}

func TestHandleSingleFreshCheck(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = mapDatFetcher{
		results: map[string]*dat.Result{
			freshThreadNew:   datResultWithPosts(5), // count 2 -> 5 (+3)
			freshThreadKnown: datResultWithPosts(8), // count 8 -> 8 (+0)
		},
		errs: map[string]error{
			freshThreadErr: errors.New("boom"),
		},
	}
	seedFreshThreads(t, srv)

	// 一括新着チェックが実行中であっても、単一チェックは独立して動作し一括状態を変更しない。
	srv.fresh.mu.Lock()
	srv.fresh.running = true
	srv.fresh.status = map[string]freshCheckStatus{
		"user": {Running: true, Total: 5, Checked: 1},
	}
	srv.fresh.mu.Unlock()

	postCheck := func(form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/threads/check-fresh-one", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		srv.handleSingleFreshCheck(rec, req)
		return rec
	}

	// 新着あり（+3件）＋抽出条件の維持確認。
	rec := postCheck(url.Values{"url": {freshThreadNew}, "filter": {"id"}, "fv": {"ABC123"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("new thread status = %d, want 303", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "filter=id&fv=ABC123") {
		t.Errorf("redirect should preserve filter params: %q", loc)
	}
	if !strings.Contains(loc, "%E6%96%B0%E7%9D%80+3+%E4%BB%B6") {
		t.Errorf("redirect should report 3 new posts: %q", loc)
	}
	record, found, err := st.GetThread(context.Background(), "user", freshThreadNew)
	if err != nil || !found || record.Count != 5 || record.Read != 2 {
		t.Fatalf("after single check: found=%v err=%v record=%+v", found, err, record)
	}
	// 一括ステータスが変わっていないこと。
	bulk := srv.freshStatusSnapshot("user")
	if !bulk.Running || bulk.Total != 5 || bulk.Checked != 1 {
		t.Errorf("bulk status was disturbed: %+v", bulk)
	}

	// 新着なし。
	recNoNew := postCheck(url.Values{"url": {freshThreadKnown}})
	if recNoNew.Code != http.StatusSeeOther {
		t.Fatalf("no-new status = %d, want 303", recNoNew.Code)
	}
	if !strings.Contains(recNoNew.Header().Get("Location"), "%E6%96%B0%E7%9D%80%E3%81%AA%E3%81%97") {
		t.Errorf("redirect should report no new posts: %q", recNoNew.Header().Get("Location"))
	}

	// 取得失敗。
	recErr := postCheck(url.Values{"url": {freshThreadErr}})
	if recErr.Code != http.StatusSeeOther {
		t.Fatalf("error status = %d, want 303", recErr.Code)
	}
	if !strings.Contains(recErr.Header().Get("Location"), "%E6%96%B0%E7%9D%80%E5%8F%96%E3%82%8C%E3%82%93%E3%81%8B%E3%81%A3%E3%81%9F") {
		t.Errorf("redirect should report fetch failure: %q", recErr.Header().Get("Location"))
	}

	// 未登録スレは 404（オープンプロキシ化防止）。
	recNotFound := postCheck(url.Values{"url": {"https://example.com/test/read.cgi/board/999/"}})
	if recNotFound.Code != http.StatusNotFound {
		t.Errorf("unregistered thread status = %d, want 404", recNotFound.Code)
	}

	// 未認証は 401。
	unauthReq := httptest.NewRequest(http.MethodPost, "/threads/check-fresh-one", strings.NewReader("url="+freshThreadNew))
	unauthReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	unauthRec := httptest.NewRecorder()
	srv.handleSingleFreshCheck(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Errorf("unauth status = %d, want 401", unauthRec.Code)
	}
}
