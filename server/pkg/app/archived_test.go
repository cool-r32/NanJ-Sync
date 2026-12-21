package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/syncxml"
)

// スレ一覧の DAT落ち表示や：既定は表示する (バッジ付き)、設定を
// OFF にしたら記録済みの DAT落ちスレだけ隠れる。開いたことも
// チェックしたこともないスレは表示される。
func TestHandleAdminPageShowArchived(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	egg := "https://egg.5ch.io/test/read.cgi/"
	urlA := egg + "software/1001/"
	urlB := egg + "software/1002/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: urlA, Title: "スレA", Read: 1, Now: 1, Count: 5},
			{ID: "2", URL: urlB, Title: "スレB", Read: 1, Now: 1, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1 2"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	// B だけ DAT落ちの印を付ける。
	if err := srv.store.SetThreadArchived(ctx, "user", urlB, true); err != nil {
		t.Fatalf("SetThreadArchived B: %v", err)
	}

	getPage := func() string {
		t.Helper()
		httpReq := httptest.NewRequest(http.MethodGet, "/", nil)
		httpReq.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleAdminPage(rec, httpReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	// 既定 (表示する)：両方出て、B には DAT落ちバッジが付くで。
	body := getPage()
	for _, marker := range []string{"スレA", "スレB", `class="archived-badge"`, "DAT落ち", `name="show_archived"`, `value="1" checked`, `action="/threads/show-archived"`, "ユーザー: user / 2 件やで"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("admin page (show) should contain %q", marker)
		}
	}

	// フォルダの移動フォームはカードのメタ行で更新の後・削除の前や
	// （表のときの「フォルダ列は消すでの前」と同じ並び）。
	updatedIdx := strings.Index(body, `thread-updated`)
	folderIdx := strings.Index(body, `class="folder-form"`)
	deleteIdx := strings.Index(body, `action="/threads/delete"`)
	if updatedIdx < 0 || folderIdx < 0 || deleteIdx < 0 || !(updatedIdx < folderIdx && folderIdx < deleteIdx) {
		t.Fatal("folder form should sit between 更新 and the delete form in a card")
	}
	if strings.Index(body, `action="/threads/folder/move"`) > strings.Index(body, `action="/threads/delete"`) {
		t.Fatal("folder form should come before the delete form in a row")
	}

	// OFF にしたら B だけ隠れて、A は残る。件数も見えとる分だけや。
	if err := srv.store.SetShowArchivedThreads(ctx, "user", false); err != nil {
		t.Fatalf("SetShowArchivedThreads false: %v", err)
	}
	body = getPage()
	if !strings.Contains(body, "スレA") {
		t.Fatal("admin page (hide) should still contain スレA")
	}
	if strings.Contains(body, "スレB") {
		t.Fatal("admin page (hide) should not contain スレB")
	}
	if strings.Contains(body, `class="archived-badge"`) {
		t.Fatal("admin page (hide) should not contain the archived badge")
	}
	if strings.Contains(body, `value="1" checked`) {
		t.Fatal("checkbox should be unchecked when hidden")
	}
	if !strings.Contains(body, "ユーザー: user / 1 件やで") {
		t.Fatal("header count should show only the visible thread")
	}
}

// 未読表示 (?unread=1) の小見出しの合計は、表示分だけや：
// DAT落ちを隠す設定のとき、隠れたスレの未読まで合計に入っとると
// 並んどるスレの合計と食い違うからな。タブバーのバッジは
// お気に入り全体の数のままや。
func TestHandleAdminPageUnreadTotalExcludesHiddenArchived(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	egg := "https://egg.5ch.io/test/read.cgi/"
	urlA := egg + "software/1001/"
	urlB := egg + "software/1002/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: urlA, Title: "スレA", Read: 1, Now: 1, Count: 5},
			{ID: "2", URL: urlB, Title: "スレB", Read: 1, Now: 1, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1 2"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	// B だけ DAT落ちの印を付けて、DAT落ち表示を OFF にするで。
	if err := srv.store.SetThreadArchived(ctx, "user", urlB, true); err != nil {
		t.Fatalf("SetThreadArchived B: %v", err)
	}
	if err := srv.store.SetShowArchivedThreads(ctx, "user", false); err != nil {
		t.Fatalf("SetShowArchivedThreads false: %v", err)
	}

	httpReq := httptest.NewRequest(http.MethodGet, "/?unread=1", nil)
	httpReq.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleAdminPage(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "スレB") {
		t.Fatal("unread page (hide archived) should not contain スレB")
	}
	// 見出しの合計は表示分の A だけ (未読 4件) や。
	if !strings.Contains(body, "1 スレ ／ 未読は合計 4 件やで") {
		t.Fatal("unread subheading should count only the visible threads")
	}
	// タブバーのバッジは全体 (A + B = 8件) のままや。
	if !strings.Contains(body, `data-total-unread="8"`) {
		t.Fatal("tab badge should still count all threads")
	}
}

// DAT落ち表示の切替ハンドラや。
func TestHandleShowArchived(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	post := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/threads/show-archived", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleShowArchived(rec, req)
		return rec
	}

	// GET は 405 や。
	req := httptest.NewRequest(http.MethodGet, "/threads/show-archived", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleShowArchived(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: status = %d, want 405", rec.Code)
	}

	// チェック無し (show_archived が送られてこへん) = OFF や。
	rec = post(url.Values{})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST without checkbox: status = %d, want 303", rec.Code)
	}
	show, err := srv.store.ShowArchivedThreads(ctx, "user")
	if err != nil || show {
		t.Fatalf("after unchecked POST: show = %v, %v; want false, nil", show, err)
	}
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Fatalf("redirect location = %q, want /", loc)
	}

	// チェック有り = ON や。
	rec = post(url.Values{"show_archived": {"1"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST checked: status = %d, want 303", rec.Code)
	}
	show, err = srv.store.ShowArchivedThreads(ctx, "user")
	if err != nil || !show {
		t.Fatalf("after checked POST: show = %v, %v; want true, nil", show, err)
	}
}

// スレを開いたら DAT落ちの印が記録されるで：過去ログ倉庫から
// 取れたら立つ、現行 DAT が取れたら外れる。
func TestViewerRecordsArchived(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	seedViewerThread(t, srv)

	oysterResult := sampleDatResult()
	oysterResult.Source = dat.SourceOyster
	srv.dat = stubDatFetcher{result: oysterResult}

	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("oyster view: status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "DAT落ちしとる") {
		t.Fatal("oyster view should show the archived notice")
	}
	record, found, err := srv.store.GetThread(context.Background(), "user", viewerThreadURL)
	if err != nil || !found || !record.Archived {
		t.Fatalf("after oyster view: archived = %v, want true (found=%v err=%v)", record.Archived, found, err)
	}

	// 現行 DAT が取れたら印は外れるで。
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	req = httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("live view: status = %d, want 200", rec.Code)
	}
	record, _, _ = srv.store.GetThread(context.Background(), "user", viewerThreadURL)
	if record.Archived {
		t.Fatal("after live view: archived = true, want false")
	}
}

// 新着チェックでも DAT落ちの印が記録されるで：oyster なら立つ、
// 現行 DAT なら外れる、取得失敗 (Stale) なら触らへん。
func TestFreshCheckRecordsArchived(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	urlOyster := "https://example.com/test/read.cgi/board/201/"
	urlLive := "https://example.com/test/read.cgi/board/202/"
	urlStale := "https://example.com/test/read.cgi/board/203/"
	urlErr := "https://example.com/test/read.cgi/board/204/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: urlOyster, Title: "oyster", Read: 1, Now: 1, Count: 5},
			{ID: "2", URL: urlLive, Title: "live", Read: 1, Now: 1, Count: 5},
			{ID: "3", URL: urlStale, Title: "stale", Read: 1, Now: 1, Count: 3},
			{ID: "4", URL: urlErr, Title: "err", Read: 0, Now: 0, Count: 1},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1 2 3 4"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	// stale のスレは前から DAT落ちやったことにするで — チェックが
	// Stale で触らへんかったら印は残るはずや。
	if err := srv.store.SetThreadArchived(ctx, "user", urlStale, true); err != nil {
		t.Fatalf("SetThreadArchived stale: %v", err)
	}

	oyster := datResultWithPosts(5)
	oyster.Source = dat.SourceOyster
	stale := datResultWithPosts(3)
	stale.Stale = true
	srv.dat = mapDatFetcher{
		results: map[string]*dat.Result{
			urlOyster: oyster,
			urlLive:   datResultWithPosts(5),
			urlStale:  stale,
		},
		errs: map[string]error{
			urlErr: errors.New("boom"),
		},
	}

	srv.runFreshCheck(ctx, "user", srv.freshEpochOf("user"))

	assertArchived := func(url string, want bool) {
		t.Helper()
		record, found, err := srv.store.GetThread(ctx, "user", url)
		if err != nil || !found || record.Archived != want {
			t.Fatalf("%s: archived = %v, want %v (found=%v err=%v)", url, record.Archived, want, found, err)
		}
	}
	assertArchived(urlOyster, true)
	assertArchived(urlLive, false)
	assertArchived(urlStale, true)
	assertArchived(urlErr, false)
}

// 1000件いったスレは一覧で DAT落ち扱いや: バッジが付いて、
// 表示 OFF にしたら隠れる。999件はバッジなし・隠れへん。
func TestHandleAdminPageFullThreadIsDead(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	egg := "https://egg.5ch.io/test/read.cgi/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: egg + "software/1001/", Title: "スレ千", Read: 1, Now: 1, Count: 1000},
			{ID: "2", URL: egg + "software/1002/", Title: "スレ九百九十九", Read: 1, Now: 1, Count: 999},
			{ID: "3", URL: egg + "software/1003/", Title: "スレ五", Read: 1, Now: 1, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1 2 3"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}

	getPage := func() string {
		t.Helper()
		httpReq := httptest.NewRequest(http.MethodGet, "/", nil)
		httpReq.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleAdminPage(rec, httpReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	// 既定 (表示する)：3件とも出て、バッジは1000件のスレだけや。
	body := getPage()
	for _, marker := range []string{"スレ千", "スレ九百九十九", "スレ五", "ユーザー: user / 3 件やで"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("default page missing %q", marker)
		}
	}
	if n := strings.Count(body, `class="archived-badge"`); n != 1 {
		t.Fatalf("default page badges = %d, want 1", n)
	}

	// OFF にしたら1000件のスレだけ隠れるで。
	post := httptest.NewRequest(http.MethodPost, "/threads/show-archived", strings.NewReader(""))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleShowArchived(rec, post)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST unchecked: status = %d, want 303", rec.Code)
	}
	body = getPage()
	for _, marker := range []string{"スレ九百九十九", "スレ五", "ユーザー: user / 2 件やで"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("hidden page missing %q", marker)
		}
	}
	if strings.Contains(body, "スレ千") {
		t.Fatal("hidden page should not show the 1000-post thread")
	}
	if n := strings.Count(body, `class="archived-badge"`); n != 0 {
		t.Fatalf("hidden page badges = %d, want 0", n)
	}
}

// スレを開いたら1000件の印も記録されるで：現行 DAT でも総数が
// 1000 に届いとったら印が立って、スレ画面には1000件のお知らせが
// 出る (過去ログ倉庫のお知らせやない)。999件なら印もお知らせも
// 付かへん。
func TestViewerRecordsFullThread(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	seedViewerThread(t, srv)

	srv.dat = stubDatFetcher{result: datResultWithPosts(1000)}
	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("full view: status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "1000件いったで") {
		t.Fatal("full view should show the 1000-post notice")
	}
	if strings.Contains(body, "DAT落ちしとる") {
		t.Fatal("full view should not show the archived (oyster) notice")
	}
	record, found, err := srv.store.GetThread(context.Background(), "user", viewerThreadURL)
	if err != nil || !found || !record.Archived {
		t.Fatalf("after full view: archived = %v, want true (found=%v err=%v)", record.Archived, found, err)
	}

	// 999件なら印は外れるで。
	srv.dat = stubDatFetcher{result: datResultWithPosts(999)}
	req = httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("999 view: status = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "1000件いったで") {
		t.Fatal("999-post view should not show the 1000-post notice")
	}
	record, _, _ = srv.store.GetThread(context.Background(), "user", viewerThreadURL)
	if record.Archived {
		t.Fatal("after 999 view: archived = true, want false")
	}
}

// 新着チェックでも1000件の印が記録されるで：現行 DAT でも総数が
// 1000 に届いとったら立つ、999件なら外れる。
func TestFreshCheckRecordsFullThread(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	urlFull := "https://example.com/test/read.cgi/board/301/"
	urlAlmost := "https://example.com/test/read.cgi/board/302/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: urlFull, Title: "full", Read: 1, Now: 1, Count: 5},
			{ID: "2", URL: urlAlmost, Title: "almost", Read: 1, Now: 1, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1 2"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	srv.dat = mapDatFetcher{
		results: map[string]*dat.Result{
			urlFull:   datResultWithPosts(1000),
			urlAlmost: datResultWithPosts(999),
		},
	}
	srv.runFreshCheck(ctx, "user", srv.freshEpochOf("user"))

	assertArchived := func(url string, want bool) {
		t.Helper()
		record, found, err := srv.store.GetThread(ctx, "user", url)
		if err != nil || !found || record.Archived != want {
			t.Fatalf("%s: archived = %v, want %v (found=%v err=%v)", url, record.Archived, want, found, err)
		}
	}
	assertArchived(urlFull, true)
	assertArchived(urlAlmost, false)
}
