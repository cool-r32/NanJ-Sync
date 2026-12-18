package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/syncxml"
)

func seedViewedThread(t *testing.T, srv *Server, read, now, count int64) {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: viewerThreadURL, Title: "viewer thread", Read: read, Now: now, Count: count},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
}

func postViewed(t *testing.T, srv *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/threads/viewed", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadViewed(rec, req)
	return rec
}

func viewedRecord(t *testing.T, srv *Server) (int64, int64, int64) {
	t.Helper()
	record, found, err := srv.store.GetThread(context.Background(), "user", viewerThreadURL)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	return record.Read, record.Now, record.Count
}

func newViewedServer(t *testing.T) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	return New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
}

// ツリー表示やでの表示済みレス報告は、読み位置を報告された最大値まで
// 進めるで。Now もそれに追随して、
// Count には触らへんのや。
func TestHandleThreadViewedAdvancesReadPosition(t *testing.T) {
	srv := newViewedServer(t)
	seedViewedThread(t, srv, 2, 2, 5)

	rec := postViewed(t, srv, "url="+viewerThreadURL+"&seen=4")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if read, now, count := viewedRecord(t, srv); read != 4 || now != 4 || count != 5 {
		t.Fatalf("after report: read/now/count = %d/%d/%d, want 4/4/5", read, now, count)
	}
}

// 保存位置より後ろの報告で読み位置が巻き戻ったらあかんのや
// （store は max でマージするで）。
func TestHandleThreadViewedNeverRollsBack(t *testing.T) {
	srv := newViewedServer(t)
	seedViewedThread(t, srv, 4, 4, 5)

	rec := postViewed(t, srv, "url="+viewerThreadURL+"&seen=1")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if read, now, count := viewedRecord(t, srv); read != 4 || now != 4 || count != 5 {
		t.Fatalf("after stale report: read/now/count = %d/%d/%d, want 4/4/5", read, now, count)
	}
}

// 末尾を超えた報告は、max マージで膨らませる代わりに、保存済み
// Count にクランプされるんや。
func TestHandleThreadViewedClampsToCount(t *testing.T) {
	srv := newViewedServer(t)
	seedViewedThread(t, srv, 2, 2, 5)

	rec := postViewed(t, srv, "url="+viewerThreadURL+"&seen=999")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if read, now, count := viewedRecord(t, srv); read != 5 || now != 5 || count != 5 {
		t.Fatalf("after oversized report: read/now/count = %d/%d/%d, want 5/5/5", read, now, count)
	}
}

// 読んだ人自身のお気に入りの外のスレへの報告は弾かれるで。未認証の
// 呼び出し、POST 以外のメソッド、壊れた値も
// 一緒に弾かれるんや。
func TestHandleThreadViewedRejectsInvalidReports(t *testing.T) {
	srv := newViewedServer(t)
	seedViewedThread(t, srv, 2, 2, 5)

	// 保存済みお気に入りやないスレ（別の板のやつとか、別のユーザーの
	// リストのやつ）や：404 で、何も作られへんのや。
	rec := postViewed(t, srv, "url=https://example.com/test/read.cgi/board/999/&seen=3")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-favorite report: status = %d, want 404", rec.Code)
	}
	if _, found, err := srv.store.GetThread(context.Background(), "user", "https://example.com/test/read.cgi/board/999/"); err != nil || found {
		t.Fatalf("non-favorite report must not create a thread: found=%v err=%v", found, err)
	}

	// 値があらへんか壊れとるやつや：400 や。
	for _, body := range []string{
		"seen=3",                               // url なしや
		"url=" + viewerThreadURL,               // seen なしや
		"url=" + viewerThreadURL + "&seen=abc", // 数字やないで
		"url=" + viewerThreadURL + "&seen=-1",  // 負の数や
	} {
		if rec := postViewed(t, srv, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("body %q: status = %d, want 400", body, rec.Code)
		}
	}

	// 認証なしや：401 や。
	req := httptest.NewRequest(http.MethodPost, "/threads/viewed", strings.NewReader("url="+viewerThreadURL+"&seen=3"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	srv.handleThreadViewed(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: status = %d, want 401", rec.Code)
	}

	// GET は受け付けへんのや（sendBeacon は常時 post するで）。
	req = httptest.NewRequest(http.MethodGet, "/threads/viewed?url="+viewerThreadURL+"&seen=3", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleThreadViewed(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: status = %d, want 405", rec.Code)
	}

	// 弾かれた報告はどれも位置を動かしとらんのや。
	if read, now, count := viewedRecord(t, srv); read != 2 || now != 2 || count != 5 {
		t.Fatalf("after rejected reports: read/now/count = %d/%d/%d, want 2/2/5", read, now, count)
	}
}

// お気に入りリストは no-store で配信されるから、戻るボタンで
// 再リクエストされるんや：スレを読んだあと（表示済みレスの報告で
// 保存位置が進んだやつ）で Back したら、減った未読数が出なあかんのや。
// bfcache で凍ったリストが出たらあかんので。
func TestAdminPageServedNoStore(t *testing.T) {
	srv := newViewedServer(t)
	seedViewerThread(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleAdminPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store (list must stay out of the back/forward cache)", got)
	}
}

// 追跡スクリプトはツリー表示やでにだけ付くで。通常表示やで
// （書き戻しでスレが末尾まで既読になるやつ）には
// 付いたらあかんのや。
func TestHandleThreadViewTrackingScriptOnlyInTreeView(t *testing.T) {
	srv := newViewedServer(t)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")
	if !strings.Contains(body, "IntersectionObserver") || !strings.Contains(body, "/threads/viewed") {
		t.Fatal("tree view should carry the displayed-posts tracking script")
	}
	if !strings.Contains(body, "sendBeacon") {
		t.Fatal("tree view tracking should report via sendBeacon")
	}
	// iOS Chrome (WKWebView) では pagehide 時の sendBeacon が
	// 届かへんことがあるから、keepalive fetch も一緒に送るで。
	// /threads/viewed は最大値マージで冪等やから二重送信は無害や。
	if !strings.Contains(body, "keepalive") {
		t.Fatal("tree view tracking should also report via keepalive fetch (sendBeacon is unreliable on iOS Chrome)")
	}
	// 戻るボタンの経路や：離脱（Back 経由も含む）は pagehide で報告して、
	// back/forward キャッシュの復元は pageshow で追跡を再開するんや。
	// 永続化された状態は保持したままやで。
	if !strings.Contains(body, "addEventListener('pagehide'") {
		t.Fatal("tree view tracking should report on pagehide (the back-button exit path)")
	}
	if !strings.Contains(body, "addEventListener('pageshow'") || !strings.Contains(body, "event.persisted") {
		t.Fatal("tree view tracking should resume on a bfcache restore (pageshow, persisted)")
	}

	// （明示的に view=normal や：上のツリー要求は、トグルが全体に保存する
	// ルールで全体デフォルトモードをツリーに書き換えたから、裸の要求は
	// もう通常表示やでにはならへんのや。）
	body = getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=normal")
	if strings.Contains(body, "IntersectionObserver") || strings.Contains(body, "/threads/viewed") {
		t.Fatal("normal view must not carry the displayed-posts tracking script")
	}
}
