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
	"github.com/romtenma/monasync/pkg/store"
)

func autoAboonFixture() *dat.Result {
	posts := []dat.Post{
		// res 1, 2, 3: IDSPAM03 (total=3)
		{Number: 1, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:01.00 ID:IDSPAM03", Body: "スパム1"},
		{Number: 2, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:02.00 ID:IDSPAM03", Body: "スパム2"},
		{Number: 3, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:03.00 ID:IDSPAM03", Body: "スパム3"},
		// res 4: res 1 への返信 (子)
		{Number: 4, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:04.00 ID:IDCHILD1", Body: "&gt;&gt;1 への子返信"},
		// res 5: res 4 への返信 (孫)
		{Number: 5, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:05.00 ID:IDGRAND1", Body: "&gt;&gt;4 への孫返信"},
		// res 6, 7: IDTWO002 (total=2 — 閾値 3 では残る)
		{Number: 6, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:06.00 ID:IDTWO002", Body: "二回の1"},
		{Number: 7, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:07.00 ID:IDTWO002", Body: "二回の2"},
		// res 8-12: ID 無し / ワッチョイのみ (回数に関わらず対象外)
		{Number: 8, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:08.00", Body: "ID無し1"},
		{Number: 9, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:09.00", Body: "ID無し2"},
		{Number: 10, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:10.00 ﾜｯﾁｮｲW ab12-cd34", Body: "ワッチョイのみ1"},
		{Number: 11, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:11.00 ﾜｯﾁｮｲW ab12-cd34", Body: "ワッチョイのみ2"},
		{Number: 12, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:12.00 ﾜｯﾁｮｲW ab12-cd34", Body: "ワッチョイのみ3"},
		// res 13: NG ワードヒット (単独 ID)
		{Number: 13, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:13.00 ID:IDWORD01", Body: "NGワード入り本文"},
		// res 14: res 13 への返信
		{Number: 14, Name: "名無しさん", Mail: "sage", Date: "2026/12/01(火) 10:00:14.00 ID:IDWCHLD1", Body: "&gt;&gt;13 への返信"},
	}
	return &dat.Result{
		Thread: &dat.Thread{Title: "auto aboon thread", Posts: posts},
		Source: dat.SourceDat,
	}
}

func TestComputeAboonSetWithIDThreshold(t *testing.T) {
	posts := autoAboonFixture().Thread.Posts
	counts := computeThreadIDCounts(posts)

	// 閾値 0 と 1 は無効（何も隠れへん）。
	for _, th := range []int{0, 1} {
		hidden := computeAboonSetWithIDThreshold(posts, nil, true, counts, th)
		if len(hidden) != 0 {
			t.Fatalf("threshold=%d: hidden=%v, want empty", th, hidden)
		}
	}

	// 閾値 3・連鎖 OFF: total==3 (res 1,2,3) のみ隠れ、total==2 (res 6,7) や ID無し/ワッチョイは残る。
	hidden := computeAboonSetWithIDThreshold(posts, nil, false, counts, 3)
	wantOff := map[int]bool{1: true, 2: true, 3: true}
	if len(hidden) != len(wantOff) {
		t.Fatalf("threshold=3 chain=false: hidden=%v, want %v", hidden, wantOff)
	}
	for n := range wantOff {
		if !hidden[n] {
			t.Fatalf("threshold=3 chain=false: res %d should be hidden", n)
		}
	}

	// 閾値 3・連鎖 ON: 自動あぼーんの子 (res 4) と孫 (res 5) も隠れる。
	hidden = computeAboonSetWithIDThreshold(posts, nil, true, counts, 3)
	wantOn := map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true}
	if len(hidden) != len(wantOn) {
		t.Fatalf("threshold=3 chain=true: hidden=%v, want %v", hidden, wantOn)
	}
	for n := range wantOn {
		if !hidden[n] {
			t.Fatalf("threshold=3 chain=true: res %d should be hidden", n)
		}
	}

	// NG ルールと合算 + 連鎖 ON: 自動あぼーん側 (1..5) と NG ワード側 (13,14) の両方が隠れる。
	rules := []store.NGRule{{Kind: store.NGRuleKindWord, Value: "NGワード入り"}}
	hidden = computeAboonSetWithIDThreshold(posts, rules, true, counts, 3)
	wantUnion := map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true, 13: true, 14: true}
	if len(hidden) != len(wantUnion) {
		t.Fatalf("union chain=true: hidden=%v, want %v", hidden, wantUnion)
	}
	for n := range wantUnion {
		if !hidden[n] {
			t.Fatalf("union chain=true: res %d should be hidden", n)
		}
	}
}

func newAutoAboonServer(t *testing.T, res *dat.Result, threshold int, chain bool) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: res}
	seedViewerThread(t, srv) // read=2
	ctx := context.Background()
	if err := st.SetNGIDCountThreshold(ctx, "user", threshold); err != nil {
		t.Fatalf("SetNGIDCountThreshold: %v", err)
	}
	if err := st.SetNGChainAboon(ctx, "user", chain); err != nil {
		t.Fatalf("SetNGChainAboon: %v", err)
	}
	return srv
}

func TestHandleThreadViewAutoAboonByIDCount(t *testing.T) {
	// 1. 閾値 0 と 1 では手動 NG ルールなしであぼーんゼロ。
	for _, th := range []int{0, 1} {
		srv := newAutoAboonServer(t, autoAboonFixture(), th, true)
		body := getNGThreadView(t, srv, "")
		if strings.Contains(body, `class="aboon-toggle"`) || strings.Contains(body, "あぼーんしたで") {
			t.Fatalf("threshold=%d: must not aboon any post", th)
		}
	}

	// 2. 閾値 3・連鎖 OFF・手動ルール 0 件でも 3 件あぼーんされ、タップ表示用 hidden div に残る。
	srv := newAutoAboonServer(t, autoAboonFixture(), 3, false)
	body := getNGThreadView(t, srv, "")
	if !strings.Contains(body, "3件あぼーんしたで") {
		t.Fatalf("expected 3件あぼーんしたで banner")
	}
	if got := strings.Count(body, `class="aboon-toggle"`); got != 3 {
		t.Fatalf("aboon toggles = %d, want 3", got)
	}
	if !strings.Contains(body, `class="aboon-content" hidden`) {
		t.Fatalf("abooned posts should keep hidden content for tap-to-reveal")
	}
	if !strings.Contains(body, "二回の1") || !strings.Contains(body, "ワッチョイのみ3") || !strings.Contains(body, "ID無し2") {
		t.Fatalf("non-qualifying posts must remain visible")
	}

	// 3. 閾値 3・連鎖 ON: ツリー表示で文脈コピーが出てもバナー件数は二重計上しない（5 件: res 1,2,3,4,5）。
	// res 4 (新着) は >>1 (既読のスパム1) にアンカーしているため文脈コピーが 1 つ付く（トグル 6 個、バナー 5 件）。
	srvTree := newAutoAboonServer(t, autoAboonFixture(), 3, true)
	treeBody := getNGThreadView(t, srvTree, "&view=tree")
	if !strings.Contains(treeBody, "5件あぼーんしたで") {
		t.Fatalf("tree view chain ON: expected 5件あぼーんしたで banner")
	}
	if got := strings.Count(treeBody, `class="aboon-toggle"`); got != 6 {
		t.Fatalf("tree view chain ON: aboon toggles = %d, want 6 (5 unique + 1 context copy)", got)
	}

	// 4. 抽出表示でもスレ全体の合計回数で自動あぼーん判定するで。
	filterRes := &dat.Result{
		Thread: &dat.Thread{Title: "filter auto aboon", Posts: []dat.Post{
			{Number: 1, Name: "名前A", Date: "2026/12/01(火) 10:00:01.00 ID:IDSHARE4", Body: "A1"},
			{Number: 2, Name: "名前B", Date: "2026/12/01(火) 10:00:02.00 ID:IDSHARE4", Body: "B2"},
			{Number: 3, Name: "名前A", Date: "2026/12/01(火) 10:00:03.00 ID:IDSHARE4", Body: "A3"},
			{Number: 4, Name: "名前A", Date: "2026/12/01(火) 10:00:04.00 ID:IDSHARE4", Body: "A4"},
		}},
		Source: dat.SourceDat,
	}
	srvFilter := newAutoAboonServer(t, filterRes, 4, false)
	filtered := getNGThreadView(t, srvFilter, "&filter=name&fv="+url.QueryEscape("名前B"))
	// 抽出対象は res 2 の 1 件だけやが、スレ全体では IDSHARE4 が 4 回なので自動あぼーんされるで。
	if !strings.Contains(filtered, "1件あぼーんしたで") {
		t.Fatalf("filtered view should auto-aboon using thread-wide ID total")
	}
	if got := strings.Count(filtered, `class="aboon-toggle"`); got != 1 {
		t.Fatalf("filtered view aboon toggles = %d, want 1", got)
	}
}

func TestSettingsNGIDCountThresholdForm(t *testing.T) {
	srv := multiUserServer(t)
	ctx := context.Background()

	// 既定値 0 が設定画面に表示される。
	req := usersAuthedRequest(t, srv, http.MethodGet, "/settings", "alice", "alice-pass", nil)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings: status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `name="ng_id_count_threshold" min="0" step="1" inputmode="numeric" value="0"`) {
		t.Fatalf("settings page missing ng_id_count_threshold input with default value 0")
	}

	// 1 はそのまま保存・表示される（消費側で無効扱い）。
	postForm := func(user, pass string, form url.Values) {
		t.Helper()
		r := usersAuthedRequest(t, srv, http.MethodPost, "/settings", user, pass, form)
		w := httptest.NewRecorder()
		srv.handleSettings(w, r)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("POST /settings: status = %d: %s", w.Code, w.Body.String())
		}
	}
	postForm("alice", "alice-pass", url.Values{"ng_id_count_threshold": {"1"}, "return": {"settings"}})
	if got, _ := srv.store.NGIDCountThreshold(ctx, "alice"); got != 1 {
		t.Fatalf("stored threshold after saving 1 = %d, want 1", got)
	}
	req = usersAuthedRequest(t, srv, http.MethodGet, "/settings", "alice", "alice-pass", nil)
	rec = httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if !strings.Contains(rec.Body.String(), `value="1"`) || !strings.Contains(rec.Body.String(), `name="ng_id_count_threshold"`) {
		t.Fatalf("settings page should display saved value 1")
	}

	// 5 を保存。bob は 0 のまま（ユーザー分離）。
	postForm("alice", "alice-pass", url.Values{"ng_id_count_threshold": {"5"}, "return": {"settings"}})
	if got, _ := srv.store.NGIDCountThreshold(ctx, "alice"); got != 5 {
		t.Fatalf("alice threshold = %d, want 5", got)
	}
	if got, _ := srv.store.NGIDCountThreshold(ctx, "bob"); got != 0 {
		t.Fatalf("bob threshold = %d, want 0 (isolated)", got)
	}

	// 欄が省略された POST（古い/部分フォーム）では既存値 5 を保持する。
	postForm("alice", "alice-pass", url.Values{"default_view": {"normal"}, "return": {"settings"}})
	if got, _ := srv.store.NGIDCountThreshold(ctx, "alice"); got != 5 {
		t.Fatalf("alice threshold after omitted field = %d, want 5", got)
	}

	// 不正値 ("abc", "-3", "") は 0 に正規化され、同一フォームの他設定保存を妨げへん。
	for _, bad := range []string{"abc", "-3", ""} {
		// 先に 5 に戻す。
		_ = srv.store.SetNGIDCountThreshold(ctx, "alice", 5)
		postForm("alice", "alice-pass", url.Values{
			"ng_id_count_threshold": {bad},
			"theme":                 {"dark"},
			"ng_chain_aboon":        {"1"},
			"return":                {"settings"},
		})
		if got, _ := srv.store.NGIDCountThreshold(ctx, "alice"); got != 0 {
			t.Fatalf("threshold for invalid %q = %d, want 0", bad, got)
		}
		if th, _ := srv.store.Theme(ctx, "alice"); th != "dark" {
			t.Fatalf("invalid threshold %q must not reject theme save, got %q", bad, th)
		}
		if ch, _ := srv.store.NGChainAboon(ctx, "alice"); !ch {
			t.Fatalf("invalid threshold %q must not reject ng_chain_aboon save", bad)
		}
	}
}
