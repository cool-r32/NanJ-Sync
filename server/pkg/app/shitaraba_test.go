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
	"github.com/romtenma/monasync/pkg/syncxml"
)

const shitarabaThreadURL = "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"

// sampleShitarabaResult は、したらばスレについて DAT 層が返すやつの鏡や
// （dat.ParseShitaraba の出力や）：レスには板自身の番号が
// 付いとって、ID は日付
// フィールドに畳み込まれとるんや。
func sampleShitarabaResult() *dat.Result {
	return &dat.Result{
		Thread: &dat.Thread{
			Title: "したらばテストスレ",
			Posts: []dat.Post{
				{Number: 1, Name: "名無しさん", Mail: "sage", Date: "2024/09/01(日) 10:00:00 ID:AbCdEfGh", Body: "スレ立て本文です"},
				{Number: 2, Name: "名無しさん", Date: "2024/09/01(日) 10:01:00 ID:XyZ12345", Body: ">>1 ありがとう"},
				{Number: 3, Name: "名無しさん", Date: "2024/09/01(日) 10:03:00", Body: "三つ目のレスです"},
			},
		},
		Source: dat.SourceRawmode,
	}
}

func seedShitarabaThread(t *testing.T, srv *Server, read, count int64) {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: shitarabaThreadURL, Title: "したらばテストスレ", Read: read, Now: read, Count: count},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
}

func newShitarabaServer(t *testing.T) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleShitarabaResult()}
	return srv
}

// したらばのお気に入りは他のスレと同じく描かれるで：タイトルの
// 見出しは保存済み URL へリンクし、レスは順序どおりに出て、
// 開いたら位置が末尾まで書き戻されるんや。
func TestHandleThreadViewShitarabaNormal(t *testing.T) {
	srv := newShitarabaServer(t)
	seedShitarabaThread(t, srv, 1, 2)

	body := getThreadView(t, srv, "/thread?url="+url.QueryEscape(shitarabaThreadURL))
	for _, want := range []string{
		`<h1 id="top"><a href="` + shitarabaThreadURL + `" target="_blank" rel="noopener">したらばテストスレ</a></h1>`,
		"スレ立て本文です",
		"三つ目のレスです",
		`id="res3"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("normal view should contain %q", want)
		}
	}
	// seed は read=1 や：最初の未読レスは2やから、ページは
	// そこへジャンプするんや。
	if !strings.Contains(body, "getElementById('res2')") {
		t.Fatal("view should jump to the first unread post (res2)")
	}

	record, found, err := srv.store.GetThread(context.Background(), "user", shitarabaThreadURL)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.Read != 3 || record.Now != 3 || record.Count != 3 {
		t.Fatalf("after view: read/now/count = %d/%d/%d, want 3/3/3", record.Read, record.Now, record.Count)
	}
}

// ツリー表示では、したらばのレスも 5ch のレスと全く同じく >> アンカーで
// ネストするんや：レス2はレス1への返信やから1段深く描かれて、
// アンカーなしのレス3はルートのままやで。
func TestHandleThreadViewShitarabaTree(t *testing.T) {
	srv := newShitarabaServer(t)
	seedShitarabaThread(t, srv, 0, 0)

	body := getThreadView(t, srv, "/thread?url="+url.QueryEscape(shitarabaThreadURL)+"&view=tree")
	if !strings.Contains(body, "スレ立て本文です") || !strings.Contains(body, "三つ目のレスです") {
		t.Fatal("tree view should contain the post bodies")
	}
	post1 := strings.Index(body, `id="res1"`)
	post2 := strings.Index(body, `id="res2"`)
	post3 := strings.Index(body, `id="res3"`)
	if post1 < 0 || post2 < 0 || post3 < 0 || !(post1 < post2 && post2 < post3) {
		t.Fatalf("tree order res1<res2<res3 not found: %d/%d/%d", post1, post2, post3)
	}
	// 深さはレス要素そのものに描かれるで：レス2はレス1の
	// 1段下にぶら下がって、ルートは深さ0のままや。
	if !strings.Contains(body, `id="res1" data-depth="0"`) || !strings.Contains(body, `id="res2" data-depth="1"`) || !strings.Contains(body, `id="res3" data-depth="0"`) {
		t.Fatal("tree view should nest post 2 one level under post 1")
	}
}

// 書き込み有効やと、したらばスレページにも 5ch スレページと同じく
// 書き込みリンクが出るで：書き込みは両ネットワーク対応や。
// 書き込み無効やと何も出えへんのや。
func TestHandleThreadViewShitarabaHasPostLink(t *testing.T) {
	srv := newShitarabaServer(t)
	srv.setPosterForTest(&stubPoster{})
	seedShitarabaThread(t, srv, 0, 0)

	for _, path := range []string{
		"/thread?url=" + url.QueryEscape(shitarabaThreadURL),
		"/thread?url=" + url.QueryEscape(shitarabaThreadURL) + "&view=tree",
	} {
		body := getThreadView(t, srv, path)
		if !strings.Contains(body, "/threads/post?url="+url.QueryEscape(shitarabaThreadURL)) {
			t.Fatalf("%s: したらば thread page should offer posting", path)
		}
	}

	srv.setPosterForTest(nil)
	body := getThreadView(t, srv, "/thread?url="+url.QueryEscape(shitarabaThreadURL))
	if strings.Contains(body, "/threads/post?url=") {
		t.Fatal("したらば thread page must not offer posting when posting is disabled")
	}
}

// 新着チェックは、したらばスレも他のスレと同じく確認するで：
// 取ってきたレス総数は Count に畳み込まれる（読み位置は絶対に
// 動かへん）。せやからスレが永遠に「未確認」のままにはならへんのや。
func TestRunFreshCheckConfirmsShitaraba(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = mapDatFetcher{results: map[string]*dat.Result{
		shitarabaThreadURL: datResultWithPosts(6),
	}}
	seedShitarabaThread(t, srv, 2, 2)

	srv.runFreshCheck(context.Background(), "user", srv.freshEpochOf("user"))

	status := srv.freshStatusSnapshot("user")
	if status.Total != 1 || status.Checked != 1 || status.Failed != 0 {
		t.Fatalf("status = total %d, checked %d, failed %d; want 1/1/0", status.Total, status.Checked, status.Failed)
	}
	if status.WithNew != 1 {
		t.Fatalf("with_new = %d, want 1 (count 2→6 is news)", status.WithNew)
	}
	record, found, err := srv.store.GetThread(context.Background(), "user", shitarabaThreadURL)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.Read != 2 || record.Now != 2 || record.Count != 6 {
		t.Fatalf("counters = %d/%d/%d, want 2/2/6 (Count advanced, position untouched)", record.Read, record.Now, record.Count)
	}
}

// 削除欠けのある、したらばスレを端から端までや：raw 形式は
// 削除されたレスの行を落とすから、取ってきたレスは 1, 2, 4, 5 と
// 番号が付く。一方保存済みカウンタ（ChMate から同期したやつ）は
// 板自身の単位や — Count 5、Read 2 や。ビューは最初の未読の
// 実在レス（あらへん3やなく4）へジャンプして、res3 要素は描かず、
// 位置を同じ単位（5）で書き戻さなあかんのや。
// 幽霊未読が残ったらあかんで。
func TestHandleThreadViewShitarabaGapNumbers(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: &dat.Result{
		Thread: &dat.Thread{
			Title: "したらばテストスレ",
			Posts: []dat.Post{
				{Number: 1, Name: "名無しさん", Date: "2024/09/01(日) 10:00:00", Body: "一つ目"},
				{Number: 2, Name: "名無しさん", Date: "2024/09/01(日) 10:01:00", Body: "二つ目"},
				{Number: 4, Name: "名無しさん", Date: "2024/09/01(日) 10:03:00", Body: "四つ目（3は削除済み）"},
				{Number: 5, Name: "名無しさん", Date: "2024/09/01(日) 10:04:00", Body: "五つ目"},
			},
		},
		Source: dat.SourceRawmode,
	}}
	seedShitarabaThread(t, srv, 2, 5)

	body := getThreadView(t, srv, "/thread?url="+url.QueryEscape(shitarabaThreadURL))
	if !strings.Contains(body, "getElementById('res4')") {
		t.Fatal("view should jump to res4, the first unread post in the board's numbering")
	}
	if strings.Contains(body, `id="res3"`) {
		t.Fatal("the deleted post 3 must not render an element")
	}
	if !strings.Contains(body, `id="res5"`) {
		t.Fatal("post 5 should render with its own number")
	}

	record, found, err := srv.store.GetThread(context.Background(), "user", shitarabaThreadURL)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.Read != 5 || record.Now != 5 || record.Count != 5 {
		t.Fatalf("after view: read/now/count = %d/%d/%d, want 5/5/5 (board units)", record.Read, record.Now, record.Count)
	}
}

// 板ページは、したらばの板でも動くで：行には正規の、したらば
// read.cgi URL が付き、保存済みお気に入りは登録済みやでとマークされ、
// 未登録スレは追加できるんや — 追加は、したらば URL 形式を
// 受け付けなあかんのや。
func TestHandleBoardPageShitaraba(t *testing.T) {
	srv := newShitarabaServer(t)
	srv.subject = stubSubjectFetcher{threads: []dat.SubjectThread{
		{Key: "1504256668", Title: "したらばテストスレ", Count: 4},
		{Key: "1504300000", Title: "新しいスレ", Count: 9},
	}}
	seedShitarabaThread(t, srv, 4, 4)

	req := httptest.NewRequest(http.MethodGet, "/board?from="+url.QueryEscape(shitarabaThreadURL), nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleBoardPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "computer/44649") || !strings.Contains(body, "jbbs.shitaraba.net") {
		t.Fatal("board page should name the したらば board (category/id) and host")
	}
	if !strings.Contains(body, "登録済み") {
		t.Fatal("the seeded favorite should be marked registered")
	}
	newURL := "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504300000/"
	if !strings.Contains(body, `value="`+newURL+`"`) {
		t.Fatal("unregistered thread's add form should carry its canonical したらば URL")
	}

	// お気に入りリストは、したらばの行をその板ページへリンクするで。
	adminReq := httptest.NewRequest(http.MethodGet, "/", nil)
	adminReq.Header.Set("Authorization", basicAuth("user", "pass"))
	adminRec := httptest.NewRecorder()
	srv.handleAdminPage(adminRec, adminReq)
	if !strings.Contains(adminRec.Body.String(), "/board?from="+url.QueryEscape(shitarabaThreadURL)) {
		t.Fatal("admin page should link the したらば row to its board page")
	}

	// フォーム経由で新しいスレを追加したら登録されるんや。
	form := url.Values{
		"url":   {newURL},
		"title": {"新しいスレ"},
		"count": {"9"},
		"from":  {shitarabaThreadURL},
	}
	addReq := httptest.NewRequest(http.MethodPost, "/threads/add", strings.NewReader(form.Encode()))
	addReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	addReq.Header.Set("Authorization", basicAuth("user", "pass"))
	addRec := httptest.NewRecorder()
	srv.handleAddThread(addRec, addReq)
	if addRec.Code != http.StatusSeeOther {
		t.Fatalf("add status = %d, want 303: %s", addRec.Code, addRec.Body.String())
	}
	if location := addRec.Header().Get("Location"); !strings.HasPrefix(location, "/board?from=") {
		t.Fatalf("add redirect = %q, want back to the したらば board page", location)
	}
	record, found, err := srv.store.GetThread(context.Background(), "user", newURL)
	if err != nil || !found {
		t.Fatalf("GetThread(added): found=%v err=%v", found, err)
	}
	if record.Title != "新しいスレ" || record.Count != 9 || !record.ServerAdded {
		t.Fatalf("added record = %+v, want the form's title/count, protected", record)
	}
}
