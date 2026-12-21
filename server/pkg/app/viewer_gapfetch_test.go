package app

// ズレ検出時の取得 (A案、§10.12) の回帰テストや:
// 同期が Count だけを進めて DAT キャッシュが古いままの状態
// (「Count > キャッシュの最終レス番号」) でビューアを開いた
// ときの挙動を、実ストア・実 DAT キャッシュ・実フェッチャ
// (相手は httptest の偽 5ch) で固定する。
// 調査の経緯は nanjsync-viewer-stale-investigation.md を見てや。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
)

func encodeSJISForGap(t *testing.T, s string) []byte {
	t.Helper()
	out, _, err := transform.String(japanese.ShiftJIS.NewEncoder(), s)
	if err != nil {
		t.Fatalf("encode sjis: %v", err)
	}
	return []byte(out)
}

// makeGapDatBody は n 件のレスを持つ DAT 本文 (Shift_JIS) を作る。
func makeGapDatBody(t *testing.T, n int) []byte {
	t.Helper()
	var b strings.Builder
	for i := 1; i <= n; i++ {
		title := ""
		if i == 1 {
			title = "ズレ検出スレタイ"
		}
		fmt.Fprintf(&b, "名無しさん<>sage<>2026/12/21(月) 05:00:00 ID:gap%04d<>本文その%d<>%s\n", i, i, title)
	}
	return encodeSJISForGap(t, b.String())
}

type gapDatServer struct {
	*httptest.Server
	body atomic.Value // []byte
	hits atomic.Int64
	fail atomic.Bool // true の間は全部 403 を返す (取得失敗の再現用)
}

func newGapDatServer(t *testing.T, initial []byte) *gapDatServer {
	t.Helper()
	f := &gapDatServer{}
	f.body.Store(initial)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		if f.fail.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Last-Modified", "Mon, 21 Dec 2026 01:00:00 GMT")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(f.body.Load().([]byte))
	}))
	t.Cleanup(f.Server.Close)
	return f
}

func (f *gapDatServer) setBody(b []byte) { f.body.Store(b) }

type gapFixture struct {
	srv       *Server
	store     *store.Store
	datSvc    *dat.Service
	cache     *dat.Cache
	fake      *gapDatServer
	threadURL string
}

func newGapFixture(t *testing.T) *gapFixture {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	cache, err := dat.OpenCache(filepath.Join(t.TempDir(), "dat_cache.db"))
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	svc := dat.NewService(cache)
	svc.Fetcher.Client = &http.Client{} // safehttp のループバック遮断を外す (既存 dat テストと同じ手口)
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = svc
	fake := newGapDatServer(t, makeGapDatBody(t, 100))
	return &gapFixture{
		srv:       srv,
		store:     st,
		datSvc:    svc,
		cache:     cache,
		fake:      fake,
		threadURL: fake.URL + "/test/read.cgi/board/100/",
	}
}

// syncSeed は ChMate 同期の実経路 (ReplaceSnapshot) でカウンタを入れる。
func (f *gapFixture) syncSeed(t *testing.T, read, now, count int64) {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: f.threadURL, Title: "ズレ検出スレタイ", Read: read, Now: now, Count: count},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := f.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("ReplaceSnapshot(read=%d,count=%d): %v", read, count, err)
	}
}

func (f *gapFixture) record(t *testing.T) store.ThreadRecord {
	t.Helper()
	rec, found, err := f.store.GetThread(context.Background(), "user", f.threadURL)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	return rec
}

func (f *gapFixture) view(t *testing.T) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(f.threadURL), nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	f.srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("view status = %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func (f *gapFixture) cachedPosts(t *testing.T) int {
	t.Helper()
	result, found, err := f.datSvc.FetchCached(context.Background(), f.threadURL)
	if err != nil || !found {
		t.Fatalf("FetchCached: found=%v err=%v", found, err)
	}
	return result.Thread.LastPostNumber()
}

// seedGap は「Read=100 / Count=120 / キャッシュ 100 件」のズレ状態を
// 現実の経路 (同期 → 実 Fetch → 同期) で組み立てる。
func (f *gapFixture) seedGap(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	f.syncSeed(t, 100, 100, 100)
	if _, err := f.datSvc.Fetch(ctx, f.threadURL); err != nil {
		t.Fatalf("initial Fetch: %v", err)
	}
	if got := f.cachedPosts(t); got != 100 {
		t.Fatalf("cache posts = %d, want 100", got)
	}
	f.fake.setBody(makeGapDatBody(t, 120))
	f.syncSeed(t, 100, 100, 120)
	if rec := f.record(t); rec.Read != 100 || rec.Count != 120 {
		t.Fatalf("gap record = read %d count %d, want 100/120", rec.Read, rec.Count)
	}
	if got := f.cachedPosts(t); got != 100 {
		t.Fatalf("cache posts after sync = %d, want 100 (sync must not touch cache)", got)
	}
}

// ズレ状態で開く → 取得が走って、新着が表示・強調され、
// 既読が Count まで進む。
func TestViewerGapFetchOnOpen(t *testing.T) {
	fx := newGapFixture(t)
	fx.seedGap(t)

	hitsBefore := fx.fake.hits.Load()
	body := fx.view(t)
	if got := fx.fake.hits.Load(); got <= hitsBefore {
		t.Fatalf("gap view did not fetch: hits %d -> %d", hitsBefore, got)
	}
	if !strings.Contains(body, `id="res120"`) {
		t.Fatal("gap view should contain res120 after fetch")
	}
	if n := strings.Count(body, `class="post new"`); n != 20 {
		t.Fatalf("new-highlighted posts = %d, want 20", n)
	}
	if !strings.Contains(body, "getElementById('res101')") {
		t.Fatal("gap view should jump to res101")
	}
	if strings.Contains(body, "キャッシュ出しとるで") {
		t.Fatal("successful gap fetch should not show the stale-cache banner")
	}
	if rec := fx.record(t); rec.Read != 120 || rec.Count != 120 {
		t.Fatalf("after gap view record = read %d count %d, want 120/120", rec.Read, rec.Count)
	}
	if got := fx.cachedPosts(t); got != 120 {
		t.Fatalf("cache posts after gap view = %d, want 120", got)
	}
}

// 揃った状態 (Count == キャッシュの最終番号) で開く → 通信ゼロで
// 従来どおり。キャッシュ内の未読はそのまま強調・既読化される。
func TestViewerNoFetchOnOpenWhenCacheAligned(t *testing.T) {
	ctx := context.Background()
	fx := newGapFixture(t)
	fx.syncSeed(t, 80, 80, 100)
	if _, err := fx.datSvc.Fetch(ctx, fx.threadURL); err != nil {
		t.Fatalf("initial Fetch: %v", err)
	}

	hitsBefore := fx.fake.hits.Load()
	body := fx.view(t)
	if got := fx.fake.hits.Load(); got != hitsBefore {
		t.Fatalf("aligned view touched network: hits %d -> %d", hitsBefore, got)
	}
	if !strings.Contains(body, `id="res100"`) {
		t.Fatal("aligned view should contain res100")
	}
	if n := strings.Count(body, `class="post new"`); n != 20 {
		t.Fatalf("new-highlighted posts = %d, want 20 (81..100)", n)
	}
	if rec := fx.record(t); rec.Read != 100 || rec.Count != 100 {
		t.Fatalf("after aligned view record = read %d count %d, want 100/100", rec.Read, rec.Count)
	}
}

// ズレ状態 + 取得失敗 (403) → キャッシュが Stale バナー付きで
// 出て、既読は表示分 (キャッシュの末尾) までしか進まない。
func TestViewerGapFetchFailureFallsBackToStaleCache(t *testing.T) {
	fx := newGapFixture(t)
	fx.seedGap(t)
	fx.fake.fail.Store(true)

	hitsBefore := fx.fake.hits.Load()
	body := fx.view(t)
	if got := fx.fake.hits.Load(); got <= hitsBefore {
		t.Fatalf("gap view did not attempt fetch: hits %d -> %d", hitsBefore, got)
	}
	if !strings.Contains(body, `id="res100"`) {
		t.Fatal("failed gap view should still show the cached posts")
	}
	if strings.Contains(body, `id="res101"`) {
		t.Fatal("failed gap view must not invent posts beyond the cache")
	}
	if !strings.Contains(body, "キャッシュ出しとるで") {
		t.Fatal("failed gap view should show the stale-cache banner")
	}
	if rec := fx.record(t); rec.Read != 100 || rec.Count != 120 {
		t.Fatalf("after failed gap view record = read %d count %d, want 100/120", rec.Read, rec.Count)
	}
}

// 取得しても揃わんと分かっとるスレは、ズレがあっても開くたびの
// 取得を繰り返さない。
func TestViewerGapFetchSkipsKnownDeadThreads(t *testing.T) {
	t.Run("archived flag recorded", func(t *testing.T) {
		fx := newGapFixture(t)
		fx.seedGap(t)
		if err := fx.store.SetThreadArchived(context.Background(), "user", fx.threadURL, true); err != nil {
			t.Fatalf("SetThreadArchived: %v", err)
		}
		hitsBefore := fx.fake.hits.Load()
		body := fx.view(t)
		if got := fx.fake.hits.Load(); got != hitsBefore {
			t.Fatalf("archived view touched network: hits %d -> %d", hitsBefore, got)
		}
		if !strings.Contains(body, `id="res100"`) || strings.Contains(body, `id="res101"`) {
			t.Fatal("archived view should show exactly the cached posts")
		}
	})

	t.Run("count reached 1000", func(t *testing.T) {
		ctx := context.Background()
		fx := newGapFixture(t)
		fx.syncSeed(t, 100, 100, 100)
		if _, err := fx.datSvc.Fetch(ctx, fx.threadURL); err != nil {
			t.Fatalf("initial Fetch: %v", err)
		}
		// 5ch 側は 1000 件まで伸びて Count も 1000 に届いとる
		// (IsDead の定義で DAT落ち扱い)。キャッシュは 100 のまま。
		fx.fake.setBody(makeGapDatBody(t, 1000))
		fx.syncSeed(t, 100, 100, 1000)
		hitsBefore := fx.fake.hits.Load()
		body := fx.view(t)
		if got := fx.fake.hits.Load(); got != hitsBefore {
			t.Fatalf("full-thread view touched network: hits %d -> %d", hitsBefore, got)
		}
		if !strings.Contains(body, `id="res100"`) || strings.Contains(body, `id="res101"`) {
			t.Fatal("full-thread view should show exactly the cached posts")
		}
	})

	t.Run("cache from oyster", func(t *testing.T) {
		ctx := context.Background()
		fx := newGapFixture(t)
		fx.syncSeed(t, 100, 100, 100)
		// プリフィル経由など、記録 (Archived) を伴わない経路で
		// 過去ログ倉庫由来のキャッシュだけが入った状態を作る。
		if err := fx.cache.Put(ctx, fx.threadURL, makeGapDatBody(t, 100), "", dat.SourceOyster); err != nil {
			t.Fatalf("cache Put oyster: %v", err)
		}
		fx.syncSeed(t, 100, 100, 120)
		if rec := fx.record(t); rec.Archived {
			t.Fatal("fixture broken: record should not be archived in this subtest")
		}
		hitsBefore := fx.fake.hits.Load()
		body := fx.view(t)
		if got := fx.fake.hits.Load(); got != hitsBefore {
			t.Fatalf("oyster-cache view touched network: hits %d -> %d", hitsBefore, got)
		}
		if !strings.Contains(body, `id="res100"`) || strings.Contains(body, `id="res101"`) {
			t.Fatal("oyster-cache view should show exactly the cached posts")
		}
	})
}

// 「開いたときの新着チェック ON」の経路は無変更: ズレ状態でも
// 従来どおり開いた時点で取得して全部揃う (記録済み DAT落ちでも
// ON の判断が優先されるのは従来と同じ)。
func TestViewerGapFetchCheckFreshOnUnchanged(t *testing.T) {
	ctx := context.Background()
	fx := newGapFixture(t)
	fx.seedGap(t)
	if err := fx.store.SetThreadArchived(ctx, "user", fx.threadURL, true); err != nil {
		t.Fatalf("SetThreadArchived: %v", err)
	}
	if err := fx.store.SetCheckFreshOnOpen(ctx, "user", true); err != nil {
		t.Fatalf("SetCheckFreshOnOpen: %v", err)
	}

	body := fx.view(t)
	if !strings.Contains(body, `id="res120"`) {
		t.Fatal("with check-fresh ON, view should contain res120")
	}
	if n := strings.Count(body, `class="post new"`); n != 20 {
		t.Fatalf("new-highlighted posts with ON = %d, want 20", n)
	}
	if rec := fx.record(t); rec.Read != 120 || rec.Count != 120 {
		t.Fatalf("after ON view record = read %d count %d, want 120/120", rec.Read, rec.Count)
	}
}
