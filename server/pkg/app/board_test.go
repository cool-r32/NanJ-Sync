package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
)

type stubSubjectFetcher struct {
	threads []dat.SubjectThread
	err     error
}

func (s stubSubjectFetcher) FetchSubject(_ context.Context, _ string) ([]dat.SubjectThread, error) {
	return s.threads, s.err
}

func (s stubSubjectFetcher) FetchSubjectForBoard(_ context.Context, _ dat.Location) ([]dat.SubjectThread, error) {
	return s.threads, s.err
}

const boardThreadNew = "https://example.com/test/read.cgi/board/200/"

func newBoardTestServer(t *testing.T) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.subject = stubSubjectFetcher{threads: []dat.SubjectThread{
		{Key: "100", Title: "viewer thread", Count: 5},
		{Key: "200", Title: "brand new thread", Count: 42},
	}}
	seedViewerThread(t, srv) // .../board/100/ をお気に入りに登録する
	return srv
}

func TestHandleBoardPageMarksRegisteredAndOffersAdd(t *testing.T) {
	srv := newBoardTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/board?from="+url.QueryEscape(viewerThreadURL), nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "board") || !strings.Contains(body, "example.com") {
		t.Fatal("board page should name the board and host")
	}
	// seed 済みのお気に入り（キー 100）は登録済みとマークされて viewer へ
	// リンクする。未登録スレ（キー 200）には、その正規 URL・タイトル・
	// レス数を運ぶ追加フォームが付く。
	if !strings.Contains(body, "登録済み") {
		t.Fatal("registered thread should carry the 登録済み badge")
	}
	if !strings.Contains(body, "/thread?url="+url.QueryEscape(viewerThreadURL)) {
		t.Fatal("registered thread should link to the viewer")
	}
	if !strings.Contains(body, "brand new thread") {
		t.Fatal("board page should list the unregistered thread")
	}
	if !strings.Contains(body, `action="/threads/add"`) || !strings.Contains(body, `value="`+boardThreadNew+`"`) {
		t.Fatal("unregistered thread should have an add form with its canonical URL")
	}
	if !strings.Contains(body, `value="42"`) {
		t.Fatal("add form should carry the subject.txt post count")
	}
}

// subject のタイトルは信頼できない 5ch 文字列である：板ページは
// テキストとしても、追加フォームの hidden タイトルフィールドの中でも
// エスケープして描画する必要がある（属性ブレイクアウトは不可）。
func TestHandleBoardPageEscapesSubjectTitles(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.subject = stubSubjectFetcher{threads: []dat.SubjectThread{
		{Key: "300", Title: `<script>alert(1)</script>`, Count: 1},
		{Key: "400", Title: `"><img src=x onerror=alert(1)>`, Count: 1},
	}}
	seedViewerThread(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/board?from="+url.QueryEscape(viewerThreadURL), nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, raw := range []string{`<script>alert(1)</script>`, `"><img src=x onerror=alert(1)>`} {
		if strings.Contains(body, raw) {
			t.Fatalf("board page contains the unescaped subject title %q", raw)
		}
	}
	if !strings.Contains(body, `&lt;script&gt;alert(1)&lt;/script&gt;`) {
		t.Fatal("board page should show the script title escaped as text")
	}
}

func TestHandleBoardPageRequiresAuth(t *testing.T) {
	srv := newBoardTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/board?from="+url.QueryEscape(viewerThreadURL), nil)
	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 without auth", rec.Code)
	}
}

func TestHandleBoardPageRejectsUnparseableFrom(t *testing.T) {
	srv := newBoardTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/board?from="+url.QueryEscape("https://example.com/not-a-thread"), nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a URL with no board", rec.Code)
	}
}

func TestHandleBoardPageUnavailableWithoutSubjectFetcher(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

	req := httptest.NewRequest(http.MethodGet, "/board?from="+url.QueryEscape(viewerThreadURL), nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 when the board page is disabled", rec.Code)
	}
}

func TestHandleAddThreadRegistersProtectedFavorite(t *testing.T) {
	srv := newBoardTestServer(t)

	form := url.Values{
		"url":   {boardThreadNew},
		"title": {"brand new thread"},
		"count": {"42"},
		"from":  {viewerThreadURL},
	}
	req := httptest.NewRequest(http.MethodPost, "/threads/add", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleAddThread(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	if location := rec.Header().Get("Location"); !strings.HasPrefix(location, "/board?from=") {
		t.Fatalf("redirect = %q, want back to the board page", location)
	}

	record, found, err := srv.store.GetThread(context.Background(), "user", boardThreadNew)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.Title != "brand new thread" || record.Count != 42 || record.Read != 0 || record.Now != 0 {
		t.Fatalf("record = %+v, want the add's title/count and zero progress", record)
	}
	if !record.ServerAdded {
		t.Fatal("thread added from the board page must be protected until a client adopts it")
	}

	// 2回目の同一 POST は登録済みと報告され、
	// 何も変わらない。
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/threads/add", strings.NewReader(form.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req2)
	srv.handleAddThread(rec2, req2)
	if rec2.Code != http.StatusSeeOther {
		t.Fatalf("duplicate add status = %d, want 303", rec2.Code)
	}
	location := rec2.Header().Get("Location")
	decoded, err := url.QueryUnescape(location)
	if err != nil || !strings.Contains(decoded, "もう登録されとるで") {
		t.Fatalf("duplicate add redirect = %q, want the already-registered message", location)
	}
}

func TestHandleAddThreadRejectsNonThreadURL(t *testing.T) {
	srv := newBoardTestServer(t)

	form := url.Values{
		"url":   {"https://example.com/not-a-thread"},
		"title": {"bogus"},
		"count": {"1"},
	}
	req := httptest.NewRequest(http.MethodPost, "/threads/add", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleAddThread(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 with an error message", rec.Code)
	}
	threads, err := srv.store.ListThreads(context.Background(), "user")
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("stored threads = %d, want only the seeded favorite (nothing added)", len(threads))
	}
}

// (e) 本番経路でエンドツーエンド：サーバーで追加したスレが、
// 次の legacy /api/sync 応答に payload と state "a" 付きで
// 出てくる — その同期が普通の変更同期
// （sync_number は非ゼロ、削除同期 ON）で、そのリクエストが
// 新しいスレに触れていなくても同様。
func TestAddedThreadDeliveredInLegacySyncResponse(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	post := func(body string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/sync", strings.NewReader(body))
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleSync(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("sync status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	syncBody := func(syncNumber, read string) string {
		return `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="` + syncNumber + `" client_id="0" sync_rl="post" client_name="ChMate" client_version="1.0" os="Android">
  <entities>
    <th id="1" url="` + viewerThreadURL + `" title="viewer thread" read="` + read + `" now="` + read + `" count="5"/>
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★" id_list="1"/>
  </thread_group>
</sync2ch_request>`
	}

	post(syncBody("0", "2")) // seed：クライアントが持っているのはスレ A だけ

	if err := st.SetDeletionSyncEnabled(ctx, "user", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}
	if _, err := st.AddThread(ctx, "user", boardThreadNew, "brand new thread", "★", 42); err != nil {
		t.Fatalf("AddThread: %v", err)
	}

	// クライアントからの普通の変更同期。追加されたスレのことは
	// 一度も要求したことがない。
	response := post(syncBody("1", "3"))
	for _, want := range []string{
		`url="` + boardThreadNew + `"`,
		`title="brand new thread"`,
		`count="42"`,
		`s="a"`,
		`url="` + viewerThreadURL + `"`,
	} {
		if !strings.Contains(response, want) {
			t.Fatalf("legacy response missing %s:\n%s", want, response)
		}
	}

	// また、追加されたスレは保存されたままにする必要がある（その同期で
	// ゴミ箱送りにしてはならない）。
	if _, found, err := st.GetThread(ctx, "user", boardThreadNew); err != nil || !found {
		t.Fatalf("added thread after sync: found=%v err=%v", found, err)
	}
	trashed, err := st.ListTrashedThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListTrashedThreads: %v", err)
	}
	if len(trashed) != 0 {
		t.Fatalf("trash = %+v, want empty", trashed)
	}
}

// お気に入りリストは、導出できるスレ行をその板ページへリンクする。
// URL に read.cgi の形がない行には板リンクは付かない。
func TestAdminPageShowsBoardLinks(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	seedViewerThread(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleAdminPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "/board?from="+url.QueryEscape(viewerThreadURL)) {
		t.Fatal("admin page should link the thread row to its board page")
	}
	if !strings.Contains(body, ">board</a>") {
		t.Fatal("board link should be labelled with the board name")
	}
}

func TestHandleBoardPageFilterAndSortMarkup(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.subject = stubSubjectFetcher{threads: []dat.SubjectThread{
		{Key: "1700000000", Title: "α スレ", Count: 50},
		{Key: "nonnumeric", Title: "β スレ", Count: 10},
	}}
	seedViewerThread(t, srv)

	for _, tc := range []struct {
		name      string
		path      string
		wantExtra []string
	}{
		{
			name: "5ch board",
			path: "/board?from=" + url.QueryEscape(viewerThreadURL),
			wantExtra: []string{
				`data-order="1"`,
				`data-title="β スレ"`,
				`data-momentum="" data-created=""`,
			},
		},
		{
			name: "shitaraba board",
			path: "/board?from=" + url.QueryEscape("https://jbbs.shitaraba.net/bbs/read.cgi/game/12345/1700000000/"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			attachDefaultSession(t, srv, req)
			rec := httptest.NewRecorder()
			srv.handleBoardPage(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			wants := append([]string{
				`data-user="user"`,
				`id="board-meta"`,
				`id="board-count"`,
				`id="board-order"`,
				`<label class="filter-label" for="board-filter-input">絞るで:</label>`,
				`id="board-filter-input"`,
				`id="board-filter-clear"`,
				`.board-filter input[type="search"]::placeholder { color: var(--muted); opacity: 1; }`,
				`id="board-sort-bar"`,
				`data-sort-key="default"`,
				`data-sort-key="momentum"`,
				`data-sort-key="count"`,
				`data-sort-key="created"`,
				`id="board-tbody"`,
				`data-order="0"`,
				`data-title="α スレ"`,
				`data-count="50"`,
				`data-created="1700000000"`,
				`isComposing`,
				`sessionStorage`,
				`style.display`,
				`'nanjsync-board-sort-v1:board'`,
			}, tc.wantExtra...)
			for _, want := range wants {
				if !strings.Contains(body, want) {
					t.Errorf("board page missing %q", want)
				}
			}
			for _, forbid := range []string{
				`data-board-id`,
				`boardId`,
				`nanjsync-board-sort-v1:' +`,
				`nanjsync-board-sort-v1:example.com`,
				`nanjsync-board-sort-v1:jbbs.shitaraba.net`,
			} {
				if strings.Contains(body, forbid) {
					t.Errorf("board page must not include per-board storage key marker %q", forbid)
				}
			}
		})
	}
}

func TestHandleBoardPageForbiddenShowsHostName(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.subject = stubSubjectFetcher{err: dat.ErrForbidden}

	req := httptest.NewRequest(http.MethodGet, "/board?boardurl="+url.QueryEscape("https://Machi.to/kanto/"), nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	body := rec.Body.String()
	want := "machi.to に取得を拒否されたわ（403）。この板からは追加できんで"
	if !strings.Contains(body, want) {
		t.Errorf("board 403 message missing %q in:\n%s", want, body)
	}
	if strings.Contains(body, "5ch 側に取得を拒否されたわ") {
		t.Errorf("board 403 message still hardcodes 5ch 側")
	}
}
