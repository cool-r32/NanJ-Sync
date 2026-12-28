package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/syncxml"
)

func treeDatResult() *dat.Result {
	bodies := []string{
		"root post",                             // 1
		"&gt;&gt;1 reply",                       // 2 → 1
		"second root",                           // 3
		"&gt;&gt;2 nested",                      // 4 → 2
		"&lt;script&gt;alert(1)&lt;/script&gt;", // 5、アンカーなし
	}
	posts := make([]dat.Post, 0, len(bodies))
	for i, body := range bodies {
		posts = append(posts, dat.Post{
			Number: i + 1,
			Name:   "名無しさん",
			Mail:   "sage",
			Date:   "2026/12/04(金) 12:00:00 ID:xxxxxxxx",
			Body:   body,
		})
	}
	return &dat.Result{
		Thread: &dat.Thread{Title: "viewer thread", Posts: posts},
		Source: dat.SourceDat,
	}
}

func getThreadView(t *testing.T, srv *Server, target string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200: %s", target, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func resOrder(t *testing.T, body string, ids ...string) {
	t.Helper()
	prev := -1
	for _, id := range ids {
		idx := strings.Index(body, `id="`+id+`"`)
		if idx < 0 {
			t.Fatalf("page is missing %s", id)
		}
		if idx < prev {
			t.Fatalf("%s appears out of order (want sequence %v)", id, ids)
		}
		prev = idx
	}
}

func TestHandleThreadViewTreeMode(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")

	// seed は Read=2。そのためページは既読ツリー（1 と、その
	// 子の 2）のあとに、新着が自前のブロックで続く
	// （番号順に 3, 4, 5）— ChMate の並び。レス4は
	// 2への返信だが新着なので、ツリーでは 2 の下には
	// ネストしない。新ブロックの中で、前に付けられた 2 の
	// グレーコピーの1段下に置かれる。レス3と5には
	// アンカーが無いため、コピーは付かず、深さは
	// 0 のまま。
	resOrder(t, body, "res1", "res2", "res3", "res4", "res5")
	if !strings.Contains(body, `id="res2" data-depth="1"`) {
		t.Fatal("tree view should carry the read child's depth (res2 at data-depth=1)")
	}
	if !strings.Contains(body, `id="res4" data-depth="1"`) {
		t.Fatal("a new post with a context copy hangs one level under it (res4 at data-depth=1)")
	}
	for _, id := range []string{"res3", "res5"} {
		if !strings.Contains(body, `id="`+id+`" data-depth="0"`) {
			t.Fatalf("a new post without a context copy stays flat (%s at data-depth=0)", id)
		}
	}
	// 文脈コピーはちょうど1つだけ（レス4用のレス2のコピー）。res3 と
	// res4 の間に置かれ、自前の id は持たない：res2 の
	// id はページにちょうど1回だけ出る。
	if got := strings.Count(body, `<article class="post context" data-depth="0">`); got != 1 {
		t.Fatalf("context copies = %d, want 1 (post 2 attached to new post 4)", got)
	}
	if got := strings.Count(body, `id="res2"`); got != 1 {
		t.Fatalf(`id="res2" appears %d times, want exactly 1 (the copy carries no id)`, got)
	}
	copyIdx := strings.Index(body, `class="post context"`)
	if idx := strings.Index(body, `id="res3"`); copyIdx < idx {
		t.Fatal("the context copy should follow the new block's first post (res3)")
	}
	if idx := strings.Index(body, `id="res4"`); copyIdx > idx {
		t.Fatal("the context copy should directly precede its new post (res4)")
	}
	// 「通常表示やで」へのトグルが戻りとして出る。
	if !strings.Contains(body, "通常表示") {
		t.Fatal("tree view should link back to the normal view")
	}
	// 保存済みマークアップはツリー表示でもエスケープされている。
	if strings.Contains(body, "<script>alert(1)") {
		t.Fatal("tree view must not contain unescaped script from a post body")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("stored script text should display as text in tree view")
	}
	// アンカーは相変わらずスレ内ジャンプリンクとして描かれる。
	if !strings.Contains(body, `<a href="#res1">&gt;&gt;1</a>`) {
		t.Fatal("tree view should keep anchor jump links")
	}
}

// 回帰：ツリー表示を開いても未読レスを消費してはならない。
// ツリーはレスを返信構造で並べ替えるため、「開いた」は
// 時系列表示のように「全部読んだ」にはならない。
// そのためツリー表示の書き戻しは Read/Now を保存位置のままにして、
// Count だけを取ってきた総数に更新する。通常表示では
// v1 の書き戻し（末尾まで既読）が、同じ seed 状態から
// 保持される。
func TestHandleThreadViewTreeDoesNotMarkAllRead(t *testing.T) {
	seed := func(t *testing.T, srv *Server) {
		t.Helper()
		req := syncxml.Request{
			SyncNumber: 0,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: viewerThreadURL, Title: "viewer thread", Read: 2, Now: 2, Count: 4},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
		}
		if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
			t.Fatalf("seed ReplaceSnapshot: %v", err)
		}
	}
	getRecord := func(t *testing.T, srv *Server) (int64, int64, int64, int64) {
		t.Helper()
		record, found, err := srv.store.GetThread(context.Background(), "user", viewerThreadURL)
		if err != nil || !found {
			t.Fatalf("GetThread: found=%v err=%v", found, err)
		}
		return record.Read, record.Now, record.Count, record.Unread()
	}

	// ツリー表示：読み位置は生き残って、Count は取ってきた
	// 総数（5）に追いつく。そのため未見のレス3件は未読のまま。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	seed(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")
	// 新着分離でもレス3-5は新着とマークされている。
	if !strings.Contains(body, `<article class="post new" id="res3"`) {
		t.Fatal("tree view should still mark posts after the read position as new")
	}
	if read, now, count, unread := getRecord(t, srv); read != 2 || now != 2 || count != 5 || unread != 3 {
		t.Fatalf("after tree view: read/now/count/unread = %d/%d/%d/%d, want 2/2/5/3", read, now, count, unread)
	}

	// 同じ seed 状態からの通常表示：確立済みの v1 の
	// 書き戻しでスレは末尾まで既読になる。
	st2 := openAppTestStore(t)
	t.Cleanup(func() { _ = st2.Close() })
	srv2 := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st2)
	srv2.dat = stubDatFetcher{result: treeDatResult()}
	seed(t, srv2)

	getThreadView(t, srv2, "/thread?url="+viewerThreadURL)
	if read, now, count, unread := getRecord(t, srv2); read != 5 || now != 5 || count != 5 || unread != 0 {
		t.Fatalf("after normal view: read/now/count/unread = %d/%d/%d/%d, want 5/5/5/0", read, now, count, unread)
	}
}

// 回帰：ツリー表示に切り替えても、最初の未読レスに
// 着地しなければならない。通常表示でスレを開くと読み位置は
// 末尾まで書き戻されるため、ツリー表示が要求される頃には
// サーバーは保存位置から未読の先頭を導出できない — そのため
// トグルリンクがそれを #resN フラグメントとして運ぶ。ブラウザ自身の
// アンカージャンプが残りを処理する。ツリー表示を直接開いた時（読み位置は
// 無事なもの）は、通常のジャンプスクリプト経由で同じターゲットを
// 使う。
func TestHandleThreadViewTreeJumpToUnreadHead(t *testing.T) {
	newSrv := func(t *testing.T) *Server {
		t.Helper()
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: treeDatResult()}
		seedViewerThread(t, srv) // 既読2 / レス5件
		return srv
	}

	// ツリー表示を直接開く場合：ジャンプスクリプトは最初の
	// 未読レス（res3）をターゲットにする。通常表示と全く同じ。対象
	// 要素はツリー順の中に存在する。
	srv := newSrv(t)
	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")
	if !strings.Contains(body, "getElementById('res3')") {
		t.Fatal("tree view should jump to the first unread post (res3)")
	}
	if !strings.Contains(body, `id="res3"`) {
		t.Fatal("tree view should contain the jump target element res3")
	}
	// 「通常表示やで」へのトグル（フローティングバーのもの）も
	// 同じフラグメントを運ぶ。そのためその方向の切り替えでも
	// 位置は生き残る。
	normalToggle := regexp.MustCompile(`href="/thread\?url=[^"]*#res3">通常表示やで</a>`)
	if got := len(normalToggle.FindAllString(body, -1)); got != 1 {
		t.Fatalf("tree view should carry the unread head in the normal-view toggle, found %d", got)
	}

	// 報告されたフロー：通常表示で開いて（読み位置が消費される）、
	// そのあとトグルで切り替える。トグルリンク
	// （フローティングバーのもの）は未読の先頭をフラグメントとして
	// 運ばなければならない。ツリー表示が res3 で開くように。先頭ではない。
	srv = newSrv(t)
	body = getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	if !strings.Contains(body, "getElementById('res3')") {
		t.Fatal("normal view should jump to the first unread post (res3)")
	}
	if got := strings.Count(body, "view=tree#res3"); got != 1 {
		t.Fatalf("normal view should carry the unread head in its tree toggle, found %d of view=tree#res3", got)
	}
	// トグルを辿る場合：読み位置はもう消費済みのため、
	// ツリーページは未読の先頭をもう導出できない — スレは今や
	// 全部既読として読め、ページは代わりに全部既読の着地
	// （res5）を導出する。トグルは #res3 フラグメント付きで届き、
	// ジャンプスクリプトはフラグメントでガードされているため、
	// ブラウザはそれでも res3 に着地する。フラグメントの対象は
	// ツリーページに存在しなければならない。
	body = getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")
	if strings.Contains(body, "getElementById('res3')") {
		t.Fatal("tree view after the normal view consumed the read position should not target the unread head (res3)")
	}
	if !strings.Contains(body, "getElementById('res5')") {
		t.Fatal("tree view of the now fully read thread should derive the fully-read landing (res5)")
	}
	if !strings.Contains(body, "window.location.hash") {
		t.Fatal("jump script should be fragment-guarded so the toggle's #res3 landing is not overridden")
	}
	if !strings.Contains(body, `id="res3"`) {
		t.Fatal("tree view should contain the fragment target element res3")
	}

	// 全部既読（未読レスなし）：両ビューとも今は先頭ではなく
	// 最後のレス（res5）に着地する。トグルはその着地を
	// フラグメントとして運ぶ。（置き換わった期待：昔は全部既読スレには
	// ジャンプ自体が一切ない、と主張していた。）
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv = New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: viewerThreadURL, Title: "viewer thread", Read: 5, Now: 5, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	body = getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	if !strings.Contains(body, "getElementById('res5')") {
		t.Fatal("fully read thread (normal view) should jump to the last post (res5)")
	}
	if got := strings.Count(body, "view=tree#res5"); got != 1 {
		t.Fatalf("fully read thread (normal view) should carry the last post in its tree toggle, found %d of view=tree#res5", got)
	}
	body = getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")
	if !strings.Contains(body, "getElementById('res5')") {
		t.Fatal("fully read thread (tree view) should jump to the last post (res5)")
	}
	lastPostToggle := regexp.MustCompile(`href="/thread\?url=[^"]*#res5">通常表示やで</a>`)
	if got := len(lastPostToggle.FindAllString(body, -1)); got != 1 {
		t.Fatalf("fully read thread (tree view) should carry the last post in the normal-view toggle, found %d", got)
	}
}

// 初期着地には3つの分岐がある。両ビュー共通：
//   - 未読レスが残っている時：最初の未読レスに着地する；
//   - 全部既読：最後のレスに着地する（専ブラ風）；
//   - 初回オープン（Read = 0）：ジャンプなし — 初回読みは
//     先頭から始まり、「全部既読」扱いにはならない。
func TestHandleThreadViewJumpLanding(t *testing.T) {
	newSrv := func(t *testing.T, read, now, count int) *Server {
		t.Helper()
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: treeDatResult()} // レス5件
		req := syncxml.Request{
			SyncNumber: 0,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: viewerThreadURL, Title: "viewer thread", Read: int64(read), Now: int64(now), Count: int64(count)},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
		}
		if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
			t.Fatalf("seed ReplaceSnapshot: %v", err)
		}
		return srv
	}
	targets := []string{"/thread?url=" + viewerThreadURL, "/thread?url=" + viewerThreadURL + "&view=tree"}

	// 全部既読：両ビューとも最後のレス（res5）へジャンプする。対象
	// 要素は存在して、モードトグルは同じ着地をフラグメントとして
	// 運ぶ。
	for _, target := range targets {
		body := getThreadView(t, newSrv(t, 5, 5, 5), target)
		if !strings.Contains(body, "getElementById('res5')") {
			t.Fatalf("fully read (%s): should jump to the last post (res5)", target)
		}
		if !strings.Contains(body, `id="res5"`) {
			t.Fatalf("fully read (%s): jump target element res5 missing", target)
		}
		if !strings.Contains(target, "view=tree") {
			if got := strings.Count(body, "view=tree#res5"); got != 1 {
				t.Fatalf("fully read (normal view): tree toggle should carry #res5, found %d", got)
			}
		} else {
			toggle := regexp.MustCompile(`href="/thread\?url=[^"]*#res5">通常表示やで</a>`)
			if got := len(toggle.FindAllString(body, -1)); got != 1 {
				t.Fatalf("fully read (tree view): normal toggle should carry #res5, found %d", got)
			}
		}
	}

	// 未読レスが残っている時：両ビューとも最初の
	// 未読レス（res3）への着地は変わらない。
	for _, target := range targets {
		body := getThreadView(t, newSrv(t, 2, 2, 5), target)
		if !strings.Contains(body, "getElementById('res3')") {
			t.Fatalf("unread (%s): should jump to the first unread post (res3)", target)
		}
	}

	// 初回オープン（Read = 0）：どちらのビューもジャンプを出さず、
	// トグルはフラグメントを運ばない — スレは先頭から読まれる。
	treeToggleFrag := regexp.MustCompile(`view=tree#res\d+`)
	normalToggleFrag := regexp.MustCompile(`#res\d+">通常表示`)
	for _, target := range targets {
		body := getThreadView(t, newSrv(t, 0, 0, 5), target)
		if strings.Contains(body, "getElementById('res") {
			t.Fatalf("first open (%s): should not emit a jump script", target)
		}
		if treeToggleFrag.MatchString(body) || normalToggleFrag.MatchString(body) {
			t.Fatalf("first open (%s): toggles should not carry a jump fragment", target)
		}
	}
}

func seedViewerThreadRead(t *testing.T, srv *Server, read, count int64) {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: viewerThreadURL, Title: "viewer thread", Read: read, Now: read, Count: count},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
}

// ツリー表示での新着の ChMate 並び：既読部分は
// ツリーのまま。新着レスは自前のフォレストとしてそのあとに続く —
// 別の新着レスにアンカーした新着レスは、その実在レスの下にネストする
// （コピーなし：対象はもうブロックの中にいるため、コピーを出すと
// 2回出てしまう）。一方、既読レスにアンカーした新着レスは、
// アンカー対象のグレーコピーを自分の直前に、自分の1段上に
// 運ぶルートになる。フィクスチャ
// （Read=3）：1 がルート、2 →1、3 →2 が既読；4 →1（既読ターゲット）、
// 5（アンカーなし）、6 →5（新着ターゲット）、7 →99（存在しない）が新着。
func chmateTreeDatResult() *dat.Result {
	bodies := []string{
		"root post body",             // 1
		"&gt;&gt;1 read reply",       // 2 → 1
		"&gt;&gt;2 read nested",      // 3 → 2
		"&gt;&gt;1 new reply",        // 4 → 1（既読ターゲット）
		"plain new post",             // 5（アンカーなし）
		"&gt;&gt;5 new reply to new", // 6 → 5（新着ターゲット）
		"&gt;&gt;99 lost anchor",     // 7 → 存在しないもの
	}
	posts := make([]dat.Post, 0, len(bodies))
	for i, body := range bodies {
		posts = append(posts, dat.Post{
			Number: i + 1,
			Name:   "名無しさん",
			Mail:   "sage",
			Date:   "2026/12/04(金) 12:00:00 ID:xxxxxxxx",
			Body:   body,
		})
	}
	return &dat.Result{
		Thread: &dat.Thread{Title: "viewer thread", Posts: posts},
		Source: dat.SourceDat,
	}
}

func TestHandleThreadViewTreeNewArrivalsChMateStyle(t *testing.T) {
	newSrv := func(t *testing.T) *Server {
		t.Helper()
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: chmateTreeDatResult()}
		seedViewerThreadRead(t, srv, 3, 7)
		return srv
	}

	body := getThreadView(t, newSrv(t), "/thread?url="+viewerThreadURL+"&view=tree")

	// 実在レスはこの順序で出る：既読ツリー 1, 2, 3
	// （その深さ付きで）、そのあと新フォレスト 4, 5, 6, 7。アンカー
	// 対象（1）が既読部分にある新着レス4だけが文脈コピーを運んで、
	// その1段下にぶら下がる。新着レス6はフォレストの中で
	// 実在の対象5の下にネストするため、コピーなしで深さ1に
	// 置かれる。新着レス5（アンカー
	// なし）と7（存在しないレスへのアンカー）は素の
	// ルートで、深さ0。
	resOrder(t, body, "res1", "res2", "res3", "res4", "res5", "res6", "res7")
	if !strings.Contains(body, `id="res3" data-depth="2"`) {
		t.Fatal("the read part keeps its tree depths (res3 at data-depth=2)")
	}
	if !strings.Contains(body, `id="res4" data-depth="1"`) {
		t.Fatal("a new post with a context copy hangs one level under it (res4 at data-depth=1)")
	}
	if !strings.Contains(body, `id="res6" data-depth="1"`) {
		t.Fatal("a new post anchored to another new post nests under the real target (res6 at data-depth=1)")
	}
	for _, id := range []string{"res5", "res7"} {
		if !strings.Contains(body, `id="`+id+`" data-depth="0"`) {
			t.Fatalf("a root of the new forest without a context copy stays at depth 0 (%s)", id)
		}
	}

	// 文脈コピーはちょうど1つだけ：新着レス4用のレス1。レス6の
	// 対象（5）は新着なので、コピーはない。レス7のアンカーは
	// 存在するレスを名指ししていないため、それもない。コピーは
	// 新着マークされず id も持たない。そのため実在レスの id はすべて
	// ちょうど1回だけ出る。
	if got := strings.Count(body, `<article class="post context" data-depth="0">`); got != 1 {
		t.Fatalf("context copies = %d, want 1 (post 1 for new post 4 only)", got)
	}
	if got := strings.Count(body, `class="post new"`); got != 4 {
		t.Fatalf("new-marked posts = %d, want 4 (posts 4-7; copies are not new)", got)
	}
	for _, id := range []string{"res1", "res2", "res3", "res4", "res5", "res6", "res7"} {
		if got := strings.Count(body, `id="`+id+`"`); got != 1 {
			t.Fatalf(`id=%q appears %d times, want exactly 1`, id, got)
		}
	}
	// コピーは対象の本文を見せる：レス1の本文は2回出る
	// （実在レスとコピー）。全ての新着レスの本文はちょうど1回だけ
	// 出る — 連続した新着レスの並びの中で、実在としても
	// グレーコピーとしても両方出るものはない。
	if got := strings.Count(body, "root post body"); got != 2 {
		t.Fatalf(`"root post body" appears %d times, want 2 (res1 and its copy)`, got)
	}
	if got := strings.Count(body, "plain new post"); got != 1 {
		t.Fatalf(`"plain new post" appears %d times, want 1 (res5 only; no copy for res6)`, got)
	}
	if got := strings.Count(body, "new reply to new"); got != 1 {
		t.Fatalf(`"new reply to new" appears %d times, want 1 (res6 only)`, got)
	}
	// 配置：コピーは res3 と res4 の間に置かれる。
	copyIdx := strings.Index(body, `class="post context"`)
	if idx := strings.Index(body, `id="res3"`); copyIdx < idx {
		t.Fatal("the context copy should follow the read tree (after res3)")
	}
	if idx := strings.Index(body, `id="res4"`); copyIdx > idx {
		t.Fatal("the context copy should directly precede its new post (res4)")
	}
	// コピーは表示済みレス追跡の外にある：スクリプトは相変わらず
	// res id で article を選ぶ。コピーはそれを
	// 持っていないため。
	if !strings.Contains(body, `querySelectorAll('article.post[id^="res"]')`) {
		t.Fatal("tree view should keep the id-based displayed-posts tracker")
	}
	// 撤去された新着ナビはツリー表示でもない。
	if strings.Contains(body, "前回読んだ場所") || strings.Contains(body, "新着の先頭へ") {
		t.Fatal("tree view should not contain the removed new-arrival nav")
	}

	// 同じスレの通常表示では、その並びは触れられない：
	// 時系列で、コピーなしで、各本文は1回だけ。
	body = getThreadView(t, newSrv(t), "/thread?url="+viewerThreadURL)
	resOrder(t, body, "res1", "res2", "res3", "res4", "res5", "res6", "res7")
	if strings.Contains(body, "post context") {
		t.Fatal("normal view must not contain context copies")
	}
	if got := strings.Count(body, "root post body"); got != 1 {
		t.Fatalf(`normal view: "root post body" appears %d times, want 1`, got)
	}
	if got := strings.Count(body, `class="post new"`); got != 4 {
		t.Fatalf("normal view: new-marked posts = %d, want 4", got)
	}
}

// 深さにおける新着フォレスト：新着レス同士のチェーンは
// ネストし続け、文脈コピーがルートに与える1段シフトは、
// ルートだけでなくルートのサブツリー全体に効く。
// フィクスチャ（Read=2）：1、2 →1 が既読；新着レスは
// 3 →2（既読ターゲット：コピー付きルート、シフト済み）、4 →3 と 5 →4
// （シフトしたチェーン）、6（アンカーなし：素のルート）と 7 →6
// （素のルートの下にネスト、シフトなし）。
func forestTreeDatResult() *dat.Result {
	bodies := []string{
		"forest read root",       // 1
		"&gt;&gt;1 read reply",   // 2 → 1
		"&gt;&gt;2 chain head",   // 3 → 2（既読ターゲット）
		"&gt;&gt;3 chain middle", // 4 → 3
		"&gt;&gt;4 chain tail",   // 5 → 4
		"forest plain root",      // 6（アンカーなし）
		"&gt;&gt;6 plain child",  // 7 → 6
	}
	posts := make([]dat.Post, 0, len(bodies))
	for i, body := range bodies {
		posts = append(posts, dat.Post{
			Number: i + 1,
			Name:   "名無しさん",
			Mail:   "sage",
			Date:   "2026/12/04(金) 12:00:00 ID:xxxxxxxx",
			Body:   body,
		})
	}
	return &dat.Result{
		Thread: &dat.Thread{Title: "viewer thread", Posts: posts},
		Source: dat.SourceDat,
	}
}

func TestHandleThreadViewTreeNewForestChains(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: forestTreeDatResult()}
	seedViewerThreadRead(t, srv, 2, 7)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")

	// 既読ツリー（1, 2）、そのあとフォレスト：2 のコピー、
	// シフトしたチェーン 3, 4, 5、そのあと素のルート6と
	// その子の 7。実在レスは全部ちょうど1回だけ出る。
	resOrder(t, body, "res1", "res2", "res3", "res4", "res5", "res6", "res7")
	for _, id := range []string{"res1", "res2", "res3", "res4", "res5", "res6", "res7"} {
		if got := strings.Count(body, `id="`+id+`"`); got != 1 {
			t.Fatalf(`id=%q appears %d times, want exactly 1`, id, got)
		}
	}
	// 既読アンカーのルート（3）はコピーの1段下にぶら下がり、
	// シフトはサブツリーに通る：4 と
	// 5 は深さ2と3に置かれる。フォレストでの深さ（1と2）より
	// 1段深い。
	if !strings.Contains(body, `id="res3" data-depth="1"`) {
		t.Fatal("the read-anchored root should hang under its copy (res3 at data-depth=1)")
	}
	if !strings.Contains(body, `id="res4" data-depth="2"`) {
		t.Fatal("the shift should carry into the subtree (res4 at data-depth=2)")
	}
	if !strings.Contains(body, `id="res5" data-depth="3"`) {
		t.Fatal("the shift should carry into the subtree (res5 at data-depth=3)")
	}
	// 素のルートとその子はフォレストの深さを保つ：
	// コピーなし、シフトなし。
	if !strings.Contains(body, `id="res6" data-depth="0"`) {
		t.Fatal("a new root without an anchor stays at depth 0 (res6)")
	}
	if !strings.Contains(body, `id="res7" data-depth="1"`) {
		t.Fatal("a new post nested under a plain new root keeps its forest depth (res7 at data-depth=1)")
	}
	// 文脈コピーはちょうど1つだけ（レス3用のレス2）。res3 の
	// 直前に置かれる。そのためレス2の本文は2回出て、
	// 他の本文は全部1回だけ出る。
	if got := strings.Count(body, `<article class="post context" data-depth="0">`); got != 1 {
		t.Fatalf("context copies = %d, want 1 (post 2 for new post 3)", got)
	}
	copyIdx := strings.Index(body, `class="post context"`)
	if idx := strings.Index(body, `id="res2"`); copyIdx < idx {
		t.Fatal("the context copy should follow the read tree (after res2)")
	}
	if idx := strings.Index(body, `id="res3"`); copyIdx > idx {
		t.Fatal("the context copy should directly precede its new post (res3)")
	}
	if got := strings.Count(body, "read reply"); got != 2 {
		t.Fatalf(`"read reply" appears %d times, want 2 (res2 and its copy)`, got)
	}
	for _, text := range []string{"chain head", "chain middle", "chain tail", "forest plain root", "plain child"} {
		if got := strings.Count(body, text); got != 1 {
			t.Fatalf("%q appears %d times, want 1", text, got)
		}
	}
}

// 既読境界で分けるものがない時 — 初回読み（Read=0、全レス
// 新着マーク付き）か全部既読スレ — は、ツリー表示は全レスに
// 対する素の単一ツリーのまま。
// ChMate 並びが来る前と全く同じ：レス4はまた 2 の下に
// ネストして、文脈コピーは出ない。
func TestHandleThreadViewTreePlainWithoutNewArrivals(t *testing.T) {
	for _, read := range []int64{0, 5} {
		st := openAppTestStore(t)
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: treeDatResult()}
		seedViewerThreadRead(t, srv, read, 5)

		body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")
		resOrder(t, body, "res1", "res2", "res4", "res3", "res5")
		if !strings.Contains(body, `id="res4" data-depth="2"`) {
			t.Fatalf("read=%d: plain tree should nest res4 at data-depth=2", read)
		}
		if strings.Contains(body, "post context") {
			t.Fatalf("read=%d: no new arrivals means no context copies", read)
		}
		if read == 5 && strings.Contains(body, `class="post new"`) {
			t.Fatal("fully read: nothing is new-marked")
		}
		_ = st.Close()
	}
}

func TestHandleThreadViewNormalModeUnaffected(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)

	// 時系列順で、ツリーの字下げなしで、トグルは出る。
	resOrder(t, body, "res1", "res2", "res3", "res4", "res5")
	if strings.Contains(body, `id="res4" data-depth="2"`) {
		t.Fatal("normal view must not carry tree depths")
	}
	if !strings.Contains(body, "ツリー表示") || !strings.Contains(body, "view=tree") {
		t.Fatal("normal view should link to the tree view")
	}
}
