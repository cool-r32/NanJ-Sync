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
	// 照合の材料：unread フラグとユーザー、表示中の 2 キーだけのバリデーションや
	// （非表示にした 6 キーは復元ガードとして外す）。
	for _, want := range []string{
		`const knownThreadSortKeys = ['default', 'thread'];`,
		`state.unread !==`,
		`state.user !==`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("admin page should contain %q (restore validation)", want)
		}
	}
	for _, line := range strings.Split(body, "\n") {
		if !strings.Contains(line, "const knownThreadSortKeys") {
			continue
		}
		for _, hidden := range []string{"'dir'", "'read'", "'now'", "'count'", "'unread'", "'updated_at'"} {
			if strings.Contains(line, hidden) {
				t.Fatalf("knownThreadSortKeys must exclude hidden key %s: %s", hidden, line)
			}
		}
	}
}

// ソートバーに表示するのは既定・スレの 2 ボタンだけや。
// 未使用の 6 ボタンは出さへんけど、並び替え処理自体は残しとくで。
func TestAdminSortBarShowsOnlyTwoButtons(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv)

	for _, path := range []string{"/", "/?unread=1"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", basicAuth("user", "pass"))
			rec := httptest.NewRecorder()
			srv.handleAdminPage(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s: status = %d, want 200", path, rec.Code)
			}
			body := rec.Body.String()

			start := strings.Index(body, `<div class="sort-bar"`)
			if start < 0 {
				t.Fatalf("GET %s: missing sort-bar", path)
			}
			end := strings.Index(body[start:], `</div>`)
			if end < 0 {
				t.Fatalf("GET %s: unclosed sort-bar", path)
			}
			sortBar := body[start : start+end+len(`</div>`)]

			if got := strings.Count(sortBar, "<button"); got != 2 {
				t.Fatalf("GET %s: sort-bar button count = %d, want 2:\n%s", path, got, sortBar)
			}
			wantOrder := []string{
				`data-sort-key="default"`, `>既定</button>`,
				`data-sort-key="thread"`, `>スレ</button>`,
			}
			pos := -1
			for _, marker := range wantOrder {
				idx := strings.Index(sortBar[pos+1:], marker)
				if idx < 0 {
					t.Fatalf("GET %s: sort-bar missing %q in order:\n%s", path, marker, sortBar)
				}
				pos += idx + 1
			}
			for _, hidden := range []string{
				`data-sort-key="dir"`,
				`data-sort-key="read"`,
				`data-sort-key="now"`,
				`data-sort-key="count"`,
				`data-sort-key="unread"`,
				`data-sort-key="updated_at"`,
			} {
				if strings.Contains(body, hidden) {
					t.Fatalf("GET %s: page must not render hidden sort button %s", path, hidden)
				}
			}
			// 並び替え処理自体は温存されとることを見るで。
			for _, kept := range []string{
				`function getThreadSortValue`,
				`function applyThreadSort`,
				`function sortThreadsByKey`,
				`threadSort.key === 'dir'`,
				`read: 'read', now: 'now', count: 'count', unread: 'unread', updated_at: 'updated'`,
			} {
				if !strings.Contains(body, kept) {
					t.Fatalf("GET %s: page must keep sort implementation %q", path, kept)
				}
			}
		})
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
