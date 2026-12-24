package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

// M2：並べ替えとスクロール位置を sessionStorage に保存して、
// リロード後に復元するんや。JS のテストは書けへんから、
// 文字列テストで保存・復元の仕組みが含まれとることを見るで。
func TestThreadSortStateSavedAndRestored(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleAdminPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`nanjsync-thread-sort-v1`,
		`sessionStorage.setItem`,
		`sessionStorage.getItem`,
		`saveThreadSortState`,
		`restoreThreadSortState`,
		`restoreThreadScrollPosition`,
		`markSortBarButtons`,
		`beforeunload`,
		`requestAnimationFrame`,
		`window.scrollTo(0, state.scrollY)`,
		`list-user-badge`,
		`data-username="user"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("admin page should contain %q (sort/scroll save & restore)", want)
		}
	}
	// 照合の材料：unread フラグとユーザー、既知の 8 値のバリデーションや。
	for _, want := range []string{
		`'default', 'thread', 'dir', 'read', 'now', 'count', 'unread', 'updated_at'`,
		`state.unread !==`,
		`state.user !==`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("admin page should contain %q (restore validation)", want)
		}
	}
}

// 新着チェック完了時のリロードにも、未読の取り直しと同じ
// edit-mode ガードが入っとるんや。
func TestFreshPollReloadHasEditModeGuard(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv)

	// 新着チェックが走っとる状態の一覧や。
	srv.fresh.status = map[string]freshCheckStatus{
		"user": {Running: true, Total: 3, Checked: 1},
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleAdminPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "maybeReload") {
		t.Fatal("fresh poll should reload through the edit-mode guard (maybeReload)")
	}
	if !strings.Contains(body, "document.body.classList.contains('edit-mode')") {
		t.Fatal("fresh poll reload should check edit-mode")
	}
}
