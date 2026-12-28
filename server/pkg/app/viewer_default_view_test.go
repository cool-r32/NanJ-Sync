package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

// 表示モードはちょうど1つだけ。default-view 設定に保持されている
// （設定画面 → 既定の表示）。明示的な ?view= なしで開いたスレは
// 保存済み設定に従う。スレページの「通常表示やで / ツリー表示やで」トグルは
// ビューごとの切り替えではない：設定そのものを書き換えるため、他の
// 全スレも同じ開き方になる。設定画面のフォームも同じ値を
// 編集する。デフォルトは「通常表示やで」なので、
// 設定が保存されていない時は
// 何も変わらない。
func TestHandleThreadViewDefaultViewSetting(t *testing.T) {
	newSrv := func(t *testing.T, setDefault bool, defaultTree bool) *Server {
		t.Helper()
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: treeDatResult()}
		seedViewerThread(t, srv) // 既読2 / レス5件
		if setDefault {
			if err := st.SetDefaultViewTree(context.Background(), "user", defaultTree); err != nil {
				t.Fatalf("SetDefaultViewTree: %v", err)
			}
		}
		return srv
	}
	readState := func(t *testing.T, srv *Server) (int64, int64, int64) {
		t.Helper()
		record, found, err := srv.store.GetThread(context.Background(), "user", viewerThreadURL)
		if err != nil || !found {
			t.Fatalf("GetThread: found=%v err=%v", found, err)
		}
		return record.Read, record.Now, record.Count
	}
	storedTree := func(t *testing.T, srv *Server) bool {
		t.Helper()
		tree, err := srv.store.DefaultViewTree(context.Background(), "user")
		if err != nil {
			t.Fatalf("DefaultViewTree: %v", err)
		}
		return tree
	}
	assertTree := func(t *testing.T, body string) {
		t.Helper()
		// 既読2だと「ツリー表示やで」では、既読部分がツリーで表示され
		// （res2 が res1 の下にネスト）、そのあとの新着は独立したブロックに
		// 出る。そのため id の並びは res1..res5 になり、
		// ツリーマーカーは既読部分の深さになる。
		resOrder(t, body, "res1", "res2", "res3", "res4", "res5")
		if !strings.Contains(body, `id="res2" data-depth="1"`) {
			t.Fatal("expected the tree view (res2 nested at data-depth=1 in the read tree)")
		}
	}
	assertNormal := func(t *testing.T, body string) {
		t.Helper()
		resOrder(t, body, "res1", "res2", "res3", "res4", "res5")
		if strings.Contains(body, `id="res2" data-depth="1"`) {
			t.Fatal("expected the normal view (no tree depths)")
		}
	}

	// 設定が保存されていない時：素で開くと「通常表示やで」。v1 の
	// 書き戻し付きで、設定が存在する前と全く同じ。
	srv := newSrv(t, false, false)
	assertNormal(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL))
	if read, now, count := readState(t, srv); read != 5 || now != 5 || count != 5 {
		t.Fatalf("no setting, plain open: read/now/count = %d/%d/%d, want 5/5/5", read, now, count)
	}

	// デフォルト = ツリー：素で開くと「ツリー表示やで」。ツリーの
	// 書き戻し範囲が効く（読み位置は保持、Count は更新）。
	// ?view= が与えられていなくても同じ。
	srv = newSrv(t, true, true)
	assertTree(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL))
	if read, now, count := readState(t, srv); read != 2 || now != 2 || count != 5 {
		t.Fatalf("default tree, plain open: read/now/count = %d/%d/%d, want 2/2/5", read, now, count)
	}

	// デフォルト = ツリー + 明示的な ?view=normal：このビューは
	// 「通常表示やで」（通常の順序、フル書き戻し）。さらにトグルが
	// 保存済み設定を通常に書き換える — モードは全体であって、
	// ビューごとではない。
	srv = newSrv(t, true, true)
	assertNormal(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=normal"))
	if read, now, count := readState(t, srv); read != 5 || now != 5 || count != 5 {
		t.Fatalf("default tree, explicit normal: read/now/count = %d/%d/%d, want 5/5/5", read, now, count)
	}
	if storedTree(t, srv) {
		t.Fatal("explicit ?view=normal must store normal as the global mode")
	}

	// デフォルト = ツリー + 明示的な ?view=tree：前と同じくツリーであり、
	// 設定はツリーのまま。
	srv = newSrv(t, true, true)
	assertTree(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree"))
	if !storedTree(t, srv) {
		t.Fatal("explicit ?view=tree must keep the global mode at tree")
	}

	// デフォルト = 通常（保存済み）+ 明示的な ?view=tree：ビューは
	// ツリーになり、トグルがツリーを全体モードとして保存する。
	srv = newSrv(t, true, false)
	assertTree(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree"))
	if !storedTree(t, srv) {
		t.Fatal("explicit ?view=tree must store tree as the global mode")
	}

	// デフォルト = ツリー：「通常表示やで」へのトグルには明示的な
	// view=normal が付く。それを辿ると「通常表示やで」が描画される
	// （トグルのルールにより、全体には通常が保存される）。
	srv = newSrv(t, true, true)
	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	if !strings.Contains(body, "&view=normal") {
		t.Fatal("tree-by-default page should link back with an explicit view=normal")
	}
	assertNormal(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=normal"))
	if storedTree(t, srv) {
		t.Fatal("following the view=normal toggle must store normal as the global mode")
	}
}

// あるスレでビューをトグルすると、モードは全体に保存される：
// そのあと ?view= なしで開いた別のスレもそれに従う。トグルした
// モードの書き戻し範囲付き。戻すと「通常表示やで」が
// 全体に戻る。設定画面には
// 同じ保存値が出る。
func TestHandleThreadViewToggleStoresGlobalMode(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv) // B: 既読1 / 4件、C: 既読0 / 3件

	storedTree := func() bool {
		t.Helper()
		tree, err := st.DefaultViewTree(context.Background(), "user")
		if err != nil {
			t.Fatalf("DefaultViewTree: %v", err)
		}
		return tree
	}
	assertTreePage := func(t *testing.T, body string) {
		t.Helper()
		if !strings.Contains(body, `<main class="shell tree">`) {
			t.Fatal("expected the tree view (shell carries the tree class)")
		}
	}
	assertNormalPage := func(t *testing.T, body string) {
		t.Helper()
		if strings.Contains(body, `<main class="shell tree">`) {
			t.Fatal("expected the normal view (no tree class)")
		}
	}

	if storedTree() {
		t.Fatal("the global mode must start as normal (no setting stored)")
	}

	// スレ B でツリーへトグルする。
	assertTreePage(t, getThreadView(t, srv, "/thread?url="+url.QueryEscape(neighborThreadB)+"&view=tree"))
	if !storedTree() {
		t.Fatal("toggling to tree on B must store tree as the global mode")
	}

	// ?view= なしで開いたスレ C は保存済みモードに従う：
	// 「ツリー表示やで」になり、ツリーの書き戻し範囲が効く（読み位置は
	// 保持され、Count だけ取得した総数に更新される）。
	assertTreePage(t, openThread(t, srv, neighborThreadC))
	record, found, err := st.GetThread(context.Background(), "user", neighborThreadC)
	if err != nil || !found {
		t.Fatalf("GetThread C: found=%v err=%v", found, err)
	}
	if record.Read != 0 || record.Now != 0 || record.Count != 5 {
		t.Fatalf("C after tree open: read/now/count = %d/%d/%d, want 0/0/5", record.Read, record.Now, record.Count)
	}

	// 設定画面には同じ保存値が出る。
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings: status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `value="tree" checked`) {
		t.Fatal("settings page should render ツリー表示 as the checked default view after the toggle")
	}

	// B で通常へ戻す：全体モードもそれに従い、C は
	// 再び「通常表示やで」で開く。
	assertNormalPage(t, getThreadView(t, srv, "/thread?url="+url.QueryEscape(neighborThreadB)+"&view=normal"))
	if storedTree() {
		t.Fatal("toggling to normal on B must store normal as the global mode")
	}
	assertNormalPage(t, openThread(t, srv, neighborThreadC))
}

// トグルのリンクが出す正確な "tree" / "normal" 以外の ?view= 値は
// トグルではない：このビューを切り替えてはならず、全体モードを
// 書き換えてもならない。（回帰：関係ない view パラメータが、
// 保存済みモードを
// 通常にリセットしてしまっていた。）
func TestHandleThreadViewIgnoresUnknownViewValue(t *testing.T) {
	for _, v := range []string{"garbage", "", "Tree", "TREE"} {
		st := openAppTestStore(t)
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		seedNeighborThreads(t, srv)
		if err := st.SetDefaultViewTree(context.Background(), "user", true); err != nil {
			t.Fatalf("SetDefaultViewTree: %v", err)
		}

		body := getThreadView(t, srv, "/thread?url="+url.QueryEscape(neighborThreadB)+"&view="+url.QueryEscape(v))
		if !strings.Contains(body, `<main class="shell tree">`) {
			t.Fatalf("view=%q: expected the stored tree mode to decide the view", v)
		}
		tree, err := st.DefaultViewTree(context.Background(), "user")
		if err != nil || !tree {
			t.Fatalf("view=%q: the global mode must stay tree (tree=%v err=%v)", v, tree, err)
		}
		_ = st.Close()
	}
}

// 隣の未読スレへ移っても、有効な表示モードは保持される。
// prev/next リンク自身には ?view= は付かない：モードは全体で
// 1つだけの設定なので、行き先のスレもそれに従う — 設定が
// 設定画面のフォームから来たものでも、前のページのトグルから
// 来たものでも同じ。
func TestHandleThreadViewDefaultViewKeepsModeAcrossNeighbors(t *testing.T) {
	newSrv := func(t *testing.T, defaultTree bool) *Server {
		t.Helper()
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		seedNeighborThreads(t, srv)
		if err := st.SetDefaultViewTree(context.Background(), "user", defaultTree); err != nil {
			t.Fatalf("SetDefaultViewTree: %v", err)
		}
		return srv
	}
	nextLink := "/thread?url=" + url.QueryEscape(neighborThreadC)

	// デフォルト = ツリー：B の次の未読リンク（C へ）は素のスレ
	// リンクで、それ経由で C を開くと、保存済み設定で「ツリー表示やで」に
	// なる。
	srv := newSrv(t, true)
	body := openThread(t, srv, neighborThreadB)
	if !strings.Contains(body, nextLink+`"`) && !strings.Contains(body, nextLink+`&`) {
		t.Fatal("default tree: next-unread link should point at thread C")
	}
	if strings.Contains(body, nextLink+"&view=") {
		t.Fatal("prev/next links must not carry their own view mode")
	}
	if body := openThread(t, srv, neighborThreadC); !strings.Contains(body, `<main class="shell tree">`) {
		t.Fatal("default tree: thread C should open in the tree view via the stored setting")
	}

	// デフォルト = 通常：同じ経路で「通常表示やで」が描画される。
	srv = newSrv(t, false)
	openThread(t, srv, neighborThreadB)
	if body := openThread(t, srv, neighborThreadC); strings.Contains(body, `<main class="shell tree">`) {
		t.Fatal("default normal: thread C should open in the normal view")
	}
}

// 設定画面のフォームはデフォルトビューを保存する。設定画面には
// 保存した選択がチェック済みラジオとして再描画される。
func TestHandleSettingsStoresDefaultView(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

	postSettings := func(form string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		srv.handleSettings(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /settings (%s): status = %d, want 303", form, rec.Code)
		}
	}
	storedTree := func() bool {
		t.Helper()
		tree, err := st.DefaultViewTree(context.Background(), "user")
		if err != nil {
			t.Fatalf("DefaultViewTree: %v", err)
		}
		return tree
	}
	settingsBody := func() string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/settings", nil)
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		srv.handleSettings(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /settings: status = %d, want 200", rec.Code)
		}
		return rec.Body.String()
	}

	if storedTree() {
		t.Fatal("default view must start as normal (no setting stored)")
	}
	if body := settingsBody(); !strings.Contains(body, `value="normal" checked`) || strings.Contains(body, `value="tree" checked`) {
		t.Fatal("settings page should render 通常表示 as the checked default view")
	}

	postSettings("default_view=tree")
	if !storedTree() {
		t.Fatal("default view should be tree after the settings post")
	}
	if body := settingsBody(); !strings.Contains(body, `value="tree" checked`) {
		t.Fatal("settings page should render ツリー表示 as the checked default view")
	}

	postSettings("default_view=normal")
	if storedTree() {
		t.Fatal("default view should be normal again after the settings post")
	}
}
