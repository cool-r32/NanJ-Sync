package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

func TestComputeThreadIDCounts(t *testing.T) {
	// レス番号順と入力順がずれていても、通し番号はレス番号順になるで。
	// ID 無し・ワッチョイのみは対象外、重複レス番号は先勝ちや。
	posts := []dat.Post{
		{Number: 5, Date: "2026/12/01(火) 10:05:00.00 ID:AAA11111"},
		{Number: 1, Date: "2026/12/01(火) 10:01:00.00 ID:AAA11111"},
		{Number: 2, Date: "2026/12/01(火) 10:02:00.00"},
		{Number: 3, Date: "2026/12/01(火) 10:03:00.00 ﾜｯﾁｮｲW ab12-cd34"},
		{Number: 4, Date: "2026/12/01(火) 10:04:00.00 ID:BBB22222 ﾜｯﾁｮｲW ab12-cd34"},
		{Number: 5, Date: "2026/12/01(火) 10:05:99.00 ID:DUP99999"}, // 重複番号: 先勝ちで無視
		{Number: 6, Date: "2026/12/01(火) 10:06:00.00 ID:AAA11111"},
	}

	counts := computeThreadIDCounts(posts)

	wantByPost := map[int]idCountInfo{
		1: {Occurrence: 1, Total: 3, id: "AAA11111"},
		4: {Occurrence: 1, Total: 1, id: "BBB22222"},
		5: {Occurrence: 2, Total: 3, id: "AAA11111"},
		6: {Occurrence: 3, Total: 3, id: "AAA11111"},
	}
	for num, want := range wantByPost {
		if got := counts.forPost(num); got != want {
			t.Errorf("forPost(%d) = %+v, want %+v", num, got, want)
		}
	}
	for _, num := range []int{2, 3, 99} {
		if got := counts.forPost(num); got != (idCountInfo{}) {
			t.Errorf("forPost(%d) = %+v, want zero", num, got)
		}
	}
	if got := counts.totalForID("AAA11111"); got != 3 {
		t.Errorf("totalForID(AAA11111) = %d, want 3", got)
	}
	if got := counts.totalForID("BBB22222"); got != 1 {
		t.Errorf("totalForID(BBB22222) = %d, want 1", got)
	}
	if got := counts.totalForID("DUP99999"); got != 0 {
		t.Errorf("totalForID(DUP99999) = %d, want 0", got)
	}
}

func TestIDEmphasisThresholds(t *testing.T) {
	cases := []struct {
		total     int
		wantLevel int
		wantClass string
	}{
		{0, 0, ""},
		{1, 0, ""},
		{2, 1, "id-emph-1"},
		{3, 1, "id-emph-1"},
		{4, 2, "id-emph-2"},
		{5, 2, "id-emph-2"},
		{6, 3, "id-emph-3"},
		{7, 3, "id-emph-3"},
		{8, 4, "id-emph-4"},
		{20, 4, "id-emph-4"},
	}
	for _, tc := range cases {
		if got := idEmphasisLevel(tc.total); got != tc.wantLevel {
			t.Errorf("idEmphasisLevel(%d) = %d, want %d", tc.total, got, tc.wantLevel)
		}
		if got := idEmphasisClass(tc.total); got != tc.wantClass {
			t.Errorf("idEmphasisClass(%d) = %q, want %q", tc.total, got, tc.wantClass)
		}
	}
}

func TestRenderDateHeaderIDCountAndSingleUnchanged(t *testing.T) {
	u := "https://example.com/test/read.cgi/board/1/"

	// 合計 1 の ID は現行表示と完全に同一（カウントも段階クラスも付かへん）。
	single := string(renderDateHeader("2026/12/01(火) 10:00:00.00 ID:ONLYONE1", u, "", idCountInfo{Occurrence: 1, Total: 1}))
	zero := string(renderDateHeader("2026/12/01(火) 10:00:00.00 ID:ONLYONE1", u, "", idCountInfo{}))
	if single != zero {
		t.Errorf("total=1 header differs from baseline:\ngot:  %s\nwant: %s", single, zero)
	}
	if strings.Contains(single, "id-count") || strings.Contains(single, "id-emph-") {
		t.Errorf("total=1 header must not have count or emphasis class: %s", single)
	}

	// ID 無しレスは現行どおり。
	noID := string(renderDateHeader("2026/12/01(火) 10:00:00.00", u, "", idCountInfo{Occurrence: 2, Total: 5}))
	if noID != "2026/12/01(火) 10:00:00.00" {
		t.Errorf("no-ID header = %q, want plain date", noID)
	}

	// ワッチョイのみは対象外や。
	watchoiOnly := string(renderDateHeader("2026/12/01(火) 10:00:00.00 ﾜｯﾁｮｲW ab12-cd34", u, "", idCountInfo{}))
	if strings.Contains(watchoiOnly, "id-count") || strings.Contains(watchoiOnly, "id-emph-") {
		t.Errorf("watchoi-only header must not have count or emphasis class: %s", watchoiOnly)
	}

	// 合計 5 の 4 回目: リンクとカウント両方に id-emph-2、カウントはリンクの外や。
	multi := string(renderDateHeader("2026/12/01(火) 10:00:00.00 ID:AbCdEf12 ﾜｯﾁｮｲW ab12-cd34", u, "", idCountInfo{Occurrence: 4, Total: 5}))
	wantLink := `<a class="filter-link id-emph-2" href="/thread?filter=id&amp;fv=AbCdEf12&amp;url=https%3A%2F%2Fexample.com%2Ftest%2Fread.cgi%2Fboard%2F1%2F">AbCdEf12</a> <span class="id-count id-emph-2">4/5</span>`
	if !strings.Contains(multi, " ID:"+wantLink) {
		t.Errorf("multi header missing expected ID link+count:\ngot:  %s\nwant substring: %s", multi, " ID:"+wantLink)
	}
	// ワッチョイは通常リンクのままや。
	if !strings.Contains(multi, ` ﾜｯﾁｮｲ <a class="filter-link" href=`) {
		t.Errorf("watchoi link should remain plain filter-link: %s", multi)
	}
}

func idCountViewerFixture() *dat.Result {
	var posts []dat.Post
	n := 0
	add := func(name, date, body string) {
		n++
		posts = append(posts, dat.Post{Number: n, Name: name, Mail: "sage", Date: date, Body: body})
	}
	// total=1 (res 1)
	add("単発さん", "2026/12/01(火) 10:00:01.00 ID:IDONE001", "単発の本文")
	// no ID (res 2)
	add("IDなし", "2026/12/01(火) 10:00:02.00", "ID無しの本文")
	// watchoi only (res 3, 4)
	add("ワッチョイ", "2026/12/01(火) 10:00:03.00 ﾜｯﾁｮｲW ab12-cd34", "ワッチョイ1")
	add("ワッチョイ", "2026/12/01(火) 10:00:04.00 ﾜｯﾁｮｲW ab12-cd34", "ワッチョイ2")
	// total=2 -> level 1 (res 5, 6)
	add("二回さん", "2026/12/01(火) 10:01:01.00 ID:IDTWO002", "2回の1")
	add("二回さん", "2026/12/01(火) 10:01:02.00 ID:IDTWO002", "&gt;&gt;1 2回の2")
	// total=4 -> level 2 (res 7..10)
	for i := 1; i <= 4; i++ {
		body := fmt.Sprintf("4回の%d", i)
		if i == 4 {
			body = "&gt;&gt;5 " + body
		}
		add("四回さん", fmt.Sprintf("2026/12/01(火) 10:02:%02d.00 ID:IDFOUR04", i), body)
	}
	// total=6 -> level 3 (res 11..16)
	for i := 1; i <= 6; i++ {
		add("六回さん", fmt.Sprintf("2026/12/01(火) 10:03:%02d.00 ID:IDSIX006", i), fmt.Sprintf("6回の%d", i))
	}
	// total=8 -> level 4 (res 17..24)
	for i := 1; i <= 8; i++ {
		add("八回さん", fmt.Sprintf("2026/12/01(火) 10:04:%02d.00 ID:IDEIGHT8", i), fmt.Sprintf("8回の%d", i))
	}
	return &dat.Result{
		Thread: &dat.Thread{Title: "id count thread", Posts: posts},
		Source: dat.SourceDat,
	}
}

func newIDCountTestServer(t *testing.T) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: idCountViewerFixture()}
	seedViewerThread(t, srv) // read=2
	return srv
}

func getIDCountView(t *testing.T, srv *Server, query string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(viewerThreadURL)+query, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestViewerIDCountsNormalTreeAndFiltered(t *testing.T) {
	srv := newIDCountTestServer(t)

	// 1. 通常表示: 各段階のクラスと回数/合計が出る。合計 1 は出ない。
	normal := getIDCountView(t, srv, "")
	for _, want := range []string{
		`--id-emph-1: #2563eb; --id-emph-2: #16a34a; --id-emph-3: #ca8a04; --id-emph-4: #dc2626;`,
		`class="filter-link id-emph-1"`,
		`<span class="id-count id-emph-1">1/2</span>`,
		`<span class="id-count id-emph-1">2/2</span>`,
		`class="filter-link id-emph-2"`,
		`<span class="id-count id-emph-2">4/4</span>`,
		`class="filter-link id-emph-3"`,
		`<span class="id-count id-emph-3">6/6</span>`,
		`class="filter-link id-emph-4"`,
		`<span class="id-count id-emph-4">8/8</span>`,
	} {
		if !strings.Contains(normal, want) {
			t.Errorf("normal view missing %q", want)
		}
	}
	if strings.Contains(normal, `1/1</span>`) {
		t.Errorf("normal view must not render 1/1 for total=1 IDs")
	}
	if strings.Contains(normal, `>IDONE001</a> <span class="id-count`) {
		t.Errorf("total=1 ID must not have id-count span")
	}

	// 2. ツリー表示: レスの並びが変わっても通し番号はレス番号順のままや。
	srvTree := newIDCountTestServer(t)
	tree := getIDCountView(t, srvTree, "&view=tree")
	for _, want := range []string{
		`<span class="id-count id-emph-1">1/2</span>`,
		`<span class="id-count id-emph-1">2/2</span>`,
		`<span class="id-count id-emph-2">1/4</span>`,
		`<span class="id-count id-emph-2">4/4</span>`,
	} {
		if !strings.Contains(tree, want) {
			t.Errorf("tree view missing %q", want)
		}
	}

	// 3. 抽出表示（名前抽出や ID 抽出）でもスレ全体の値のまま数え直さへん。
	// ID 抽出: IDFOUR04（全 4 件）は 1/4〜4/4・id-emph-2。
	filteredID := getIDCountView(t, srv, "&filter=id&fv=IDFOUR04")
	for i := 1; i <= 4; i++ {
		want := fmt.Sprintf(`<span class="id-count id-emph-2">%d/4</span>`, i)
		if !strings.Contains(filteredID, want) {
			t.Errorf("ID-filtered view missing %q", want)
		}
	}

	// 名前抽出で同じ ID の一部レスだけが出る場合でも、スレ全体の合計と何回目かを保つ。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	partialSrv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	partialSrv.dat = stubDatFetcher{result: &dat.Result{
		Thread: &dat.Thread{Title: "partial filter", Posts: []dat.Post{
			{Number: 1, Name: "名前A", Date: "2026/12/01(火) 10:00:01.00 ID:SHAREDID", Body: "1つ目"},
			{Number: 2, Name: "名前B", Date: "2026/12/01(火) 10:00:02.00 ID:SHAREDID", Body: "2つ目"},
			{Number: 3, Name: "名前A", Date: "2026/12/01(火) 10:00:03.00 ID:SHAREDID", Body: "3つ目"},
			{Number: 4, Name: "名前B", Date: "2026/12/01(火) 10:00:04.00 ID:SHAREDID", Body: "4つ目"},
		}},
		Source: dat.SourceDat,
	}}
	seedViewerThread(t, partialSrv)
	filteredName := getIDCountView(t, partialSrv, "&filter=name&fv="+url.QueryEscape("名前B"))
	// 抽出対象は res 2 と res 4 の 2 件だけやが、スレ全体では 2/4 と 4/4（id-emph-2）になるで。
	for _, want := range []string{
		`<span class="id-count id-emph-2">2/4</span>`,
		`<span class="id-count id-emph-2">4/4</span>`,
	} {
		if !strings.Contains(filteredName, want) {
			t.Errorf("name-filtered partial view missing thread-wide count %q", want)
		}
	}
	if strings.Contains(filteredName, `1/2</span>`) || strings.Contains(filteredName, `2/2</span>`) {
		t.Errorf("name-filtered view must not recount within filtered subset")
	}

	// 4. テーマ共有ベース (themeStyleHTML) には ID 強調変数を入れへん（viewer.css 専用や）。
	if strings.Contains(themeStyleHTML, "--id-emph-") {
		t.Errorf("themeStyleHTML must not define --id-emph-* variables")
	}
}

func TestIDCountSpecialCharacters(t *testing.T) {
	specialID := "AbCd+Ef/0&1"
	posts := []dat.Post{
		{Number: 1, Name: "名無しさん", Date: "2026/12/01(火) 10:00:01.00 ID:" + specialID, Body: "1つ目"},
		{Number: 2, Name: "名無しさん", Date: "2026/12/01(火) 10:00:02.00 ID:" + specialID, Body: "2つ目"},
	}
	counts := computeThreadIDCounts(posts)
	if got := counts.totalForID(specialID); got != 2 {
		t.Fatalf("totalForID(%q) = %d, want 2", specialID, got)
	}
	u := "https://example.com/test/read.cgi/board/1/"
	h1 := string(renderDateHeader(posts[0].Date, u, "", counts.forPost(1)))
	h2 := string(renderDateHeader(posts[1].Date, u, "", counts.forPost(2)))
	wantHref := "/thread?filter=id&amp;fv=AbCd%2BEf%2F0%261&amp;url=https%3A%2F%2Fexample.com%2Ftest%2Fread.cgi%2Fboard%2F1%2F"
	for idx, h := range []string{h1, h2} {
		want := `<a class="filter-link id-emph-1" href="` + wantHref + `">AbCd+Ef/0&amp;1</a> <span class="id-count id-emph-1">` + fmt.Sprintf("%d/2", idx+1) + `</span>`
		if !strings.Contains(h, " ID:"+want) {
			t.Errorf("post %d header mismatch:\ngot:  %s\nwant substring: %s", idx+1, h, " ID:"+want)
		}
	}
}

func TestIDCountDuplicatePostNumberGuard(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: &dat.Result{
		Thread: &dat.Thread{Title: "dup num thread", Posts: []dat.Post{
			{Number: 1, Name: "名無しさん", Date: "2026/12/01(火) 10:00:01.00 ID:FIRST001", Body: "先勝ち1"},
			{Number: 1, Name: "名無しさん", Date: "2026/12/01(火) 10:00:02.00 ID:OTHER999", Body: "重複番号別ID"},
			{Number: 2, Name: "名無しさん", Date: "2026/12/01(火) 10:00:03.00 ID:FIRST001", Body: "先勝ち2"},
		}},
		Source: dat.SourceDat,
	}}
	seedViewerThread(t, srv)

	// 通常表示: OTHER999 に FIRST001 の 1/2 や id-emph-1 が誤付与されへん。
	normal := getIDCountView(t, srv, "")
	if !strings.Contains(normal, `>FIRST001</a> <span class="id-count id-emph-1">1/2</span>`) {
		t.Errorf("first post FIRST001 missing 1/2 count")
	}
	if !strings.Contains(normal, `>FIRST001</a> <span class="id-count id-emph-1">2/2</span>`) {
		t.Errorf("second post FIRST001 missing 2/2 count")
	}
	if !strings.Contains(normal, `<a class="filter-link" href="/thread?filter=id&amp;fv=OTHER999`) {
		t.Errorf("duplicate post OTHER999 should render as plain filter-link")
	}
	if strings.Contains(normal, `>OTHER999</a> <span class="id-count`) || strings.Contains(normal, `id-emph-1" href="/thread?filter=id&amp;fv=OTHER999`) {
		t.Errorf("duplicate post OTHER999 must not inherit FIRST001 count or emphasis class")
	}

	// 抽出表示: OTHER999 のみ抽出しても誤付与されへん。
	filtered := getIDCountView(t, srv, "&filter=id&fv=OTHER999")
	if strings.Contains(filtered, `class="id-count`) || strings.Contains(filtered, `class="filter-link id-emph-1"`) {
		t.Errorf("filtered OTHER999 view must not carry FIRST001 count or emphasis class")
	}
}

func TestIDCountTreeContextCopyAndNGAboon(t *testing.T) {
	// 1. ツリー表示の文脈コピー (Total >= 2): read=2 で res1 (IDCTX002, total=2) を res3 が >>1 参照。
	t.Run("tree context copy", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: &dat.Result{
			Thread: &dat.Thread{Title: "ctx copy thread", Posts: []dat.Post{
				{Number: 1, Name: "名無しさん", Date: "2026/12/01(火) 10:00:01.00 ID:IDCTX002", Body: "親レス1"},
				{Number: 2, Name: "名無しさん", Date: "2026/12/01(火) 10:00:02.00 ID:IDCTX002", Body: "同じIDレス2"},
				{Number: 3, Name: "名無しさん", Date: "2026/12/01(火) 10:00:03.00 ID:IDUNIQ01", Body: "&gt;&gt;1 新着の返信"},
			}},
			Source: dat.SourceDat,
		}}
		seedViewerThread(t, srv) // read=2

		body := getIDCountView(t, srv, "&view=tree")
		idx := strings.Index(body, `<article class="post context"`)
		if idx < 0 {
			t.Fatalf("expected context copy article in tree view")
		}
		end := strings.Index(body[idx:], `</article>`)
		if end < 0 {
			t.Fatalf("unterminated context copy article")
		}
		ctxArticle := body[idx : idx+end]
		for _, want := range []string{
			`>IDCTX002</a>`,
			`class="filter-link id-emph-1"`,
			`<span class="id-count id-emph-1">1/2</span>`,
		} {
			if !strings.Contains(ctxArticle, want) {
				t.Errorf("context copy article missing %q:\n%s", want, ctxArticle)
			}
		}
	})

	// 2. NG あぼーんされたレスもスレ全体集計に数えられ、.aboon-content 内にカウント/色が残る。
	t.Run("ng aboon contributes to count", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: &dat.Result{
			Thread: &dat.Thread{Title: "ng count thread", Posts: []dat.Post{
				{Number: 1, Name: "名無しさん", Date: "2026/12/01(火) 10:00:01.00 ID:IDNG0002", Body: "隠すワード入り"},
				{Number: 2, Name: "名無しさん", Date: "2026/12/01(火) 10:00:02.00 ID:IDNG0002", Body: "見えるレス"},
			}},
			Source: dat.SourceDat,
		}}
		seedViewerThread(t, srv)
		if err := srv.store.AddNGRule(t.Context(), "user", store.NGRuleKindWord, "隠すワード"); err != nil {
			t.Fatalf("AddNGRule: %v", err)
		}

		body := getIDCountView(t, srv, "")
		idx := strings.Index(body, `class="aboon-content" hidden`)
		if idx < 0 {
			t.Fatalf("expected hidden aboon-content div")
		}
		end := strings.Index(body[idx:], `</div>`)
		if end < 0 {
			t.Fatalf("unterminated aboon-content post-head")
		}
		aboonHead := body[idx : idx+end]
		for _, want := range []string{
			`>IDNG0002</a>`,
			`class="filter-link id-emph-1"`,
			`<span class="id-count id-emph-1">1/2</span>`,
		} {
			if !strings.Contains(aboonHead, want) {
				t.Errorf("aboon-content header missing %q:\n%s", want, aboonHead)
			}
		}
		if !strings.Contains(body, `>IDNG0002</a> <span class="id-count id-emph-1">2/2</span>`) {
			t.Errorf("visible post 2 should keep thread-wide 2/2 count")
		}
	})
}
