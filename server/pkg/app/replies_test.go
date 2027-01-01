package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
)

type countingDatFetcher struct {
	results    map[string]*dat.Result
	cached     map[string]*dat.Result
	errs       map[string]error
	fetchCount atomic.Int64
}

func (c *countingDatFetcher) Fetch(_ context.Context, threadURL string) (*dat.Result, error) {
	c.fetchCount.Add(1)
	if err, ok := c.errs[threadURL]; ok {
		return nil, err
	}
	if res, ok := c.results[threadURL]; ok {
		return res, nil
	}
	return nil, errors.New("unexpected fetch: " + threadURL)
}

func (c *countingDatFetcher) FetchCached(_ context.Context, threadURL string) (*dat.Result, bool, error) {
	if res, ok := c.cached[threadURL]; ok {
		return res, true, nil
	}
	return nil, false, nil
}

func TestReplyPostNumberConfirmationAndFallback(t *testing.T) {
	const threadURL = "https://egg.5ch.io/test/read.cgi/livejupiter/1740123456/"
	const newURL = "https://egg.5ch.io/test/read.cgi/livejupiter/1740999999/"
	const boardURL = "https://egg.5ch.io/livejupiter/"

	seed := func(t *testing.T, srv *Server) {
		t.Helper()
		if _, err := srv.store.AddThread(context.Background(), "user", threadURL, "スレ1", "★", 5); err != nil {
			t.Fatalf("AddThread: %v", err)
		}
	}

	t.Run("direct reply resolves post_number", func(t *testing.T) {
		poster := &stubPoster{postResult: &post.Result{
			Kind:       post.KindSuccess,
			ThreadURL:  threadURL,
			Message:    "ok",
			PostedBody: "ワイのテスト\n2行目",
		}}
		srv, st := newPostingServer(t, poster)
		seed(t, srv)
		cached := &dat.Result{
			Thread: &dat.Thread{Title: "スレ1", Posts: []dat.Post{
				{Number: 1, Body: "1"},
				{Number: 2, Body: "2"},
			}},
			Source: dat.SourceDat,
		}
		fresh := &dat.Result{
			Thread: &dat.Thread{Title: "スレ1", Posts: []dat.Post{
				{Number: 1, Body: "1"},
				{Number: 2, Body: "2"},
				{Number: 3, Body: " ワイのテスト <br> 2行目 <br><hr><font>note</font>"},
			}},
			Source: dat.SourceDat,
		}
		cf := &countingDatFetcher{
			results: map[string]*dat.Result{threadURL: fresh},
			cached:  map[string]*dat.Result{threadURL: cached},
		}
		srv.dat = cf

		rec := httptest.NewRecorder()
		srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
			"url": {threadURL}, "message": {"ワイのテスト\n2行目"},
		}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if got := cf.fetchCount.Load(); got != 1 {
			t.Fatalf("fetchCount = %d, want 1", got)
		}
		entries, err := st.ListPostHistory(context.Background(), "user", 10, 0)
		if err != nil || len(entries) != 1 || entries[0].PostNumber != 3 {
			t.Fatalf("post history = %+v, err = %v; want PostNumber=3", entries, err)
		}
		// 投稿直後に返信が検出され、303 先を開く前でも thread_replies が更新されること。
		if err := st.RecordPostWithMeta(context.Background(), "user", threadURL, "スレ1", "1", "1.2.3.4", 1); err != nil {
			t.Fatal(err)
		}
		fresh2 := &dat.Result{
			Thread: &dat.Thread{Title: "スレ1", Posts: []dat.Post{
				{Number: 1, Body: "1"},
				{Number: 2, Body: "&gt;&gt;1 返信"},
				{Number: 3, Body: " ワイのテスト <br> 2行目 "},
				{Number: 4, Body: "追加テスト"},
			}},
			Source: dat.SourceDat,
		}
		cf.results[threadURL] = fresh2
		cf.cached[threadURL] = fresh
		poster.postResult.PostedBody = "追加テスト"
		rec2 := httptest.NewRecorder()
		srv.handlePost(rec2, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
			"url": {threadURL}, "message": {"追加テスト"},
		}))
		if rec2.Code != http.StatusSeeOther {
			t.Fatalf("second post status = %d, want 303", rec2.Code)
		}
		tr, _, _ := st.GetThread(context.Background(), "user", threadURL)
		if !reflect.DeepEqual(tr.ReplyNumbers, []int{2}) {
			t.Fatalf("after post refresh ReplyNumbers = %v, want [2]", tr.ReplyNumbers)
		}
	})

	t.Run("confirm reply resolves post_number", func(t *testing.T) {
		poster := &stubPoster{confirmResult: &post.Result{
			Kind:       post.KindSuccess,
			ThreadURL:  threadURL,
			Message:    "ok",
			PostedBody: "確認経由レス",
		}}
		srv, st := newPostingServer(t, poster)
		seed(t, srv)
		cached := &dat.Result{Thread: &dat.Thread{Title: "スレ1", Posts: []dat.Post{{Number: 1, Body: "1"}}}, Source: dat.SourceDat}
		fresh := &dat.Result{Thread: &dat.Thread{Title: "スレ1", Posts: []dat.Post{{Number: 1, Body: "1"}, {Number: 2, Body: "確認経由レス"}}}, Source: dat.SourceDat}
		srv.dat = &countingDatFetcher{
			results: map[string]*dat.Result{threadURL: fresh},
			cached:  map[string]*dat.Result{threadURL: cached},
		}

		rec := httptest.NewRecorder()
		srv.handlePostConfirm(rec, authedRequest(t, srv, http.MethodPost, "/threads/post/confirm", url.Values{"token": {"tok"}}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		entries, err := st.ListPostHistory(context.Background(), "user", 10, 0)
		if err != nil || len(entries) != 1 || entries[0].PostNumber != 2 {
			t.Fatalf("confirm post history = %+v, err = %v; want PostNumber=2", entries, err)
		}
	})

	t.Run("refresh failure still records post_history with post_number 0", func(t *testing.T) {
		poster := &stubPoster{postResult: &post.Result{
			Kind:       post.KindSuccess,
			ThreadURL:  threadURL,
			Message:    "ok",
			PostedBody: "再取得失敗レス",
		}}
		srv, st := newPostingServer(t, poster)
		seed(t, srv)
		srv.dat = &countingDatFetcher{errs: map[string]error{threadURL: errors.New("network down")}}

		rec := httptest.NewRecorder()
		srv.handlePost(rec, authedRequest(t, srv, http.MethodPost, "/threads/post", url.Values{
			"url": {threadURL}, "message": {"再取得失敗レス"},
		}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		entries, err := st.ListPostHistory(context.Background(), "user", 10, 0)
		if err != nil || len(entries) != 1 || entries[0].PostNumber != 0 || entries[0].Excerpt != "再取得失敗レス" {
			t.Fatalf("fallback post history = %+v, err = %v; want PostNumber=0", entries, err)
		}
	})

	t.Run("new thread records post_number 1 without fetch", func(t *testing.T) {
		poster := &stubPoster{createResult: &post.Result{
			Kind:       post.KindSuccess,
			ThreadURL:  newURL,
			Subject:    "新スレ",
			Message:    "ok",
			PostedBody: ">>1本文",
		}}
		srv, st := newPostingServer(t, poster)
		cf := &countingDatFetcher{}
		srv.dat = cf

		rec := httptest.NewRecorder()
		srv.handleNewThread(rec, authedRequest(t, srv, http.MethodPost, "/threads/new", url.Values{
			"board": {boardURL}, "subject": {"新スレ"}, "message": {">>1本文"},
		}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if got := cf.fetchCount.Load(); got != 0 {
			t.Fatalf("new thread fetchCount = %d, want 0", got)
		}
		entries, err := st.ListPostHistory(context.Background(), "user", 10, 0)
		if err != nil || len(entries) != 1 || entries[0].PostNumber != 1 {
			t.Fatalf("new thread post history = %+v, err = %v; want PostNumber=1", entries, err)
		}
	})
}

func TestReplyDetectionRulesAndNGExclusion(t *testing.T) {
	const threadURL = "https://egg.5ch.io/test/read.cgi/livejupiter/1740123456/"
	posts := []dat.Post{
		{Number: 1, Name: "名無し", Date: "2026/12/31 ID:AA", Body: "スレ1"},
		{Number: 2, Name: "ワイ", Date: "2026/12/31 ID:ME", Body: "ワイのレスや"},
		{Number: 3, Name: "他人A", Date: "2026/12/31 ID:OA", Body: "&gt;&gt;1 そうやな<br>&gt;&gt;2 ええやん"}, // 2番目のアンカー
		{Number: 4, Name: "他人B", Date: "2026/12/31 ID:OB", Body: "&gt;&gt;1-3 範囲テスト"},               // 範囲指定
		{Number: 5, Name: "ワイ", Date: "2026/12/31 ID:ME", Body: "&gt;&gt;2 自己追記"},                 // 自己アンカー除外
		{Number: 6, Name: "荒らし", Date: "2026/12/31 ID:NG", Body: "&gt;&gt;2 NG対象"},                // NG除外
		{Number: 7, Name: "広範囲", Date: "2026/12/31 ID:WIDE", Body: "&gt;&gt;1-1000 全レス指定"},        // 過大範囲除外
		{Number: 8, Name: "未来", Date: "2026/12/31 ID:FUT", Body: "&gt;&gt;999 未来アンカー"},            // 未来番号除外
	}
	hidden := map[int]bool{6: true}
	ownSet, replySet, replyNums := computeThreadReplies(threadURL, posts, []int{2, 5}, hidden)
	if !ownSet[2] || !ownSet[5] {
		t.Fatalf("ownSet = %v, want {2, 5}", ownSet)
	}
	if !reflect.DeepEqual(replyNums, []int{3, 4}) {
		t.Fatalf("replyNums = %v, want [3, 4]", replyNums)
	}
	if !replySet[3] || !replySet[4] || replySet[5] || replySet[6] || replySet[7] || replySet[8] {
		t.Fatalf("unexpected replySet: %v", replySet)
	}
	// ツリー表示の親判定（FirstAnchor）は 3 番が 1 番のまま維持される。
	if got := dat.FirstAnchor(posts[2].Body); got != 1 {
		t.Fatalf("FirstAnchor(post 3) = %d, want 1", got)
	}
}

func TestRepliesLifecycleZeroExtraFetchAndMarkers(t *testing.T) {
	ctx := context.Background()
	const threadURL = "https://egg.5ch.io/test/read.cgi/livejupiter/1740123456/"

	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

	// 初期状態: 既読 2、総数 6。自分のレスは 2 番（+過去履歴 0 番は対象外）。
	syncSeed := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: threadURL, Title: "返信テストスレ", Read: 2, Now: 2, Count: 6},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "user", syncSeed, 99); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordPostWithMeta(ctx, "user", threadURL, "返信テストスレ", "過去履歴", "1.2.3.4", 0); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordPostWithMeta(ctx, "user", threadURL, "返信テストスレ", "ワイのレス", "1.2.3.4", 2); err != nil {
		t.Fatal(err)
	}
	if err := st.AddNGRule(ctx, "user", store.NGRuleKindID, "NGUSER"); err != nil {
		t.Fatal(err)
	}

	res := &dat.Result{
		Thread: &dat.Thread{
			Title: "返信テストスレ",
			Posts: []dat.Post{
				{Number: 1, Name: "名無し", Date: "2026/12/31 ID:AA", Body: "スレ1"},
				{Number: 2, Name: "名無し", Date: "2026/12/31 ID:ME", Body: "ワイのレス"},
				{Number: 3, Name: "名無し", Date: "2026/12/31 ID:BB", Body: "&gt;&gt;2 最初の返信"},
				{Number: 4, Name: "名無し", Date: "2026/12/31 ID:NGUSER", Body: "&gt;&gt;2 NGの返信"},
				{Number: 5, Name: "名無し", Date: "2026/12/31 ID:CC", Body: "&gt;&gt;1 &gt;&gt;2 2個目のアンカー返信"},
				{Number: 6, Name: "名無し", Date: "2026/12/31 ID:DD", Body: "関係ないレス"},
			},
		},
		Source: dat.SourceDat,
	}
	cf := &countingDatFetcher{
		results: map[string]*dat.Result{threadURL: res},
		cached:  map[string]*dat.Result{threadURL: res},
	}
	srv.dat = cf

	// 1. 単一新着チェックで返信 [3, 5] が検出され、Fetch はちょうど 1 回のみ。
	rec := httptest.NewRecorder()
	srv.handleSingleFreshCheck(rec, authedRequest(t, srv, http.MethodPost, "/threads/check-fresh-one", url.Values{"url": {threadURL}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("single fresh check status = %d, want 303", rec.Code)
	}
	if got := cf.fetchCount.Load(); got != 1 {
		t.Fatalf("fetchCount after single fresh check = %d, want 1", got)
	}

	// 2. スレ一覧・未読一覧・/replies の表示では Fetch が増えない（0 回）。
	for _, tc := range []struct {
		name string
		path string
	}{
		{"list", "/"},
		{"unread", "/?unread=1"},
	} {
		_, _, listBody := doGet(t, srv, tc.path, srv.handleAdminPage)
		for _, want := range []string{
			`<span class="reply-badge">返信 2</span>`,
			`data-replies="3,5"`,
			`<a class="replies-nav-button btn-m" href="/replies">返信あったスレやで（未読 1 スレ）</a>`,
			`.hero a.replies-nav-button[href="/replies"]`,
		} {
			if !strings.Contains(listBody, want) {
				t.Errorf("%s page missing %q", tc.name, want)
			}
		}
		if strings.Contains(listBody, `<nav class="links"><a href="/replies">`) {
			t.Errorf("%s page should not keep /replies link in top nav.links", tc.name)
		}
		heroStart := strings.Index(listBody, `<section class="hero">`)
		heroEnd := strings.Index(listBody[heroStart:], `</section>`)
		if heroStart < 0 || heroEnd < 0 || !strings.Contains(listBody[heroStart:heroStart+heroEnd], `class="replies-nav-button btn-m" href="/replies"`) {
			t.Errorf("%s page should render replies-nav-button inside hero section", tc.name)
		}
	}
	_, _, repliesBody := doGet(t, srv, "/replies", srv.handleRepliesPage)
	for _, want := range []string{
		`<h1>返信あったスレやで</h1>`,
		`返信テストスレ`,
		`<span class="reply-badge">返信 2</span>`,
		`#res3">&gt;&gt;3</a>`,
		`#res5">&gt;&gt;5</a>`,
	} {
		if !strings.Contains(repliesBody, want) {
			t.Errorf("/replies missing %q", want)
		}
	}
	_, _, histBody := doGet(t, srv, "/history", srv.handleHistoryPage)
	if !strings.Contains(histBody, `<a href="/replies">返信あったスレやん</a>`) {
		t.Errorf("/history missing /replies switch link")
	}
	if got := cf.fetchCount.Load(); got != 1 {
		t.Fatalf("fetchCount after list & /replies = %d, want 1 (zero extra fetch)", got)
	}

	// 3. 抽出表示では既読が進まないためバッジは消えない。
	getThreadView(t, srv, "/thread?url="+url.QueryEscape(threadURL)+"&filter=id&fv=CC")
	tr, _, _ := st.GetThread(ctx, "user", threadURL)
	if tr.UnreadReplies() != 2 {
		t.Fatalf("filtered view should not clear unread replies: got %d, want 2", tr.UnreadReplies())
	}

	// 4. ツリー表示を開くと文脈コピー含め ワイのレス / 返信やで が出る（未表示のためバッジは 2 のまま）。
	treeBody := getThreadView(t, srv, "/thread?url="+url.QueryEscape(threadURL)+"&view=tree")
	if !strings.Contains(treeBody, `<span class="mine-chip">ワイのレス</span>`) {
		t.Errorf("tree view missing ワイのレス chip")
	}
	if !strings.Contains(treeBody, `<span class="reply-chip">返信やで</span>`) {
		t.Errorf("tree view missing 返信やで chip")
	}
	if strings.Contains(treeBody, `NGの返信`) && strings.Contains(treeBody, `id="res4" data-depth="1"`) {
		// NG レス #res4 には reply-to-me クラスが付いていないことを確認。
		idx := strings.Index(treeBody, `id="res4"`)
		if idx > 0 {
			snippet := treeBody[max(0, idx-120):idx]
			if strings.Contains(snippet, "reply-to-me") {
				t.Errorf("abooned post #4 must not have reply-to-me class: %s", snippet)
			}
		}
	}

	// 5. POST /threads/viewed で seen=3 に進むと未読返信は 1 件（5番のみ）。
	vrec := httptest.NewRecorder()
	srv.handleThreadViewed(vrec, authedRequest(t, srv, http.MethodPost, "/threads/viewed", url.Values{
		"url": {threadURL}, "seen": {"3"},
	}))
	if vrec.Code != http.StatusNoContent {
		t.Fatalf("viewed(3) = %d, want 204", vrec.Code)
	}
	_, _, adminBody := doGet(t, srv, "/", srv.handleAdminPage)
	if !strings.Contains(adminBody, `<span class="reply-badge">返信 1</span>`) {
		t.Errorf("after seen=3 admin badge should be 返信 1")
	}

	// 6. 通常表示を開くと Read=6 になってバッジと既定 /replies から消えるが、
	//    /replies?all=1 とスレ内目印は残る。
	normalBody := getThreadView(t, srv, "/thread?url="+url.QueryEscape(threadURL)+"&view=normal")
	if !strings.Contains(normalBody, `<span class="mine-chip">ワイのレス</span>`) ||
		!strings.Contains(normalBody, `<span class="reply-chip">返信やで</span>`) {
		t.Errorf("normal view missing chips")
	}
	_, _, adminBody = doGet(t, srv, "/", srv.handleAdminPage)
	if strings.Contains(adminBody, `class="reply-badge"`) {
		t.Errorf("after normal view badge should be cleared")
	}
	if !strings.Contains(adminBody, `<a class="replies-nav-button btn-m" href="/replies">返信あったスレやで</a>`) {
		t.Errorf("after all replies read nav button should omit unread count")
	}
	_, _, repliesEmpty := doGet(t, srv, "/replies", srv.handleRepliesPage)
	if !strings.Contains(repliesEmpty, "未読の返信があるスレはあらへんわ") {
		t.Errorf("default /replies should be empty after read")
	}
	_, _, repliesAll := doGet(t, srv, "/replies?all=1", srv.handleRepliesPage)
	if !strings.Contains(repliesAll, "既読の返信 2 件") || !strings.Contains(repliesAll, `#res3">&gt;&gt;3</a>`) {
		t.Errorf("/replies?all=1 should keep read replies: %s", repliesAll)
	}
	// 既読後もスレ内目印が維持されること。
	normalAfter := getThreadView(t, srv, "/thread?url="+url.QueryEscape(threadURL))
	if !strings.Contains(normalAfter, `<span class="mine-chip">ワイのレス</span>`) ||
		!strings.Contains(normalAfter, `<span class="reply-chip">返信やで</span>`) {
		t.Errorf("in-thread chips should persist after read")
	}
	// CheckFreshOnOpen=OFF かつキャッシュ済みのため、全閲覧を通じて Fetch 回数は増えていない。
	if got := cf.fetchCount.Load(); got != 1 {
		t.Fatalf("final fetchCount = %d, want 1", got)
	}
}

func TestRepliesClearedBySyncReadProgress(t *testing.T) {
	ctx := context.Background()
	const threadURL = "https://egg.5ch.io/test/read.cgi/livejupiter/1740123456/"

	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

	if _, err := st.AddThread(ctx, "user", threadURL, "同期テスト", "★", 10); err != nil {
		t.Fatal(err)
	}
	if err := st.SetThreadReplies(ctx, "user", threadURL, []int{8}); err != nil {
		t.Fatal(err)
	}
	_, _, body := doGet(t, srv, "/", srv.handleAdminPage)
	if !strings.Contains(body, `<span class="reply-badge">返信 1</span>`) {
		t.Fatalf("expected 返信 1 before sync")
	}

	// ChMate /api/sync で Read=8 が届くと、スレを開き直さずにバッジが消え XML に余分な属性が混ざらない。
	xmlBody := `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="0" client_id="0" sync_rl="post" client_name="2chMate" client_version="0.8" os="Android">
  <entities>
    <th id="1" url="` + threadURL + `" title="同期テスト" read="8" now="8" count="10"/>
  </entities>
  <thread_group category="favorite" struct="default">
    <dir name="★" id_list="1"/>
  </thread_group>
</sync2ch_request>`
	req := httptest.NewRequest(http.MethodPost, "/api/sync", strings.NewReader(xmlBody))
	req.SetBasicAuth("user", "pass")
	rec := httptest.NewRecorder()
	srv.handleSync(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/sync status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "reply") {
		t.Fatalf("/api/sync XML must not contain reply fields: %s", rec.Body.String())
	}
	_, _, body = doGet(t, srv, "/", srv.handleAdminPage)
	if strings.Contains(body, `class="reply-badge"`) {
		t.Fatalf("expected badge cleared after /api/sync Read=8")
	}
}
