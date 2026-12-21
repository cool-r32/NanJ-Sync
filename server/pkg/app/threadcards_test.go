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

// スレ一覧と未読表示は同じカードで描くで。片方だけ表のままやったり、
// 片方だけ編集・削除が無かったりしたら、ここで落ちるんや。
func seedCardThreads(t *testing.T, srv *Server) string {
	t.Helper()
	egg := "https://egg.5ch.io/test/read.cgi/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: egg + "software/1001/", Title: "スレA", Read: 1, Now: 1, Count: 5},
			{ID: "2", URL: egg + "software/1002/", Title: "スレB", Read: 5, Now: 5, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1 2"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	return egg
}

func getAdminBody(t *testing.T, srv *Server) string {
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

func TestThreadCardSharedBetweenListAndUnread(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	seedCardThreads(t, srv)
	srv.dat = stubDatFetcher{result: sampleDatResult()}

	list := getAdminBody(t, srv)
	// 表はもうあらへん：ソートバー + カードや。
	for _, gone := range []string{`id="threads-table"`, `th class="sortable"`, `<table id=`} {
		if strings.Contains(list, gone) {
			t.Errorf("admin page still carries table markup %q", gone)
		}
	}

	// 両ページに共通で要るカードの部品や。
	want := []string{
		`class="sort-bar"`,
		`data-sort-key="default"`,
		`onclick="sortThreadsByKey(this)"`,
		`id="threads-list"`,
		`class="thread-card has-unread"`,
		`action="/threads/folder/move"`,
		`name="new_folder"`,
		`action="/threads/delete"`,
		`class="save-button"`,
		`class="edit-input"`,
		`function sortThreadsByKey`,
		`function applyThreadSort`,
		`function confirmDelete`,
		`function saveThread`,
	}
	for _, marker := range want {
		if !strings.Contains(list, marker) {
			t.Errorf("admin page missing card marker %q", marker)
		}
	}
	if got := strings.Count(list, `class="thread-card`); got != 2 {
		t.Errorf("admin page thread cards = %d, want 2", got)
	}

	code, _, unread := doGet(t, srv, "/?unread=1", srv.handleAdminPage)
	if code != http.StatusOK {
		t.Fatalf("unread status = %d, want 200", code)
	}
	for _, marker := range want {
		if !strings.Contains(unread, marker) {
			t.Errorf("unread mode missing card marker %q", marker)
		}
	}
	if got := strings.Count(unread, `class="thread-card`); got != 1 {
		t.Errorf("unread mode thread cards = %d, want 1 (only スレA has unread; スレB is fully read)", got)
	}
	if strings.Contains(unread, "スレB") {
		t.Errorf("unread mode should not list the fully read スレB")
	}
	if !strings.Contains(unread, "スレA") {
		t.Errorf("unread mode should list スレA")
	}
	// 未読一覧にも編集トグルと CSRF 入りのフォームがあるで。
	if !strings.Contains(unread, `onclick="toggleEdit(this)"`) {
		t.Errorf("unread mode should have the edit toggle")
	}
	if !strings.Contains(unread, `name="csrf"`) {
		t.Errorf("unread mode card forms should carry a CSRF input")
	}
	if !strings.Contains(unread, `<option value=""`) {
		t.Errorf("unread mode folder select should list 未分類")
	}
	// 未読表示にもページ単位の機能が付くで：DAT落ちチェックも
	// 新着チェックボタンも、スレ一覧と完全に同じや。
	for _, want := range []string{`name="show_archived"`, `新着チェックやで`} {
		if !strings.Contains(unread, want) {
			t.Errorf("unread mode should carry page-level feature %q", want)
		}
	}
}

// カードはソートに要る値を全部 data-* に載せるで。
func TestThreadCardCarriesSortData(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	egg := seedCardThreads(t, srv)

	body := getAdminBody(t, srv)
	for _, marker := range []string{
		`data-url="` + egg + `software/1001/"`,
		`data-title="スレA"`,
		`data-dir="★"`,
		`data-read="1"`,
		`data-now="1"`,
		`data-count="5"`,
		`data-unread="4"`,
		`data-folder=""`,
		`data-updated="`,
	} {
		if !strings.Contains(body, marker) {
			t.Errorf("admin page card missing sort data %q", marker)
		}
	}
}

// 未読表示もフォルダ分けで出すで：名前付きフォルダが先、未分類が後や。
func TestUnreadPageGroupsByFolder(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	egg := "https://egg.5ch.io/test/read.cgi/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: egg + "software/1001/", Title: "スレA", Read: 0, Now: 0, Count: 5},
			{ID: "2", URL: egg + "software/1002/", Title: "スレB", Read: 0, Now: 0, Count: 5},
			{ID: "3", URL: egg + "software/1003/", Title: "スレC", Read: 0, Now: 0, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1 2 3"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(ctx, "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	if _, err := srv.store.MoveThreadToFolder(ctx, "user", egg+"software/1001/", "あとで読む"); err != nil {
		t.Fatalf("MoveThreadToFolder: %v", err)
	}

	code, _, body := doGet(t, srv, "/?unread=1", srv.handleAdminPage)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	for _, marker := range []string{
		`class="folder-group-header"`,
		`📁 あとで読む (1件)`,
		`📁 未分類 (2件)`,
		`action="/threads/folder/delete"`,
		`<option value="あとで読む"`,
	} {
		if !strings.Contains(body, marker) {
			t.Errorf("unread mode missing folder marker %q", marker)
		}
	}
	if strings.Index(body, "📁 あとで読む") > strings.Index(body, "📁 未分類") {
		t.Error("folder あとで読む should come before 未分類 in the unread mode too")
	}
}

// 未読のある DAT落ちスレは、未読表示でもバッジが出るで。
func TestUnreadPageCardShowsArchivedBadge(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

	egg := "https://egg.5ch.io/test/read.cgi/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: egg + "software/1001/", Title: "1000件スレ", Read: 0, Now: 0, Count: 1000},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}

	code, _, body := doGet(t, srv, "/?unread=1", srv.handleAdminPage)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if !strings.Contains(body, `class="archived-badge"`) || !strings.Contains(body, "DAT落ち") {
		t.Errorf("unread page should show the DAT落ち badge on a 1000-post thread")
	}
}
