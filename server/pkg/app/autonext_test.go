package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
)

type countingSubjectFetcher struct {
	mu      sync.Mutex
	calls   int
	threads []dat.SubjectThread
	err     error
}

func (f *countingSubjectFetcher) FetchSubject(_ context.Context, _ string) ([]dat.SubjectThread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	cp := make([]dat.SubjectThread, len(f.threads))
	copy(cp, f.threads)
	return cp, nil
}

func (f *countingSubjectFetcher) FetchSubjectForBoard(_ context.Context, _ dat.Location) ([]dat.SubjectThread, error) {
	return f.FetchSubject(context.Background(), "")
}

func (f *countingSubjectFetcher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type staticDatFetcher struct {
	postsByURL map[string][]dat.Post
}

func (f *staticDatFetcher) Fetch(_ context.Context, threadURL string) (*dat.Result, error) {
	posts := f.postsByURL[threadURL]
	if len(posts) == 0 {
		posts = []dat.Post{{Number: 1, Name: "名無し", Date: "2026/12/31 12:00:00", Body: "本文やで"}}
	}
	return &dat.Result{Thread: &dat.Thread{Title: "スレ", Posts: posts}, Source: dat.SourceDat}, nil
}

func (f *staticDatFetcher) FetchCached(ctx context.Context, threadURL string) (*dat.Result, bool, error) {
	res, err := f.Fetch(ctx, threadURL)
	return res, err == nil, err
}

func waitFreshDone(t *testing.T, srv *Server, username string) freshCheckStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := srv.freshStatusSnapshot(username)
		if !st.Running && st.EverRan {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("fresh check did not finish in time")
	return freshCheckStatus{}
}

func TestAutoNextThreadBulkSingleChainAndUI(t *testing.T) {
	ctx := context.Background()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)

	// 同一板に DAT 落ちスレ 2 件（A: 多段連鎖 Part1[1000]->Part2[1000]->Part3[250], B: 単発 Part10[1000]->Part11[40]）。
	srcA := "https://egg.5ch.io/test/read.cgi/software/1700000001/"
	nextA2 := "https://egg.5ch.io/test/read.cgi/software/1700000002/"
	nextA3 := "https://egg.5ch.io/test/read.cgi/software/1700000003/"
	srcB := "https://egg.5ch.io/test/read.cgi/software/1700000010/"
	nextB11 := "https://egg.5ch.io/test/read.cgi/software/1700000011/"

	if _, err := st.AddThread(ctx, "user", srcA, "連鎖テスト Part1", "★★★", 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MoveThreadToFolder(ctx, "user", srcA, "開発"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddThread(ctx, "user", srcB, "別シリーズ Part10", "★★", 1000); err != nil {
		t.Fatal(err)
	}

	sf := &countingSubjectFetcher{
		threads: []dat.SubjectThread{
			{Key: "1700000002", Title: "連鎖テスト Part2", Count: 1000},
			{Key: "1700000003", Title: "連鎖テスト Part3", Count: 250},
			{Key: "1700000011", Title: "別シリーズ Part11", Count: 40},
		},
	}
	srv.subject = sf
	srv.dat = &staticDatFetcher{postsByURL: map[string][]dat.Post{}}

	if !srv.startFreshCheck("user") {
		t.Fatalf("startFreshCheck failed")
	}
	status := waitFreshDone(t, srv, "user")
	if status.AutoAdded != 3 || status.Failed != 0 {
		t.Fatalf("fresh status = %+v, want AutoAdded=3 Failed=0", status)
	}
	// 同一板に 2 スレあっても subject.txt 取得は 1 回だけ。
	if got := sf.count(); got != 1 {
		t.Fatalf("FetchSubject calls = %d, want 1 (per-board dedup)", got)
	}

	// 星・フォルダ引き継ぎの確認。
	for _, tc := range []struct {
		url, dir, folder string
		count            int64
	}{
		{nextA2, "★★★", "開発", 1000},
		{nextA3, "★★★", "開発", 250},
		{nextB11, "★★", "", 40},
	} {
		th, found, err := st.GetThread(ctx, "user", tc.url)
		if err != nil || !found {
			t.Fatalf("missing auto-added %s (err=%v)", tc.url, err)
		}
		if th.Dir != tc.dir || th.Folder != tc.folder || th.Count != tc.count || !th.ServerAdded {
			t.Fatalf("unexpected %s: %+v", tc.url, th)
		}
	}

	// 一覧画面に完了バナー件数と「次スレ自動追加」バッジが出る。
	_, _, adminBody := doGet(t, srv, "/", srv.handleAdminPage)
	for _, want := range []string{
		"／ 次スレ 3 件を自動追加したで",
		`data-auto-next="1"`,
		`<span class="badge auto-next-badge">次スレ自動追加</span>`,
	} {
		if !strings.Contains(adminBody, want) {
			t.Errorf("admin page missing %q", want)
		}
	}

	// 元スレ閲覧画面に「次スレあるで」直行リンクが出る。
	_, _, srcView := doGet(t, srv, "/thread?url="+url.QueryEscape(srcA), srv.handleThreadView)
	if !strings.Contains(srcView, `次スレあるで: <a href="/thread?url=`+url.QueryEscape(nextA2)+`">連鎖テスト Part2 →</a>`) {
		t.Errorf("source thread viewer missing next-thread link")
	}

	// 次スレを開いて既読が進む（Read > 0）とバッジが消える。
	if _, _, err := doGetWithErr(t, srv, "/thread?url="+url.QueryEscape(nextA3), srv.handleThreadView); err != nil {
		t.Fatal(err)
	}
	readA3, _, err := st.GetThread(ctx, "user", nextA3)
	if err != nil || readA3.Read == 0 || readA3.ShowAutoNextBadge() {
		t.Fatalf("nextA3 badge should disappear after read: %+v (err=%v)", readA3, err)
	}

	// 単一スレ新着チェックでの即時自動追加 + フラッシュ通知。
	srcS := "https://egg.5ch.io/test/read.cgi/software/1700000020/"
	if _, err := st.AddThread(ctx, "user", srcS, "単一テスト Part1", "★", 1000); err != nil {
		t.Fatal(err)
	}
	sf.mu.Lock()
	sf.threads = append(sf.threads, dat.SubjectThread{Key: "1700000021", Title: "単一テスト Part2", Count: 12})
	sf.mu.Unlock()
	sForm := url.Values{"url": {srcS}, "csrf": {"tok"}}
	sReq := httptest.NewRequest(http.MethodPost, "/threads/check-fresh-one", strings.NewReader(sForm.Encode()))
	sReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	sReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	attachDefaultSession(t, srv, sReq)
	sRec := httptest.NewRecorder()
	srv.handleSingleFreshCheck(sRec, sReq)
	if sRec.Code != http.StatusSeeOther {
		t.Fatalf("single check = %d, want 303", sRec.Code)
	}
	loc, _ := url.QueryUnescape(sRec.Header().Get("Location"))
	if !strings.Contains(loc, "次スレ「単一テスト Part2」を自動追加したで") {
		t.Fatalf("unexpected single fresh flash location: %q", loc)
	}
}

func doGetWithErr(t *testing.T, srv *Server, target string, handler http.HandlerFunc) (int, http.Header, error) {
	t.Helper()
	code, hdr, _ := doGet(t, srv, target, handler)
	if code != http.StatusOK {
		return code, hdr, context.Canceled
	}
	return code, hdr, nil
}

func TestAutoNextThreadSettingForbiddenAndLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30, PublicMode: true}, st)

	// 公開モード時の設定画面補足文言。
	_, _, settingsBody := doGet(t, srv, "/settings", srv.handleSettingsPage)
	for _, want := range []string{
		"次スレの自動お気に入り登録やで",
		`name="auto_next_thread" value="1" checked`,
		"このサーバーから取れん板（machi.to・open2ch）は対象外やで。",
	} {
		if !strings.Contains(settingsBody, want) {
			t.Errorf("settings page missing %q", want)
		}
	}

	// 403 時は静かにスキップし Failed も miss も増やさない。
	machiURL := "https://machi.to/bbs/read.cgi/kanto/1700000001/"
	if _, err := st.AddThread(ctx, "user", machiURL, "地域雑談 Part1", "★", 1000); err != nil {
		t.Fatal(err)
	}
	sf := &countingSubjectFetcher{err: dat.ErrForbidden}
	srv.subject = sf
	srv.dat = &staticDatFetcher{postsByURL: map[string][]dat.Post{}}
	if !srv.startFreshCheck("user") {
		t.Fatal("startFreshCheck failed")
	}
	status := waitFreshDone(t, srv, "user")
	if status.Failed != 0 || status.AutoAdded != 0 {
		t.Fatalf("403 subject must not count as Failed: %+v", status)
	}
	links, err := st.ListThreadNextLinks(ctx, "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := links[machiURL]; exists {
		t.Fatalf("403 subject must not record miss or resolved link: %+v", links[machiURL])
	}

	// 設定 OFF にすると自動登録しない。
	offForm := url.Values{
		"auto_next_thread_present": {"1"},
		"default_view":             {"normal"},
		"font_size":                {"100"},
		"theme":                    {"light"},
		"return":                   {"settings"},
	}
	offReq := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(offForm.Encode()))
	offReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, offReq)
	offRec := httptest.NewRecorder()
	srv.handleSettings(offRec, offReq)
	if offRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings = %d, want 303", offRec.Code)
	}
	sf.mu.Lock()
	sf.err = nil
	sf.threads = []dat.SubjectThread{{Key: "1700000002", Title: "地域雑談 Part2", Count: 10}}
	sf.mu.Unlock()
	prevCalls := sf.count()
	if !srv.startFreshCheck("user") {
		t.Fatal("startFreshCheck failed")
	}
	status = waitFreshDone(t, srv, "user")
	if status.AutoAdded != 0 || sf.count() != prevCalls {
		t.Fatalf("setting OFF must skip subject fetch & auto-add: status=%+v calls=%d->%d", status, prevCalls, sf.count())
	}
}

// 必須検証 (1) & (2) の E2E 確認:
//   (1) 自動追加前スナップショットへ POST /settings/snapshots/restore で復元後、
//       新着チェックで次スレが再び自動追加されること。
//   (2) ゴミ箱から POST /threads/purge で完全削除した次スレは、
//       スナップショット復元を経由しない限り再追加されないこと。
func TestAutoNextThreadSnapshotRestoreAndTrashPurgeE2E(t *testing.T) {
	ctx := context.Background()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 30}, st)
	h := srv.handler()

	srcURL := "https://egg.5ch.io/test/read.cgi/software/1700009001/"
	nextURL := "https://egg.5ch.io/test/read.cgi/software/1700009002/"
	if _, err := st.AddThread(ctx, "user", srcURL, "E2Eテスト Part1", "★★★★", 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MoveThreadToFolder(ctx, "user", srcURL, "重要"); err != nil {
		t.Fatal(err)
	}

	sf := &countingSubjectFetcher{
		threads: []dat.SubjectThread{{Key: "1700009002", Title: "E2Eテスト Part2", Count: 33}},
	}
	srv.subject = sf
	srv.dat = &staticDatFetcher{postsByURL: map[string][]dat.Post{}}

	// 自動追加前スナップショットを作成。
	syncPost := func(syncNum int, body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/sync", strings.NewReader(body))
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("sync %d status=%d body=%s", syncNum, rec.Code, rec.Body.String())
		}
	}
	syncPost(0, `<?xml version="1.0" encoding="UTF-8"?><sync2ch_request sync_number="0" client_id="1"><entities/><thread_group category="favorite" struct="default"/></sync2ch_request>`)
	snaps, err := st.ListSyncSnapshots(ctx, "user")
	if err != nil || len(snaps) != 1 {
		t.Fatalf("expected 1 pre-auto-add snapshot, got %d (err=%v)", len(snaps), err)
	}
	preSnapID := strconv.FormatInt(snaps[0].ID, 10)

	// 1 回目の新着チェック → Part2 が自動追加される。
	if !srv.startFreshCheck("user") {
		t.Fatal("startFreshCheck failed")
	}
	if st1 := waitFreshDone(t, srv, "user"); st1.AutoAdded != 1 {
		t.Fatalf("first fresh check AutoAdded = %d, want 1", st1.AutoAdded)
	}

	// (1) 自動追加前スナップショットへ復元 → Part2 が消え、次の新着チェックで再び自動追加される。
	const tok = "e2e-csrf-token"
	csrfPost := func(path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		form.Set("csrf", tok)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: tok})
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := csrfPost("/settings/snapshots/restore", url.Values{"id": {preSnapID}, "confirm": {"1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("restore snapshot = %d, want 303; body=%s", rec.Code, rec.Body.String())
	}
	if _, found, _ := st.GetThread(ctx, "user", nextURL); found {
		t.Fatalf("nextURL should be removed after restoring pre-auto-add snapshot")
	}
	if !srv.startFreshCheck("user") {
		t.Fatal("startFreshCheck after restore failed")
	}
	if st2 := waitFreshDone(t, srv, "user"); st2.AutoAdded != 1 {
		t.Fatalf("fresh check after restore AutoAdded = %d, want 1 (re-auto-add)", st2.AutoAdded)
	}

	// (2) 削除 → ゴミ箱完全削除（PurgeTrashedThread）→ 次の新着チェックでは再追加されない。
	if rec := csrfPost("/threads/delete", url.Values{"url": {nextURL}}); rec.Code != http.StatusSeeOther && rec.Code != http.StatusOK {
		t.Fatalf("delete nextURL = %d", rec.Code)
	}
	if rec := csrfPost("/threads/purge", url.Values{"url": {nextURL}, "confirm": {"1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("purge nextURL = %d, want 303", rec.Code)
	}
	if !srv.startFreshCheck("user") {
		t.Fatal("startFreshCheck after purge failed")
	}
	if st3 := waitFreshDone(t, srv, "user"); st3.AutoAdded != 0 {
		t.Fatalf("fresh check after purge AutoAdded = %d, want 0 (must not re-add purged thread)", st3.AutoAdded)
	}
	if _, found, _ := st.GetThread(ctx, "user", nextURL); found {
		t.Fatalf("purged nextURL must not exist in threads")
	}
}
