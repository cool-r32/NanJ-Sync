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

// 返信ポップアップからの NG 追加 (WishList 25) のテストや：
// ワッチョイ種別の判定、ポップアップの NG フォームと data 属性、
// 追加後のスレへのリダイレクト (return_to) を確かめるで。

func TestPostMatchesNGWatchoi(t *testing.T) {
	withWatchoi := dat.Post{
		Number: 1,
		Name:   "名無しさん",
		Date:   "2026/12/04(金) 12:00:00 ID:abcd1234 ﾜｯﾁｮｲW 1234-abcd",
		Body:   "hello",
	}
	withoutWatchoi := dat.Post{
		Number: 2,
		Name:   "名無しさん",
		Date:   "2026/12/04(金) 12:00:00 ID:abcd1234",
		Body:   "hello",
	}
	watchoi := dat.SplitHeader(withWatchoi.Date).Watchoi
	if watchoi == "" {
		t.Fatal("test fixture should have a watchoi value")
	}
	cases := []struct {
		name  string
		post  dat.Post
		rules []store.NGRule
		want  bool
	}{
		{"watchoi exact match", withWatchoi, []store.NGRule{{Kind: store.NGRuleKindWatchoi, Value: watchoi}}, true},
		{"watchoi different value", withWatchoi, []store.NGRule{{Kind: store.NGRuleKindWatchoi, Value: "W9999-zzzz"}}, false},
		{"no watchoi on post", withoutWatchoi, []store.NGRule{{Kind: store.NGRuleKindWatchoi, Value: watchoi}}, false},
		{"id rule does not match watchoi", withWatchoi, []store.NGRule{{Kind: store.NGRuleKindID, Value: watchoi}}, false},
		{"id rule still matches the same post", withWatchoi, []store.NGRule{{Kind: store.NGRuleKindID, Value: "abcd1234"}}, true},
	}
	for _, c := range cases {
		if got := postMatchesNG(c.post, c.rules); got != c.want {
			t.Errorf("%s: postMatchesNG = %v, want %v", c.name, got, c.want)
		}
	}
}

// popupNGDatResult は NG ポップアップ用の2レスや：1件目は名前+
// トリップ・ID・ワッチョイ全部持ち、2件目は ID もワッチョイも無し。
func popupNGDatResult() *dat.Result {
	posts := []dat.Post{
		{Number: 1, Name: "テスト太郎◆trip123", Mail: "sage", Date: "2026/12/04(金) 12:00:00 ID:abcd1234 ﾜｯﾁｮｲW 1234-abcd", Body: "first"},
		{Number: 2, Name: "名無しさん", Mail: "sage", Date: "2026/12/04(金) 12:01:00", Body: "second"},
	}
	return &dat.Result{Thread: &dat.Thread{Title: "viewer thread", Posts: posts}, Source: dat.SourceDat}
}

func TestReplyPopupNGForm(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	srv.setPosterForTest(&stubPoster{})
	seedPostingThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+postableThreadURL)
	for _, want := range []string{
		`id="reply-popup-ng-form"`,
		`action="/settings/ng/add"`,
		`name="kind" id="reply-popup-ng-kind"`,
		`name="value" id="reply-popup-ng-value"`,
		`name="return_to" id="reply-popup-ng-return"`,
		`data-kind="name"`,
		`data-kind="id"`,
		`data-kind="watchoi"`,
		`setNGButton`,
		`reply-popup-ng-return`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("reply popup NG form missing %q", want)
		}
	}
	// CSRF トークンがフォームに埋まっとるで。
	if !strings.Contains(body, `name="csrf" value="`) {
		t.Error("reply popup NG form should embed the CSRF token")
	}
	// NG のボタン文言は JS が値を入れて書き換える (初期表示は種類だけ)。
	if !strings.Contains(body, `ネームを NG</button>`) || !strings.Contains(body, `ワッチョイを NG</button>`) {
		t.Error("reply popup should have the NG buttons")
	}
}

func TestReplyPopupNGDataAttributes(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: popupNGDatResult()}
	srv.setPosterForTest(&stubPoster{})
	seedPostingThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+postableThreadURL)
	// 1件目：名前はトリップ除き、ID・ワッチョイは日付欄からや。
	// 期待値はフィクスチャ自身の日付欄から計算する (ずれ防止)。
	res1 := popupNGDatResult().Thread.Posts[0]
	want1 := `<button type="button" class="num" data-res="1" data-ng-name="` + dat.NameKey(res1.Name) + `" data-ng-id="` + dat.SplitHeader(res1.Date).ID + `" data-ng-watchoi="` + dat.SplitHeader(res1.Date).Watchoi + `">1</button>`
	if !strings.Contains(body, want1) {
		t.Errorf("res 1 button should carry NG data: want %q", want1)
	}
	// 2件目：ID もワッチョイも無し → 空文字や。
	want2 := `<button type="button" class="num" data-res="2" data-ng-name="名無しさん" data-ng-id="" data-ng-watchoi="">2</button>`
	if !strings.Contains(body, want2) {
		t.Errorf("res 2 button should have empty NG data: want %q", want2)
	}
}

func TestHandleNGAddReturnTo(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	// return_to がスレ URL なら、そっちに 303 で戻るで。
	returnTo := "/thread?url=https%3A%2F%2Fexample.com%2Ftest%2Fread.cgi%2Fboard%2F100%2F#res3"
	form := strings.NewReader("kind=name&value=%E8%8D%92%E3%82%89%E3%81%97&return_to=" + returnTo)
	req := httptest.NewRequest(http.MethodPost, "/settings/ng/add", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleNGAdd(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST add with return_to: status = %d, want 303", rec.Code)
	}
	// http.Redirect は Location のクエリを正規化する (URL エスケープが
	// ほどける) から、スレ URL とフラグメントで確かめるで。
	loc := rec.Header().Get("Location")
	parsedLoc, perr := neturl.Parse(loc)
	if perr != nil || parsedLoc.Path != "/thread" || parsedLoc.Query().Get("url") != "https://example.com/test/read.cgi/board/100/" || parsedLoc.Fragment != "res3" {
		t.Fatalf("POST add with return_to: Location = %q, want thread URL + #res3", loc)
	}
	rules, _ := srv.store.ListNGRules(ctx, "user")
	if len(rules) != 1 || rules[0].Kind != store.NGRuleKindName {
		t.Fatalf("after add: rules = %v, want 1 name rule", rules)
	}

	// 他サイトへの return_to は無視して、設定画面に戻るで。
	form = strings.NewReader("kind=id&value=abcdefgh&return_to=https://evil.example/")
	req = httptest.NewRequest(http.MethodPost, "/settings/ng/add", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleNGAdd(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST add with evil return_to: status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/settings?message=") {
		t.Fatalf("POST add with evil return_to: Location = %q, want /settings", loc)
	}

	// return_to 無しは今まで通り設定画面に戻るで。
	form = strings.NewReader("kind=watchoi&value=W1234-abcd")
	req = httptest.NewRequest(http.MethodPost, "/settings/ng/add", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec = httptest.NewRecorder()
	srv.handleNGAdd(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST add without return_to: status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/settings?message=") {
		t.Fatalf("POST add without return_to: Location = %q, want /settings", loc)
	}
	rules, _ = srv.store.ListNGRules(ctx, "user")
	if len(rules) != 3 {
		t.Fatalf("after 3 adds: %d rules, want 3", len(rules))
	}
}

// 追加に失敗したときも、return_to がスレ URL ならスレに戻るで —
// ただし無言やのうて、失敗メッセージ付きや。200件上限や空値・
// 不正 kind のとき、メッセージ無しで戻ったら NG にしたつもりが
// 入ってへんことに気づかへんからな。フラグメント (#resN) は
// メッセージの後ろに残るで。
func TestHandleNGAddReturnToFailure(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	returnTo := "/thread?url=https%3A%2F%2Fexample.com%2Ftest%2Fread.cgi%2Fboard%2F100%2F#res3"
	form := strings.NewReader("kind=bogus&value=xxx&return_to=" + returnTo)
	req := httptest.NewRequest(http.MethodPost, "/settings/ng/add", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleNGAdd(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST add failure with return_to: status = %d, want 303", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "&message="+neturl.QueryEscape("NGルールを追加できへんかったわ")) {
		t.Fatalf("POST add failure: Location = %q, want the failure message", loc)
	}
	if !strings.HasSuffix(loc, "#res3") {
		t.Fatalf("POST add failure: Location = %q, want the #res3 fragment kept", loc)
	}
	rules, _ := srv.store.ListNGRules(ctx, "user")
	if len(rules) != 0 {
		t.Fatalf("after failed add: rules = %v, want none", rules)
	}
}

func TestSettingsPageListsWatchoiKind(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	if err := srv.store.AddNGRule(ctx, "user", store.NGRuleKindWatchoi, "1234-abcd"); err != nil {
		t.Fatalf("AddNGRule watchoi: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleSettingsPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings page: status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<option value="watchoi">ワッチョイ</option>`) {
		t.Error("settings page should offer the watchoi kind")
	}
	if !strings.Contains(body, "ワッチョイ: 1234-abcd") {
		t.Error("settings page should list the watchoi rule with its label")
	}
}
