package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

// NG のスレ画面表示テストや (WishList 22): あぼーん表示
// 「あぼーんやで」と件数バナー、連鎖の ON/OFF。
func ngViewerResult() *dat.Result {
	date := "2026/12/03(木) 20:15:30 ID:abcdefgh"
	return &dat.Result{
		Thread: &dat.Thread{Title: "viewer thread", Posts: []dat.Post{
			{Number: 1, Name: "名無しさん", Mail: "sage", Date: date, Body: "スレ立てです"},
			{Number: 2, Name: "名無しさん", Mail: "sage", Date: date, Body: ">>1 荒らしが来た"},
			{Number: 3, Name: "名無しさん", Mail: "sage", Date: date, Body: ">>2 ほんまそれ"},
			{Number: 4, Name: "名無しさん", Mail: "sage", Date: date, Body: ">>3 さらに"},
			{Number: 5, Name: "名無しさん", Mail: "sage", Date: date, Body: "普通のレス"},
		}},
		Source: dat.SourceDat,
	}
}

func ngViewerServer(t *testing.T, chain bool) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: ngViewerResult()}
	seedViewerThread(t, srv)
	ctx := context.Background()
	if err := srv.store.AddNGRule(ctx, "user", store.NGRuleKindWord, "荒らし"); err != nil {
		t.Fatalf("AddNGRule: %v", err)
	}
	if err := srv.store.SetNGChainAboon(ctx, "user", chain); err != nil {
		t.Fatalf("SetNGChainAboon: %v", err)
	}
	return srv
}

func getNGThreadView(t *testing.T, srv *Server, query string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL+query, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestHandleThreadViewNGAboon(t *testing.T) {
	// 連鎖 OFF: 当たったレスだけあぼーんして、子は残る。
	srv := ngViewerServer(t, false)
	body := getNGThreadView(t, srv, "")

	if !strings.Contains(body, "あぼーんやで") {
		t.Fatal("view should show the aboon placeholder")
	}
	// 内容はタップ表示のため hidden の div に残る — ページには
	// 1回だけ (見える本文としては) 出て、トグルボタンも1つや。
	if !strings.Contains(body, `class="aboon-content" hidden`) {
		t.Fatal("abooned post content should be inside a hidden div")
	}
	if !strings.Contains(body, `class="aboon-toggle"`) {
		t.Fatal("view should have the aboon toggle button")
	}
	if strings.Count(body, "荒らしが来た") != 1 {
		t.Fatalf("hidden post body should appear exactly once (inside the hidden div), got %d", strings.Count(body, "荒らしが来た"))
	}
	if !strings.Contains(body, "1件あぼーんしたで") {
		t.Fatal("view should show the aboon count banner")
	}
	if !strings.Contains(body, "ほんまそれ") || !strings.Contains(body, "さらに") {
		t.Fatal("chain OFF: replies to a hidden post must stay visible")
	}
	// あぼーんしたレスの番号は残る (id="res2" があって、記事は aboon クラス)。
	if !strings.Contains(body, `id="res2"`) {
		t.Fatal("abooned post should keep its res anchor")
	}
}

func TestHandleThreadViewNGChain(t *testing.T) {
	// 連鎖 ON: 子も孫もあぼーんする。
	srv := ngViewerServer(t, true)
	body := getNGThreadView(t, srv, "")

	if !strings.Contains(body, "3件あぼーんしたで") {
		t.Fatal("chain ON: banner should count 3 abooned posts")
	}
	// 子も孫もあぼーんされる — トグルボタンが3つあるはずや。
	// 内容は hidden の div の中に1回ずつ残る。
	if strings.Count(body, `class="aboon-toggle"`) != 3 {
		t.Fatalf("chain ON: aboon toggles = %d, want 3", strings.Count(body, `class="aboon-toggle"`))
	}
	if strings.Count(body, "ほんまそれ") != 1 || strings.Count(body, "さらに") != 1 {
		t.Fatal("chain ON: replies must be inside hidden divs, once each")
	}
	if !strings.Contains(body, "スレ立てです") || !strings.Contains(body, "普通のレス") {
		t.Fatal("unrelated posts must stay visible")
	}

	// ツリー表示でも同じや (連鎖はツリーの親子関係で決まる)。
	treeBody := getNGThreadView(t, srv, "&view=tree")
	if !strings.Contains(treeBody, "3件あぼーんしたで") {
		t.Fatal("tree view with chain ON: banner should count 3 abooned posts")
	}
	if strings.Count(treeBody, `class="aboon-toggle"`) != 3 {
		t.Fatalf("tree view with chain ON: aboon toggles = %d, want 3", strings.Count(treeBody, `class="aboon-toggle"`))
	}
}

func TestHandleThreadViewNGTreeContextCopy(t *testing.T) {
	// ツリー表示を最初に開く (通常表示は既読を末尾まで進めてしまうので、
	// 文脈コピーの確認はツリーを先に開く必要がある)。seed は既読2:
	// レス3は >>2 (既読の隠れたレス) への返信で、その文脈コピーが出る。
	// ツリー表示は既読を進めへんから、連鎖の切り替え前後を同じ
	// サーバーで見られるで。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: ngViewerResult()}
	seedViewerThread(t, srv)
	ctx := context.Background()
	if err := srv.store.AddNGRule(ctx, "user", store.NGRuleKindWord, "荒らし"); err != nil {
		t.Fatalf("AddNGRule: %v", err)
	}

	// 連鎖 OFF: レス2とその文脈コピーが隠れるが、バナーは文脈コピーを二重計上せず 1件。
	if err := srv.store.SetNGChainAboon(ctx, "user", false); err != nil {
		t.Fatalf("SetNGChainAboon: %v", err)
	}
	body := getNGThreadView(t, srv, "&view=tree")
	if !strings.Contains(body, "1件あぼーんしたで") {
		t.Fatal("tree chain OFF: banner should count 1 unique post (not double-counting context copy)")
	}
	if strings.Count(body, `class="aboon-toggle"`) != 2 {
		t.Fatalf("tree chain OFF: aboon toggles = %d, want 2", strings.Count(body, `class="aboon-toggle"`))
	}
	if !strings.Contains(body, "ほんまそれ") {
		t.Fatal("tree chain OFF: reply to a hidden post must stay visible")
	}

	// 連鎖 ON: レス2・レス3・レス4があぼーん (3件、文脈コピー込みでトグルは4つ)。
	if err := srv.store.SetNGChainAboon(ctx, "user", true); err != nil {
		t.Fatalf("SetNGChainAboon: %v", err)
	}
	body = getNGThreadView(t, srv, "&view=tree")
	if !strings.Contains(body, "3件あぼーんしたで") {
		t.Fatal("tree chain ON: banner should count 3 unique posts (not double-counting context copy)")
	}
	if strings.Count(body, `class="aboon-toggle"`) != 4 {
		t.Fatalf("tree chain ON: aboon toggles = %d, want 4", strings.Count(body, `class="aboon-toggle"`))
	}
}

func TestHandleThreadViewNGWithFilter(t *testing.T) {
	// 抽出と NG の組み合わせ：抽出で絞ったあとに NG を適用するで。
	// 名前「名無しさん」で抽出すると全5レスが対象で、レス2だけあぼーん。
	srv := ngViewerServer(t, false)
	body := getNGThreadView(t, srv, "&filter=name&fv="+neturl.QueryEscape("名無しさん"))
	if !strings.Contains(body, "のレスだけ出してるで") {
		t.Fatal("filter banner should be present")
	}
	if !strings.Contains(body, "1件あぼーんしたで") {
		t.Fatal("filter + NG: banner should count 1 abooned post")
	}
	if strings.Count(body, `class="aboon-toggle"`) != 1 {
		t.Fatalf("filter + NG: aboon toggles = %d, want 1", strings.Count(body, `class="aboon-toggle"`))
	}
	if !strings.Contains(body, "スレ立てです") || !strings.Contains(body, "普通のレス") {
		t.Fatal("filter + NG: non-hidden filtered posts must stay visible")
	}
}

func TestHandleThreadViewNGNone(t *testing.T) {
	// ルールが無ければあぼーんは出えへん (ネガティブコントロール)。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: ngViewerResult()}
	seedViewerThread(t, srv)

	body := getNGThreadView(t, srv, "")
	// トグルスクリプト自体は常に描かれる (JS の中に「あぼーんやで」が
	// 出る) から、表示としてはトグルボタンとバナーが無いことを見るで。
	if strings.Contains(body, `class="aboon-toggle"`) || strings.Contains(body, "あぼーんしたで") {
		t.Fatal("no rules: view must not contain any aboon display")
	}
	if !strings.Contains(body, "荒らしが来た") {
		t.Fatal("no rules: the post body must be visible")
	}
}

func TestHandleNGAddDelete(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	// GET は 405 や。
	req := httptest.NewRequest(http.MethodGet, "/settings/ng/add", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleNGAdd(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET add: status = %d, want 405", rec.Code)
	}

	// 追加するで。
	form := strings.NewReader("kind=word&value=荒らし")
	req = httptest.NewRequest(http.MethodPost, "/settings/ng/add", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleNGAdd(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST add: status = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	rules, _ := srv.store.ListNGRules(ctx, "user")
	if len(rules) != 1 || rules[0].Kind != store.NGRuleKindWord || rules[0].Value != "荒らし" {
		t.Fatalf("after add: rules = %v, want 1 word rule", rules)
	}

	// 設定画面にルールが出るで。
	req = httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleSettingsPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings page: status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "ワード: 荒らし") {
		t.Fatal("settings page should list the added rule")
	}

	// 消すで。
	form = strings.NewReader("kind=word&value=荒らし")
	req = httptest.NewRequest(http.MethodPost, "/settings/ng/delete", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleNGDelete(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST delete: status = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	rules, _ = srv.store.ListNGRules(ctx, "user")
	if len(rules) != 0 {
		t.Fatalf("after delete: rules = %v, want empty", rules)
	}
}

// message パラメータはスレ画面の上の注意バナーに出るで
// (返信ポップアップからの NG 追加が失敗したときの行き先や)。
func TestThreadViewShowsMessageBanner(t *testing.T) {
	srv := ngViewerServer(t, false)
	body := getNGThreadView(t, srv, "&message="+neturl.QueryEscape("NGルールを追加できへんかったわ"))
	if !strings.Contains(body, `<p class="notice" id="thread-message">NGルールを追加できへんかったわ</p>`) {
		t.Errorf("thread view should show the message banner")
	}
	// メッセージバナーは一時的なお知らせやから、8秒でフェードして消える
	// スクリプトがページにあること。DAT落ち・1000件などの状態バナーは対象外。
	if !strings.Contains(body, `getElementById('thread-message')`) {
		t.Errorf("thread view should include the message auto-dismiss script")
	}
	if !strings.Contains(body, `}, 8000);`) {
		t.Errorf("message auto-dismiss should fire after 8000ms")
	}
}

// oyster 取得かつ 1000件のスレは、両方のお知らせが出るで：
// DAT落ち（過去ログ倉庫から持ってきた）と1000件（もう書き込めへん）の
// どっちも本当のことやからな。
func TestViewerShowsBothArchivedAndFullNotices(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	seedViewerThread(t, srv)
	result := datResultWithPosts(1000)
	result.Source = dat.SourceOyster
	srv.dat = stubDatFetcher{result: result}
	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("oyster full view: status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "DAT落ちしとる") {
		t.Error("oyster full view should show the archived (oyster) notice")
	}
	if !strings.Contains(body, "1000件いったで") {
		t.Error("oyster full view should show the 1000-post notice")
	}
}
