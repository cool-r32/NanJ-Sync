package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
)

// H2: 書き戻し前の読み位置より後ろのレスは新着とマークされるんや。
// その分割は昔、ページ上部のジャンプリンクナビも駆動しとったんや
// （前回読んだ場所 / 新着の先頭へ）；そのナビはもうあらへん —
// 自動ジャンプがもう最初の新着レスに着地しとるからな — このテストは
// マーキングと一緒に、その不在を固定するんや。
func TestHandleThreadViewMarksNewPosts(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv) // read = 2 や。DAT スタブはレス5件を出すで

	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	if got := strings.Count(body, `class="post new"`); got != 3 {
		t.Fatalf("new-marked posts = %d, want 3 (posts 3-5)", got)
	}
	if got := strings.Count(body, `<article class="post" id=`); got != 2 {
		t.Fatalf("unmarked posts = %d, want 2 (posts 1-2)", got)
	}
	// 新着ナビは撤去済みや：前回位置へのリンクも、
	// 新着先頭へのリンクも、件数行もあらへんのや。
	for _, gone := range []string{"前回読んだ場所", "新着の先頭へ", "新着 3 件"} {
		if strings.Contains(body, gone) {
			t.Fatalf("view should not contain the removed new-arrival nav (%q)", gone)
		}
	}
}

// 前回の読み位置があらへんスレ（板から追加した直後とか）は
// 全レスが新着や：未読一覧の「未読 N 件」と整合させるためや
// （2026-12-11 運用者判断）。
func TestHandleThreadViewFirstReadMarksAllNew(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}

	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: viewerThreadURL, Title: "viewer thread", Read: 0, Now: 0, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}

	httpReq := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	httpReq.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if got := strings.Count(body, `class="post new"`); got != 5 {
		t.Fatalf("new-marked posts = %d, want 5 (all posts on first read)", got)
	}
	if strings.Contains(body, "新着の先頭へ") || strings.Contains(body, "前回読んだ場所") {
		t.Fatal("first read must not contain the (removed) new-arrival nav")
	}
}

// 隣ピッカーはお気に入りをリストページの表示順に歩くで
// （星ランク → タイトル）。全部既読のスレはスキップして、
// 今のスレ自身は絶対に返さへんのや。このフィクスチャでは
// Dir キーが全部同点やから、表示順は素のタイトル順
// a, b, c, d, e や — 未読状態でスレが動くことはあらへんのや。
func TestFindUnreadNeighbors(t *testing.T) {
	// ChMate の形や：Now は Read の鏡、Count が既知総数を運ぶで；
	// 未読は Count - Read や。
	mk := func(url string, read, count int64) store.ThreadRecord {
		return store.ThreadRecord{URL: url, Title: url, Read: read, Now: read, Count: count}
	}
	threads := []store.ThreadRecord{
		mk("a", 5, 5), // 既読や
		mk("b", 1, 4), // 未読や
		mk("c", 3, 3), // 既読や
		mk("d", 0, 2), // 未読や
		mk("e", 9, 9), // 既読や
	}

	// c（全部既読）からや：タイトル順で周りの未読スレは、前が b で
	// 後ろが d や — 既読の隣はスキップされるし、c 自身の既読状態で
	// c がどこかへ押しやられることもあらへんのや。
	prev, next := findUnreadNeighbors(threads, "c")
	if prev == nil || prev.URL != "b" {
		t.Fatalf("prev of c = %v, want b", prev)
	}
	if next == nil || next.URL != "d" {
		t.Fatalf("next of c = %v, want d", next)
	}

	// 未読スレからやと、ピッカーは自分自身をスキップせなあかんのや。
	// 前にあるのは既読の a だけやから、前の未読はあらへんのや。
	prev, next = findUnreadNeighbors(threads, "b")
	if prev != nil {
		t.Fatalf("prev of b = %v, want nil (only the read a precedes b)", prev)
	}
	if next == nil || next.URL != "d" {
		t.Fatalf("next of b = %v, want d", next)
	}

	// リストの両端やで。
	prev, next = findUnreadNeighbors(threads, "e")
	if prev == nil || prev.URL != "d" {
		t.Fatalf("prev of e = %v, want d", prev)
	}
	if next != nil {
		t.Fatalf("next of e = %v, want nil", next)
	}

	// 知らん URL や：隣はあらへんのや。
	prev, next = findUnreadNeighbors(threads, "zzz")
	if prev != nil || next != nil {
		t.Fatalf("unknown url: prev=%v next=%v, want both nil", prev, next)
	}
}

// ピッカーは保存（入力）順やなく表示順に従うで：ここでは入力が
// めちゃくちゃにされとって、2つが食い違うんや。表示順（星ランク降順）は
// ★★ B、★ A（今のスレ）、そのあと ★ C や — 板も未読状態もキーやない —
// せやから今のスレから見て、前の未読は B で次の未読は C や。
// Dir の境界を跨いでな。
func TestFindUnreadNeighborsFollowDisplayOrder(t *testing.T) {
	mk := func(dir, url, title string, read, count int64) store.ThreadRecord {
		return store.ThreadRecord{Dir: dir, URL: url, Title: title, Read: read, Now: read, Count: count}
	}
	boardA := "https://egg.5ch.io/test/read.cgi/boarda/"
	boardB := "https://egg.5ch.io/test/read.cgi/boardb/"
	threads := []store.ThreadRecord{
		mk("★", boardA+"2003/", "C", 0, 3),  // 未読や； ★ グループ、今のスレの後ろや
		mk("★", boardA+"2002/", "A", 3, 3),  // 既読や； 今のスレや
		mk("★★", boardB+"2001/", "B", 0, 3), // 未読や； ★★ グループ、今のスレの前や
	}

	prev, next := findUnreadNeighbors(threads, boardA+"2002/")
	if prev == nil || prev.URL != boardB+"2001/" {
		t.Fatalf("prev = %v, want the ★★ thread B (display order crosses the Dir boundary)", prev)
	}
	if next == nil || next.URL != boardA+"2003/" {
		t.Fatalf("next = %v, want the ★ thread C (display order, not input order)", next)
	}
}

const (
	neighborThreadA = "https://example.com/test/read.cgi/board/100/"
	neighborThreadB = "https://example.com/test/read.cgi/board/200/"
	neighborThreadC = "https://example.com/test/read.cgi/board/300/"
)

// snapshot 1件で seed された3スレは updated_at を共有しとるから、
// 保存リストの順序は URL 順の A, B, C や。A は全部既読で、
// B と C には未読レスがあるんや。
func seedNeighborThreads(t *testing.T, srv *Server) {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: neighborThreadA, Title: "thread A", Read: 5, Now: 5, Count: 5},
			{ID: "2", URL: neighborThreadB, Title: "thread B", Read: 1, Now: 1, Count: 4},
			{ID: "3", URL: neighborThreadC, Title: "thread C", Read: 0, Now: 0, Count: 3},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1,2,3"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
}

func openThread(t *testing.T, srv *Server, threadURL string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/thread?url="+threadURL, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("open %s: status = %d, want 200: %s", threadURL, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestHandleThreadViewUnreadNeighborLinks(t *testing.T) {
	newSrv := func(t *testing.T) *Server {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		seedNeighborThreads(t, srv)
		return srv
	}

	// 隣接リンクは今はフローティングバーの中だけに住んどるで（ページ内の
	// ヘッダー側ナビはもうあらへん）：短縮ラベルで、リンクの title 属性には
	// 隣のタイトルが入っとるんや。

	// B を開くで：A は全部既読やから、次のリンク（C へ）だけや。
	body := openThread(t, newSrv(t), neighborThreadB)
	bar := floatbarSection(t, body)
	if strings.Contains(bar, "前の未読") {
		t.Fatal("B should have no previous-unread link (A is fully read)")
	}
	if !strings.Contains(bar, "次の未読や →") || !strings.Contains(bar, `title="thread C"`) {
		t.Fatal("B should link next to unread thread C")
	}
	if strings.Contains(body, "未読スレ") {
		t.Fatal("B should carry no inline neighbor navigation outside the bar")
	}

	// C を開くで：B が前の未読スレや。C の後ろには何もあらへんのや。
	body = openThread(t, newSrv(t), neighborThreadC)
	bar = floatbarSection(t, body)
	if !strings.Contains(bar, "← 前の未読") || !strings.Contains(bar, `title="thread B"`) {
		t.Fatal("C should link back to unread thread B")
	}
	if strings.Contains(bar, "次の未読") {
		t.Fatal("C should have no next-unread link")
	}
}
