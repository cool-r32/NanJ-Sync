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

// 表示モードはちょうど1つだけや。default-view 設定に保持されとる
// （設定やん → 既定の表示や）。明示的な ?view= なしで開いたスレは
// 保存済み設定に従うで。スレページの「通常表示やで / ツリー表示やで」トグルは
// ビューごとの切り替えやないんや：設定そのものを書き換えるから、他の
// 全スレが同じ開き方になるんや。設定やんのフォームも同じ値を
// 編集するで。デフォルトは通常表示やでやから、
// 設定が保存されとらん時は
// 何も変わらへんのや。
func TestHandleThreadViewDefaultViewSetting(t *testing.T) {
	newSrv := func(t *testing.T, setDefault bool, defaultTree bool) *Server {
		t.Helper()
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: treeDatResult()}
		seedViewerThread(t, srv) // 既読2 / レス5件や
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
		// 既読2やとツリー表示やでは、既読部分がツリーで出るで
		// （res2 が res1 の下にネスト）し、そのあとの新着は自前のブロックに
		// 出るんや。せやから id の並びは res1..res5 になって、
		// ツリーマーカーは既読部分の深さになるんや。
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

	// 設定が保存されとらへん時や：素で開いたら通常表示やでや。v1 の
	// 書き戻し付きで、設定が存在する前と全く一緒やで。
	srv := newSrv(t, false, false)
	assertNormal(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL))
	if read, now, count := readState(t, srv); read != 5 || now != 5 || count != 5 {
		t.Fatalf("no setting, plain open: read/now/count = %d/%d/%d, want 5/5/5", read, now, count)
	}

	// デフォルト = ツリー や：素で開いたらツリー表示やでや。ツリーの
	// 書き戻し範囲が効くで（読み位置は保持、Count は更新）。
	// ?view= が与えられとらんくても一緒やで。
	srv = newSrv(t, true, true)
	assertTree(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL))
	if read, now, count := readState(t, srv); read != 2 || now != 2 || count != 5 {
		t.Fatalf("default tree, plain open: read/now/count = %d/%d/%d, want 2/2/5", read, now, count)
	}

	// デフォルト = ツリー + 明示的な ?view=normal や：このビューは
	// 通常表示やでや（通常の順序、フル書き戻し）。それとトグルが
	// 保存済み設定を通常に書き換えるんや — モードは全体であって、
	// ビューごとやないで。
	srv = newSrv(t, true, true)
	assertNormal(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=normal"))
	if read, now, count := readState(t, srv); read != 5 || now != 5 || count != 5 {
		t.Fatalf("default tree, explicit normal: read/now/count = %d/%d/%d, want 5/5/5", read, now, count)
	}
	if storedTree(t, srv) {
		t.Fatal("explicit ?view=normal must store normal as the global mode")
	}

	// デフォルト = ツリー + 明示的な ?view=tree や：前と一緒でツリーやし、
	// 設定はツリーのままやで。
	srv = newSrv(t, true, true)
	assertTree(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree"))
	if !storedTree(t, srv) {
		t.Fatal("explicit ?view=tree must keep the global mode at tree")
	}

	// デフォルト = 通常（保存済み）+ 明示的な ?view=tree や：ビューは
	// ツリーになって、トグルがツリーを全体モードとして保存するんや。
	srv = newSrv(t, true, false)
	assertTree(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree"))
	if !storedTree(t, srv) {
		t.Fatal("explicit ?view=tree must store tree as the global mode")
	}

	// デフォルト = ツリー や：通常表示やでへのトグルには明示的な
	// view=normal が付くで。それを辿ったら通常表示やでが描かれるんや
	// （トグルのルールで、全体には通常が保存されるで）。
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

// あるスレでビューをトグルしたら、モードは全体に保存されるんや：
// そのあと ?view= なしで開いた別のスレもそれに従うで。トグルした
// モードの書き戻し範囲付きや。戻したら通常表示やでが
// 全体に戻るんや。設定やんのページには
// 同じ保存値が出るで。
func TestHandleThreadViewToggleStoresGlobalMode(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv) // B: 既読1 / 4件、C: 既読0 / 3件 や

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

	// スレ B でツリーへトグルするで。
	assertTreePage(t, getThreadView(t, srv, "/thread?url="+url.QueryEscape(neighborThreadB)+"&view=tree"))
	if !storedTree() {
		t.Fatal("toggling to tree on B must store tree as the global mode")
	}

	// ?view= なしで開いたスレ C は保存済みモードに従うんや：
	// ツリー表示やでになって、ツリーの書き戻し範囲が効くで（読み位置は
	// 保持されて、Count だけ取ってきた総数に更新されるんや）。
	assertTreePage(t, openThread(t, srv, neighborThreadC))
	record, found, err := st.GetThread(context.Background(), "user", neighborThreadC)
	if err != nil || !found {
		t.Fatalf("GetThread C: found=%v err=%v", found, err)
	}
	if record.Read != 0 || record.Now != 0 || record.Count != 5 {
		t.Fatalf("C after tree open: read/now/count = %d/%d/%d, want 0/0/5", record.Read, record.Now, record.Count)
	}

	// 設定やんのページには同じ保存値が出るで。
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings: status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `value="tree" checked`) {
		t.Fatal("settings page should render ツリー表示 as the checked default view after the toggle")
	}

	// B で通常へ戻すで：全体モードもそれに従って、C は
	// また通常表示やでで開くんや。
	assertNormalPage(t, getThreadView(t, srv, "/thread?url="+url.QueryEscape(neighborThreadB)+"&view=normal"))
	if storedTree() {
		t.Fatal("toggling to normal on B must store normal as the global mode")
	}
	assertNormalPage(t, openThread(t, srv, neighborThreadC))
}

// トグルのリンクが出す正確な "tree" / "normal" 以外の ?view= 値は
// トグルやないで：このビューを切り替えたらあかんし、全体モードを
// 書き換えてもあかんのや。（回帰や：関係ない view パラメータが、
// 保存済みモードを
// 通常にリセットしてしもとったんや。）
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

// 隣の未読スレへ移っても、効いとる表示モードは保持されるで。
// prev/next リンク自身には ?view= は付かへんのや：モードは全体で
// 1つだけの設定やから、行き先のスレもそれに従うんや — 設定が
// 設定やんのフォームから来たもんでも、前のページのトグルから
// 来たもんでも一緒やで。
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

	// デフォルト = ツリー や：B の次の未読リンク（C へ）は素のスレ
	// リンクで、それ経由で C を開いたら、保存済み設定でツリー表示やでに
	// なるんや。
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

	// デフォルト = 通常 や：同じ経路で通常表示やでが描かれるんや。
	srv = newSrv(t, false)
	openThread(t, srv, neighborThreadB)
	if body := openThread(t, srv, neighborThreadC); strings.Contains(body, `<main class="shell tree">`) {
		t.Fatal("default normal: thread C should open in the normal view")
	}
}

// 設定やんのフォームはデフォルトビューを保存するで。設定やんのページには
// 保存した選択がチェック済みラジオとして戻って描かれるんや。
func TestHandleSettingsStoresDefaultView(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

	postSettings := func(form string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", basicAuth("user", "pass"))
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
		req.Header.Set("Authorization", basicAuth("user", "pass"))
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
