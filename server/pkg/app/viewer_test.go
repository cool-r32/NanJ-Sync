package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/syncxml"
)

type stubDatFetcher struct {
	result *dat.Result
	err    error
	// cached は FetchCached が返すやつや; nil なら未ヒットや。
	// fetchCalls / cachedCalls は呼ばれた回数を数えるための
	// カウンタで、渡されとらんかったら数えへんで。
	cached      *dat.Result
	fetchCalls  *int
	cachedCalls *int
}

func (s stubDatFetcher) Fetch(_ context.Context, _ string) (*dat.Result, error) {
	if s.fetchCalls != nil {
		*s.fetchCalls++
	}
	return s.result, s.err
}

func (s stubDatFetcher) FetchCached(_ context.Context, _ string) (*dat.Result, bool, error) {
	if s.cachedCalls != nil {
		*s.cachedCalls++
	}
	if s.cached == nil {
		return nil, false, nil
	}
	return s.cached, true, nil
}

const viewerThreadURL = "https://example.com/test/read.cgi/board/100/"

func seedViewerThread(t *testing.T, srv *Server) {
	t.Helper()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: viewerThreadURL, Title: "viewer thread", Read: 2, Now: 2, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
}

func sampleDatResult() *dat.Result {
	posts := make([]dat.Post, 0, 5)
	for i := 1; i <= 5; i++ {
		posts = append(posts, dat.Post{
			Number: i,
			Name:   "名無しさん",
			Mail:   "sage",
			Date:   "2026/12/03(木) 20:15:30 ID:xxxxxxxx",
			Body:   "body text",
		})
	}
	posts[4].Body = `<script>alert(1)</script> latest`
	return &dat.Result{
		Thread: &dat.Thread{Title: "viewer thread", Posts: posts},
		Source: dat.SourceDat,
	}
}

func TestHandleThreadViewRendersAndWritesBack(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "body text") {
		t.Fatal("view should contain the post bodies")
	}
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Fatal("view must not contain unescaped script from a post body")
	}
	// seed は既読2 / レス5件や：ページはレス3へジャンプするで（書き戻し前の
	// 読み位置から決まるんや）。
	if !strings.Contains(body, "getElementById('res3')") {
		t.Fatal("view should jump to the first unread post (res3)")
	}

	// スレを開いたら末尾まで既読になるで（v1 の挙動や）。
	record, found, err := srv.store.GetThread(context.Background(), "user", viewerThreadURL)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.Read != 5 || record.Now != 5 || record.Count != 5 {
		t.Fatalf("after view: read/now/count = %d/%d/%d, want 5/5/5", record.Read, record.Now, record.Count)
	}
}

// スレページにヘッダーナビゲーションはあらへん：常時表示の
// フローティングバーが一覧 / 隣接 / モード / 書き込みリンクを担うから、
// ページの上部はタイトルだけや。タイトルは「5chで開く」リンクで
// （ヘッダーのリンクが持っとったのと同じ href、target、rel や）。タイトル
// テキストと同じくエスケープされとるし、id="top" を持つで —
// フローティングバーの「↑ 先頭や」のターゲットや。ページに1つだけや
// — 両方の表示モードで一緒やで。
func TestHandleThreadViewTitleIsTheFiveChLink(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	wantHeading := `<h1 id="top"><a href="` + viewerThreadURL + `" target="_blank" rel="noopener">viewer thread</a></h1>`
	for _, path := range []string{
		"/thread?url=" + viewerThreadURL,
		"/thread?url=" + viewerThreadURL + "&view=tree",
	} {
		body := getThreadView(t, srv, path)
		if !strings.Contains(body, wantHeading) {
			t.Fatalf("%s: title heading should be the 5ch link %q", path, wantHeading)
		}
		if got := strings.Count(body, `id="top"`); got != 1 {
			t.Fatalf("%s: id=\"top\" occurrences = %d, want 1 (the title heading)", path, got)
		}
		// ヘッダーも、ヘッダーのリンクグループも、メタ行も、
		// ページ内隣接ナビも、ページのどこにもあらへんのや。
		// 共通ヘッダは <main> の外に 1 つだけ出し、旧スレ内ナビの
		// <header> やメタ行・隣接ナビは <main> の中にも外にもあらへんのや。
		mainIdx := strings.Index(body, `<main class="shell`)
		if mainIdx < 0 {
			t.Fatalf("%s: missing <main class=\"shell", path)
		}
		if !strings.Contains(body[:mainIdx], `<header class="app-header">`) {
			t.Fatalf("%s: common app-header should appear before <main>", path)
		}
		if strings.Contains(body[mainIdx:], "<header") {
			t.Fatalf("%s: <main> should not contain old inline <header>", path)
		}
		for _, gone := range []string{"5chで開く", "← お気に入り一覧", "未読スレ", `class="meta"`} {
			if strings.Contains(body, gone) {
				t.Fatalf("%s: page should not contain %q (header navigation is removed)", path, gone)
			}
		}
		// フローティングバーと、その先頭/末尾ジャンプは無事やで。
		bar := floatbarSection(t, body)
		for _, keep := range []string{`<a href="#top">↑ 先頭や</a>`, `<a href="#bottom">↓ 末尾や</a>`} {
			if !strings.Contains(bar, keep) {
				t.Fatalf("%s: floating bar should keep %s", path, keep)
			}
		}
		if got := strings.Count(body, `id="bottom"`); got != 1 {
			t.Fatalf("%s: id=\"bottom\" occurrences = %d, want 1", path, got)
		}
	}
}

// タイトルはタイトルテキストや。マークアップやないで：リンクとしてでも
// エスケープされて描かれるんや。素の見出しがそうやったのと全く一緒や。
func TestHandleThreadViewTitleLinkEscapesTitle(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	result := sampleDatResult()
	result.Thread.Title = `viewer <thread> & "quotes"`
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: result}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	if strings.Contains(body, "<thread>") {
		t.Fatalf("title must not render as markup: %s", body)
	}
	if !strings.Contains(body, "viewer &lt;thread&gt; &amp; &#34;quotes&#34;") {
		t.Fatalf("title link should carry the escaped title text: %s", body)
	}
}

func TestHandleThreadViewRendersBBSEscapedBodies(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	result := sampleDatResult()
	// 本物の DAT 本文は BBS 側で HTML エスケープされて届くで：投稿者の
	// ">>2" は "&gt;&gt;2" として保存されて、投稿者が打った "<script>" は
	// "&lt;script&gt;" として保存されるんや。
	result.Thread.Posts[0].Body = "&gt;&gt;2 それな"
	result.Thread.Posts[1].Body = "&lt;script&gt;alert(1)&lt;/script&gt;"

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: result}
	seedViewerThread(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<a href="#res2">&gt;&gt;2</a>`) {
		t.Fatalf("stored anchor should render as a jump link displaying >>2: %s", body)
	}
	if strings.Contains(body, "&amp;gt;") || strings.Contains(body, "&amp;lt;") {
		t.Fatalf("post bodies were double-escaped: %s", body)
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("stored script text should display as text: %s", body)
	}
	if strings.Contains(body, "<script>alert(1)") {
		t.Fatal("stored script text must not become a live tag")
	}
}

func TestHandleThreadViewRendersDecoratedNames(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	result := sampleDatResult()
	// 本番の形や：名前フィールドに BBS 生成の装飾マークアップが入っとる
	// （緑のログインレベル span、太字ラッピング、ワッチョイや）。
	result.Thread.Posts[0].Name = `今、天王星のwiki見てきたら軌道傾斜角(i) が0.774°だった</b> <span style="color:green;">警備員[Lv.0][新芽]</span><b> </b>(ﾜｯﾁｮｲ 97a8-IhGB)<b>`
	// 敵対的な名前は不活性のままやなあかんのや。名前がホワイトリスト済み
	// マークアップを描くようになった今でも一緒やで。
	result.Thread.Posts[1].Name = `<script>alert(1)</script><img src=x onerror=alert(1)>`

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: result}
	seedViewerThread(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<span style="color:green">警備員[Lv.0][新芽]</span>`) {
		t.Fatalf("decorated name should render its whitelisted markup: %s", body)
	}
	if strings.Contains(body, "&lt;span") || strings.Contains(body, "&lt;b&gt;") {
		t.Fatalf("name field tags leaked as literal text: %s", body)
	}
	if strings.Contains(body, "<script>alert(1)") || strings.Contains(body, "<img") {
		t.Fatalf("hostile name markup must stay inert: %s", body)
	}
	// 素の名前（他のレス）は前と全く同じく描かれるんや。
	if !strings.Contains(body, `<span class="name">名無しさん</span>`) {
		t.Fatalf("plain name should render unchanged: %s", body)
	}
}

func TestHandleThreadViewRejectsNonFavorite(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	// 未登録スレへの直打ち（sig なし・Sec-Fetch-Site: none）、対象外ホスト、
	// cross-site はすべて 404 で拒否するで。
	for _, tc := range []struct {
		target       string
		secFetchSite string
	}{
		{"https://example.com/not-a-thread", "same-origin"},
		{"https://example.com/test/read.cgi/board/999/", "same-origin"},
		{"https://egg.5ch.io/test/read.cgi/software/1740000001/", "none"},
		{"https://egg.5ch.io/test/read.cgi/software/1740000001/", "same-origin"},
		{"https://egg.5ch.io/test/read.cgi/software/1740000001/", "cross-site"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/thread?url="+tc.target, nil)
		attachDefaultSession(t, srv, req)
		req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
		rec := httptest.NewRecorder()
		srv.handleThreadView(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("url=%q site=%q: status = %d, want 404", tc.target, tc.secFetchSite, rec.Code)
		}
	}
}

func TestHandleThreadViewRequiresAuth(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 without auth", rec.Code)
	}
}

func TestHandleSettingsTogglesDeletionSync(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

	form := strings.NewReader("deletion_sync_enabled=1")
	req := httptest.NewRequest(http.MethodPost, "/settings", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	attachDefaultSession(t, srv, req)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}

	enabled, err := st.DeletionSyncEnabled(context.Background(), "user")
	if err != nil {
		t.Fatalf("DeletionSyncEnabled: %v", err)
	}
	if !enabled {
		t.Fatal("deletion sync should be ON after the settings post")
	}
}
