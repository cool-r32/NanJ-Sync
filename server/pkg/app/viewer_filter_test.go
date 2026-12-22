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
)

// WishList 03: 投稿者抽出や。スレのフィクスチャには投稿者が3人おるで：
// A（ID、レス2件）、B（別の ID、レス1件）、C
// （ワッちょい投稿者、レス2件。A と表示名が一緒やから、名前抽出と
// ID 抽出が区別できるんや）。
func filterDatResult() *dat.Result {
	posts := []dat.Post{
		{Number: 1, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:15:30.01 ID:PosterA1", Body: "Aの1つ目"},
		{Number: 2, Name: "別の人", Mail: "", Date: "2026/12/03(木) 20:16:00.02 ID:PosterB2", Body: "Bの本文"},
		{Number: 3, Name: "名無しさん", Mail: "", Date: "2026/12/03(木) 20:17:00.03 ID:PosterA1", Body: "Aの2つ目"},
		{Number: 4, Name: "名無しさん", Mail: "", Date: "2026/12/03(木) 20:18:00.04 ﾜｯﾁｮｲW ab12-cd34", Body: "Cの1つ目"},
		{Number: 5, Name: "名無しさん", Mail: "", Date: "2026/12/03(木) 20:19:00.05 ﾜｯﾁｮｲW ab12-cd34", Body: "Cの2つ目"},
	}
	return &dat.Result{
		Thread: &dat.Thread{Title: "viewer thread", Posts: posts},
		Source: dat.SourceDat,
	}
}

func newFilterTestServer(t *testing.T) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: filterDatResult()}
	seedViewerThread(t, srv) // read=2, count=5 や
	return srv
}

func getFilteredThreadView(t *testing.T, srv *Server, query string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/thread?"+query, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestThreadViewExtractionByID(t *testing.T) {
	srv := newFilterTestServer(t)

	body := getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL)+"&filter=id&fv=PosterA1")

	// A のレスだけが出るで。バナーと戻り道付きや。
	for _, want := range []string{"Aの1つ目", "Aの2つ目", "ID: PosterA1", "だけ出してるで（2件）", "抽出やめる"} {
		if !strings.Contains(body, want) {
			t.Errorf("extracted view missing %q", want)
		}
	}
	for _, unwanted := range []string{"Bの本文", "Cの1つ目", "Cの2つ目"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("extracted view should not contain %q", unwanted)
		}
	}

	// 抽出は覗き見や：読み位置が動いたらあかんのや
	// （seed の read は2のまま、Count は5に更新されるで）。
	record, found, err := srv.store.GetThread(context.Background(), "user", viewerThreadURL)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.Read != 2 {
		t.Errorf("read after extraction = %d, want 2 (unchanged)", record.Read)
	}
	if record.Count != 5 {
		t.Errorf("count after extraction = %d, want 5", record.Count)
	}
}

func TestThreadViewExtractionByWatchoiAndName(t *testing.T) {
	srv := newFilterTestServer(t)

	body := getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL)+"&filter=watchoi&fv=ab12-cd34")
	if !strings.Contains(body, "Cの1つ目") || !strings.Contains(body, "Cの2つ目") ||
		strings.Contains(body, "Aの1つ目") || strings.Contains(body, "Bの本文") {
		t.Errorf("watchoi extraction shows the wrong posts")
	}
	if !strings.Contains(body, "ﾜｯﾁｮｲ ab12-cd34") {
		t.Errorf("watchoi extraction banner missing")
	}

	// 名前抽出は共有されとる表示名に一致するで：A と C は両方
	// 名無しさんとして書き込むから、2人のレス4件全部が出るんや。
	body = getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL)+"&filter=name&fv="+url.QueryEscape("名無しさん"))
	for _, want := range []string{"Aの1つ目", "Aの2つ目", "Cの1つ目", "Cの2つ目", "だけ出してるで（4件）"} {
		if !strings.Contains(body, want) {
			t.Errorf("name extraction missing %q", want)
		}
	}
	if strings.Contains(body, "Bの本文") {
		t.Errorf("name extraction should not contain B's post")
	}
}

func TestThreadViewHeaderCarriesExtractionLinks(t *testing.T) {
	srv := newFilterTestServer(t)

	body := getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL))

	// ID トークン、ワッチョイトークン、名前は、それぞれの抽出への
	// リンクやで（href の中ではクエリエスケープされとる）。
	for _, want := range []string{
		"filter=id&amp;fv=PosterA1",
		"filter=watchoi&amp;fv=ab12-cd34",
		"filter=name&amp;fv=" + url.QueryEscape("名無しさん"),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("thread view header missing extraction link %q", want)
		}
	}
	// 抽出があらへん時はバナーもあらへんのや。
	if strings.Contains(body, "だけ出してるで") {
		t.Errorf("plain view should not carry the extraction banner")
	}
}

func TestThreadViewUnknownFilterRendersWhole(t *testing.T) {
	srv := newFilterTestServer(t)

	body := getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL)+"&filter=bogus&fv=PosterA1")
	for _, want := range []string{"Aの1つ目", "Bの本文", "Cの1つ目"} {
		if !strings.Contains(body, want) {
			t.Errorf("unknown filter kind should render the whole thread, missing %q", want)
		}
	}
	if strings.Contains(body, "だけ出してるで") {
		t.Errorf("unknown filter kind should not show the extraction banner")
	}
}

// WishList 11 や：名前とトリップは個別抽出や。フィクスチャは
// 途中からコテハンを付けた投稿者（レス1→2）、同じトリップの
// 別人（レス3）、別トリップの同名（レス4）、レベルが変わった
// どんぐり表示（レス5→6）やで。
func tripDatResult() *dat.Result {
	posts := []dat.Post{
		{Number: 1, Name: "コテハン", Date: "2026/12/03(木) 20:15:30.01 ID:KoteA111", Body: "コテ前"},
		{Number: 2, Name: "コテハン ◆AbCdEfGh12", Date: "2026/12/03(木) 20:16:00.02 ID:KoteA111", Body: "コテ後1"},
		{Number: 3, Name: "別の人 ◆AbCdEfGh12", Date: "2026/12/03(木) 20:17:00.03 ID:OtherB22", Body: "同トリップ別人"},
		{Number: 4, Name: "コテハン ◆ZzYyXxWw99", Date: "2026/12/03(木) 20:18:00.04 ID:KoteA111", Body: "別トリップ"},
		{Number: 5, Name: "警備員[Lv.1][新][苗]", Date: "2026/12/03(木) 20:19:00.05 ID:Donguri1", Body: "どんぐり1"},
		{Number: 6, Name: "警備員[Lv.2][苗]", Date: "2026/12/03(木) 20:20:00.06 ID:Donguri1", Body: "どんぐり2"},
	}
	return &dat.Result{
		Thread: &dat.Thread{Title: "viewer thread", Posts: posts},
		Source: dat.SourceDat,
	}
}

func newTripTestServer(t *testing.T) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: tripDatResult()}
	seedViewerThread(t, srv)
	return srv
}

func TestThreadViewExtractionByNameIgnoresTrip(t *testing.T) {
	srv := newTripTestServer(t)

	// 名前抽出は名前のみや：トリップ無し（レス1）、コテハン後
	// （レス2）、別トリップ（レス4）の全部が拾えるで。
	body := getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL)+"&filter=name&fv="+url.QueryEscape("コテハン"))
	for _, want := range []string{"コテ前", "コテ後1", "別トリップ", "名前: コテハン", "だけ出してるで（3件）"} {
		if !strings.Contains(body, want) {
			t.Errorf("name extraction missing %q", want)
		}
	}
	if strings.Contains(body, "同トリップ別人") {
		t.Errorf("name extraction should not contain the other poster's post")
	}
}

func TestThreadViewExtractionByTripOnly(t *testing.T) {
	srv := newTripTestServer(t)

	// トリップ抽出はトリップのみや：名前が違っても同じ
	// トリップ（レス2・3）だけが出るで。
	body := getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL)+"&filter=trip&fv="+url.QueryEscape("◆AbCdEfGh12"))
	for _, want := range []string{"コテ後1", "同トリップ別人", "トリップ: ◆AbCdEfGh12", "だけ出してるで（2件）"} {
		if !strings.Contains(body, want) {
			t.Errorf("trip extraction missing %q", want)
		}
	}
	for _, unwanted := range []string{"コテ前", "別トリップ"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("trip extraction should not contain %q", unwanted)
		}
	}

	// 抽出は既読位置を進めへんで (seed の read は2のまま)。
	record, found, err := srv.store.GetThread(context.Background(), "user", viewerThreadURL)
	if err != nil || !found {
		t.Fatalf("GetThread: found=%v err=%v", found, err)
	}
	if record.Read != 2 {
		t.Errorf("read after trip extraction = %d, want 2 (unchanged)", record.Read)
	}
}

func TestThreadViewExtractionDonguriDecorationNotStripped(t *testing.T) {
	srv := newTripTestServer(t)

	// どんぐり装飾は剥がさへん (運用者判断)：レベルが変わった
	// レスは名前抽出では別扱いや。
	body := getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL)+"&filter=name&fv="+url.QueryEscape("警備員[Lv.1][新][苗]"))
	if !strings.Contains(body, "どんぐり1") || strings.Contains(body, "どんぐり2") {
		t.Errorf("donguri name extraction should match only the same decoration")
	}
}

func TestThreadViewHeaderCarriesNameAndTripLinksSeparately(t *testing.T) {
	srv := newTripTestServer(t)

	body := getFilteredThreadView(t, srv, "url="+url.QueryEscape(viewerThreadURL))

	// 名前リンクはトリップを含まへん名前単体、トリップリンクは
	// トリップ単体や。別々のリンクとして出るで。
	for _, want := range []string{
		"filter=name&amp;fv=" + url.QueryEscape("コテハン"),
		"filter=trip&amp;fv=" + url.QueryEscape("◆AbCdEfGh12"),
		`class="trip-link"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("thread view header missing %q", want)
		}
	}
	if strings.Contains(body, "filter=name&amp;fv="+url.QueryEscape("コテハン ◆AbCdEfGh12")) {
		t.Errorf("name link must not carry the trip in its filter value")
	}
}

// WishList 11 の端っこや：名前が空でトリップだけのレスは
// トリップリンクだけが出て、名前リンクは出えへんで。トリップ
// 部分に仕込まれたマークアップも RenderName のホワイトリスト
// で無力化されるで。
func TestMakeViewerPostTripOnlyAndXSS(t *testing.T) {
	vp := makeViewerPost(dat.Post{Number: 1, Name: "◆AbCdEfGh12"}, 0, true, viewerThreadURL, "", dat.RenderOptions{})
	if vp.NameLink != "" {
		t.Errorf("trip-only post NameLink = %q, want empty", vp.NameLink)
	}
	if !strings.Contains(vp.TripLink, "filter=trip") {
		t.Errorf("trip-only post TripLink = %q, want trip filter", vp.TripLink)
	}

	vp = makeViewerPost(dat.Post{Number: 2, Name: `悪意 ◆x<img src=x onerror="alert(1)">`}, 0, true, viewerThreadURL, "", dat.RenderOptions{})
	if strings.Contains(string(vp.TripHTML), "<img") || strings.Contains(string(vp.NameHTML), "<img") {
		t.Errorf("markup in trip part must be neutralised: name=%q trip=%q", vp.NameHTML, vp.TripHTML)
	}
	if vp.NameLink == "" || vp.TripLink == "" {
		t.Errorf("both links should exist: name=%q trip=%q", vp.NameLink, vp.TripLink)
	}
}
