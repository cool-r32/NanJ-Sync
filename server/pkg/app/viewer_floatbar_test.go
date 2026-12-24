package app

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/syncxml"
)

// floatbarSection は描画されたフローティングバーのマークアップを返すんや（バーの
// 開始タグからページ末尾までや）。せやからテストは、ページの残りやなく
// バー自身のリンクについて主張できるんや。
func floatbarSection(t *testing.T, body string) string {
	t.Helper()
	idx := strings.Index(body, `<nav class="floatbar">`)
	if idx < 0 {
		t.Fatal("page should render the floating nav bar")
	}
	return body[idx:]
}

// フローティングバーは通常表示やでで描かれるで。モードトグル、
// 一覧へ戻るリンク、先頭へ戻るリンク付きや。バーはページで
// 唯一のナビゲーションや（ヘッダーナビはもうあらへん）。せやから各リンクは
// ページにちょうど1回だけ出るんや。
func TestHandleThreadViewFloatingBarNormalMode(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	bar := floatbarSection(t, body)

	if !strings.Contains(body, "position: fixed") {
		t.Fatal("floating bar should be fixed to the viewport (position: fixed CSS)")
	}
	if !strings.Contains(bar, `<a href="/">← 一覧やで</a>`) {
		t.Fatal("floating bar should link back to the favorites list")
	}
	if !strings.Contains(bar, "ツリー表示") || !strings.Contains(bar, "view=tree") {
		t.Fatal("floating bar should offer the tree-view toggle")
	}
	// バーのトグルはこれだけや：ページにちょうど1回だけ出て、
	// 他のどこにも出えへんのや。
	if got := strings.Count(body, "view=tree"); got != 1 {
		t.Fatalf("tree toggle links = %d, want 1 (floating bar only)", got)
	}
	if !strings.Contains(bar, `<a href="#top">↑ 先頭や</a>`) {
		t.Fatal("floating bar should link back to the top of the page")
	}
	// #top ターゲットはちょうど1つだけあるで。バーが #resN ジャンプを
	// 壊すような重複レス id を持ち込むこともあらへんのや。
	if got := strings.Count(body, `id="top"`); got != 1 {
		t.Fatalf(`id="top" occurrences = %d, want 1`, got)
	}
	for _, id := range []string{"res1", "res2", "res3", "res4", "res5"} {
		if got := strings.Count(body, `id="`+id+`"`); got != 1 {
			t.Fatalf("id=%q occurrences = %d, want 1 (no duplicates from the bar)", id, got)
		}
	}
}

// バーはトップレベル画面のタブバーみたいにレイアウトされとるで：
// 全リンクが等幅セグメントで、出とるセグメント同士で全幅を
// 分け合うから、横スクロールに残るもんはあらへんのや。
// （バーは昔スクロールしとって、端のリンクの auto マージンで中央寄せして、
// 一番左のリンクがスクロール領域の中に残るようにしとったんや。セグメント
// レイアウトは、全リンクを構造的に収めることで、その仕掛けを
// 要らんようにしとる。）フォントサイズはタブバーと同じ
// 0.92rem 固定や（上部統一 §2.4.7 D-11 (a)）：昔の
// clamp(0.5rem, 2.2vw, 0.9rem)（ビューポートで伸縮）は
// タブバーと揃えるために置き換えた。
func TestFloatingBarTabStyleSegments(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)

	// セグメント構造や：等分、ゼロまで縮小可能、
	// 中央寄せラベル、極細の区切り線 — タブバーの形やで。
	// フォントサイズの期待値は clamp(...) から 0.92rem に更新した
	// （上部統一 §2.4.7・§4.2：フロートバーをタブバーに揃えるため）。
	for _, marker := range []string{
		"nav.floatbar a { flex: 1 1 0; min-width: 0;",
		"nav.floatbar a + a { border-left: 1px solid var(--line); }",
		"font-size: 0.92rem",
	} {
		if !strings.Contains(body, marker) {
			t.Fatalf("floating bar should be laid out as tab-style segments (missing %q)", marker)
		}
	}
	// スクロール＆中央寄せの仕掛けはもうあらへんのや。
	barRule := body[strings.Index(body, "nav.floatbar {"):]
	barRule = barRule[:strings.Index(barRule, "}")]
	if strings.Contains(barRule, "overflow-x") {
		t.Fatal("floating bar must not scroll horizontally; the segments fit the width instead")
	}
	if strings.Contains(body, "nav.floatbar a:first-child") || strings.Contains(body, "nav.floatbar a:last-child") {
		t.Fatal("floating bar should not carry the old auto-margin centering rules for its edge links")
	}
}

// barAnchors はフローティングバー自身のマークアップを返すで。バーの
// 閉じタグで切っとるから、そのあとのスクリプトがアンカー数に
// 混ざり込むことはあらへんのや。
func barAnchors(t *testing.T, body string) string {
	t.Helper()
	bar := floatbarSection(t, body)
	end := strings.Index(bar, "</nav>")
	if end < 0 {
		t.Fatal("floating bar should be a closed nav element")
	}
	return bar[:end]
}

// セグメントは、ページが実際に持つリンクに合わせて再配分されるんや：
// 同じ静的セグメント CSS が、4リンクのバー（一覧、
// トグル、先頭、末尾）にも、未読の隣が1つある5リンクのバーにも、
// 書き込みや・次スレ立てのリンクがある6リンクのバーにも使えるで —
// 件数ごとのルールはあらへんし、全リンクがバーの中に残るんや。
func TestFloatingBarSegmentsRedistribute(t *testing.T) {
	count := func(t *testing.T, body string, want int, labels ...string) {
		t.Helper()
		bar := barAnchors(t, body)
		if got := strings.Count(bar, "<a href="); got != want {
			t.Fatalf("floating bar anchors = %d, want %d; bar = %s", got, want, bar)
		}
		for _, label := range labels {
			if !strings.Contains(bar, label) {
				t.Fatalf("floating bar should contain %q; bar = %s", label, bar)
			}
		}
	}

	// リンク4つや：素の seed スレやで。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)
	count(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL), 4,
		"← 一覧やで", "ツリー表示やで", "↑ 先頭や", "↓ 末尾や")

	// リンク5つや：スレ B に次の未読セグメントが付くで。
	st2 := openAppTestStore(t)
	t.Cleanup(func() { _ = st2.Close() })
	srv2 := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st2)
	srv2.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv2)
	count(t, openThread(t, srv2, neighborThreadB), 5,
		"← 一覧やで", "ツリー表示やで", "次の未読や →", "↑ 先頭や", "↓ 末尾や")

	// もう一方のリンク6つや：書き込み可能なスレには、代わりに
	// 書き込みや・次スレ立てセグメントが付くんや。
	srv3, _ := newPostingServer(t, &stubPoster{})
	count(t, getThreadView(t, srv3, "/thread?url="+url.QueryEscape(postableThreadURL)), 6,
		"← 一覧やで", "ツリー表示やで", "書き込みや", "次スレや", "↑ 先頭や", "↓ 末尾や")
}

// スマホでは、バーはページを開いた直後は欠けとって、読んだ人が
// スクロールして初めて出てきとったんや：バー自身の backdrop-filter が
// バーを backdrop サンプリングレイヤーに乗せて、モバイルブラウザ
// （特に iOS Safari）が fixed 要素を、スクロールで再描画が強制されるまで
// 描けへんかったからや。せやからバーは backdrop-filter なしで出荷されて、
// translateZ(0) 変換を持っとるんや。それで自前の合成レイヤーが手に入って、
// 最初の fragment/script ジャンプを跨いでビューポートに追随するで。
// バー自身への変換は、バー自身の fixed 配置を邪魔せえへんのや（邪魔するのは
// 祖先の変換だけや）。バーには fixed の
// 子孫もあらへんのや。
func TestFloatingBarMobilePaintShape(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	barRule := body[strings.Index(body, "nav.floatbar {"):]
	barRule = barRule[:strings.Index(barRule, "}")]
	if strings.Contains(barRule, "backdrop-filter") {
		t.Fatal("floating bar must not use backdrop-filter (mobile browsers leave a fixed bar unpainted until the first scroll)")
	}
	if !strings.Contains(barRule, "transform: translateZ(0)") {
		t.Fatal("floating bar should sit on its own composited layer (transform: translateZ(0)) so it repaints with the viewport after the initial jump")
	}
	if !strings.Contains(barRule, "position: fixed") || !strings.Contains(barRule, "bottom: 0") {
		t.Fatal("floating bar should stay fixed to the bottom of the viewport")
	}
}

// バーはレスリストの末尾（最新レス側）へもリンクするで。先頭へ戻る
// リンクとペアや。#bottom ターゲットは最後のレスのあとにあって、
// ちょうど1つだけ存在して、両モードとも同じリンクを
// 描くんや。
func TestHandleThreadViewFloatingBarBottomLink(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	for _, path := range []string{
		"/thread?url=" + viewerThreadURL,
		"/thread?url=" + viewerThreadURL + "&view=tree",
	} {
		body := getThreadView(t, srv, path)
		bar := floatbarSection(t, body)
		if !strings.Contains(bar, `<a href="#bottom">↓ 末尾や</a>`) {
			t.Fatalf("%s: floating bar should link to the bottom of the post list; bar = %s", path, bar)
		}
		if !strings.Contains(bar, `<a href="#top">↑ 先頭や</a>`) {
			t.Fatalf("%s: floating bar should keep the back-to-top link next to the bottom link", path)
		}
		if got := strings.Count(body, `id="bottom"`); got != 1 {
			t.Fatalf("%s: id=\"bottom\" occurrences = %d, want 1", path, got)
		}
		bottomIdx := strings.Index(body, `id="bottom"`)
		lastPostIdx := strings.LastIndex(body, `id="res`)
		if lastPostIdx < 0 || bottomIdx < lastPostIdx {
			t.Fatalf("%s: the #bottom target should come after the last post", path)
		}
	}
}

// レスリストの下に座っとったページ内ナビゲーション — prev/next 未読
// リンクの2つ目のコピーと、#bottom アンカーを運ぶ一覧/書き込みナビ — は
// もうあらへんのや：常時表示のフローティングバーがそのジャンプを
// カバーしとるから、ページの末尾に今あるのは、バーの「↓ 末尾や」リンクが
// ターゲットにする #bottom マーカーだけやで。
// タイトル見出しとバー自身は変わっとらんのや。両方の
// 表示モードで一緒やで。
func TestHandleThreadViewNoBottomNav(t *testing.T) {
	// tail は最後のレスから <main> の終わりまでのマークアップを返すで：
	// 撤去されたナビゲーションが昔描かれとった場所や。
	tail := func(t *testing.T, body string) string {
		t.Helper()
		last := strings.LastIndex(body, "</article>")
		if last < 0 {
			t.Fatal("page should render posts")
		}
		end := strings.Index(body[last:], "</main>")
		if end < 0 {
			t.Fatal("page should close <main> after the posts")
		}
		return body[last : last+end]
	}
	assertTail := func(t *testing.T, path, body string) {
		t.Helper()
		tl := tail(t, body)
		for _, gone := range []string{`<nav`, "未読スレ", "お気に入り一覧", "書き込み", "/threads/post"} {
			if strings.Contains(tl, gone) {
				t.Fatalf("%s: tail should carry no inline navigation (found %q); tail = %s", path, gone, tl)
			}
		}
		if !strings.Contains(tl, `<span id="bottom"></span>`) {
			t.Fatalf("%s: tail should keep the #bottom marker for the floating bar; tail = %s", path, tl)
		}
		// タイトル見出しとフローティングバーは前と同じく描かれるで。
		if !strings.Contains(body, `<h1 id="top">`) || !strings.Contains(body, `<nav class="floatbar">`) {
			t.Fatalf("%s: title heading and floating bar should still render", path)
		}
	}

	// 未読の隣がある時や：レスの上に座っとったページ内隣接ナビは、
	// ヘッダーと一緒に消えたんや — ページにはバーの外に一覧/隣接
	// ナビゲーションはあらへんし、隣にはバーのリンク経由でしか
	// 辿り着けへんのや。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv)
	for _, path := range []string{
		"/thread?url=" + neighborThreadB,
		"/thread?url=" + neighborThreadB + "&view=tree",
	} {
		body := getThreadView(t, srv, path)
		assertTail(t, path, body)
		if strings.Contains(body, "次の未読スレ") || strings.Contains(body, "← お気に入り一覧") {
			t.Fatalf("%s: page should carry no inline list/neighbor navigation outside the bar", path)
		}
		if bar := floatbarSection(t, body); !strings.Contains(bar, "次の未読や →") {
			t.Fatalf("%s: floating bar should keep the next-unread link", path)
		}
	}

	// 書き込み有効時（撤去されたナビに書き込みリンクがあったはずの時）や：
	// 末尾は両モードとも素のままやで。
	srv2, _ := newPostingServer(t, &stubPoster{})
	for _, path := range []string{
		"/thread?url=" + url.QueryEscape(postableThreadURL),
		"/thread?url=" + url.QueryEscape(postableThreadURL) + "&view=tree",
	} {
		assertTail(t, path, getThreadView(t, srv2, path))
	}
}

// モバイル描画修正の第2ラウンドや：backdrop-filter を外してバーの
// レイヤーを昇格させた（第1ラウンド）だけでは iPhone では足らんかったんや —
// iOS WebKit（Chrome 含む）は、読んだ人がスクロールするまで、最初のジャンプの
// あとも fixed バーを未描画のままにしとった。そのスクロールが再描画の
// トリガーやったんや。せやからページは小さいスクリプトを出荷するで。
// 読み込みが落ち着いたらそのトリガーを供給するやつや：derived-jump
// スクリプトがあるなしに関係なく動くで（ブラウザによる fragment
// ジャンプにも要るからな）。バーのあとに座って、その DOMContentLoaded
// リスナーはジャンプスクリプトのやつのあとに登録されるんや。バーの
// 合成レイヤーを、変換を等価な綴りに切り替えてレイアウトを読むことで
// ちょんと押すんや。
// visualViewport の resize フックは、バーの下でブラウザツールバーが
// 伸び縮みするのをカバーするんや。
func TestFloatingBarRepaintScriptShape(t *testing.T) {
	markers := []string{
		`document.querySelector('nav.floatbar')`,
		"requestAnimationFrame",
		"translate3d(0, 0, 0)",
		"bar.style.transform = ''",
		"window.addEventListener('load', repaint)",
		"window.addEventListener('pageshow', repaint)",
		"window.visualViewport",
		"addEventListener('resize', repaint)",
	}
	assertShape := func(t *testing.T, body string) {
		t.Helper()
		if got := strings.Count(body, "document.querySelector('nav.floatbar')"); got != 1 {
			t.Fatalf("repaint script occurrences = %d, want exactly 1", got)
		}
		for _, marker := range markers {
			if !strings.Contains(body, marker) {
				t.Fatalf("page should ship the float bar repaint nudge (missing %q)", marker)
			}
		}
		// スクリプトは、探すバーのあとに来なあかんのや。
		if strings.Index(body, "document.querySelector('nav.floatbar')") < strings.Index(body, `<nav class="floatbar">`) {
			t.Fatal("repaint script should be placed after the floating bar markup")
		}
	}

	// derived ジャンプがある時（seed スレには未読レスがあるから、
	// head ジャンプスクリプトも描かれるんや）：両方のスクリプトが出荷されるで。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)
	assertShape(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL))
	assertShape(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree"))

	// 初回オープン（derived ジャンプなし、head スクリプトなし）や：ちょん押しは
	// それでも出荷されるで。ブラウザ自身の fragment ジャンプでバーが
	// 同じように取り残されることがあるからな。
	st2 := openAppTestStore(t)
	t.Cleanup(func() { _ = st2.Close() })
	srv2 := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st2)
	srv2.dat = stubDatFetcher{result: sampleDatResult()}
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: viewerThreadURL, Title: "viewer thread", Read: 0, Now: 0, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := srv2.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	assertShape(t, getThreadView(t, srv2, "/thread?url="+viewerThreadURL))
}

// バーには書き込みやリンクも載っとるで。前と同じ条件や
// （書き込みモジュール有効 AND スレ URL が
// 書き込み可能な形や）。バーのコピーが今はページで唯一の
// 書き込みリンクや。ヘッダーナビが消えたからな。書き込みが
// 無効な時、または URL の形が書き込み可能やないスレでは、バーは
// — ページの残りと同じく — 書き込みリンクを出さへんのや。
// バーの他のリンクはどっちでも影響あらへんのや。
func TestHandleThreadViewFloatingBarPostLink(t *testing.T) {
	wantAnchor := `<a href="/threads/post?url=` + url.QueryEscape(postableThreadURL) + `">書き込みや</a>`

	// 有効 + 書き込み可能や：バーは書き込みフォームへリンクするで。
	// 両方の表示モードで、いつものリンクと一緒にな。
	srv, _ := newPostingServer(t, &stubPoster{})
	for _, path := range []string{
		"/thread?url=" + url.QueryEscape(postableThreadURL),
		"/thread?url=" + url.QueryEscape(postableThreadURL) + "&view=tree",
	} {
		body := getThreadView(t, srv, path)
		bar := floatbarSection(t, body)
		if !strings.Contains(bar, wantAnchor) {
			t.Fatalf("%s: floating bar should carry the post link; bar = %s", path, bar)
		}
		for _, keep := range []string{`<a href="/">← 一覧やで</a>`, `<a href="#top">↑ 先頭や</a>`, `<a href="#bottom">↓ 末尾や</a>`} {
			if !strings.Contains(bar, keep) {
				t.Fatalf("%s: floating bar should keep %s next to the post link; bar = %s", path, keep, bar)
			}
		}
		// フローティングバーのコピーがページで唯一のやつや。
		if got := strings.Count(body, wantAnchor); got != 1 {
			t.Fatalf("%s: post link anchors = %d, want 1 (floating bar only)", path, got)
		}
	}

	// 無効や：バーのどこにも書き込みリンクはあらへんのや。
	srv.setPosterForTest(nil)
	bar := floatbarSection(t, getThreadView(t, srv, "/thread?url="+url.QueryEscape(postableThreadURL)))
	if strings.Contains(bar, "書き込み") || strings.Contains(bar, "/threads/post") {
		t.Fatalf("floating bar must not offer posting when the module is disabled; bar = %s", bar)
	}

	// 有効やけどスレ URL が書き込み可能な形やない時
	// （共有 viewer フィクスチャの短いキーや）：バーのリンクはあらへんのや。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv2 := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv2.dat = stubDatFetcher{result: sampleDatResult()}
	srv2.setPosterForTest(&stubPoster{})
	seedViewerThread(t, srv2)
	bar = floatbarSection(t, getThreadView(t, srv2, "/thread?url="+viewerThreadURL))
	if strings.Contains(bar, "書き込み") || strings.Contains(bar, "/threads/post") {
		t.Fatalf("floating bar must not offer posting for a non-postable thread URL; bar = %s", bar)
	}
}

// ツリーモードでは、バーは代わりに通常表示やでへトグルで戻るんや。
func TestHandleThreadViewFloatingBarTreeMode(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")
	bar := floatbarSection(t, body)

	if !strings.Contains(bar, "通常表示") {
		t.Fatal("floating bar in tree view should link back to the normal view")
	}
	if strings.Contains(bar, "view=tree") {
		t.Fatal("floating bar in tree view must not link to the tree view")
	}
	if !strings.Contains(bar, `<a href="/">← 一覧やで</a>`) || !strings.Contains(bar, `<a href="#top">↑ 先頭や</a>`) {
		t.Fatal("floating bar in tree view should keep the list and top links")
	}
}

// バーは prev/next 未読リンクを運ぶで。素のスレ href で、
// 短縮ラベル付きで、未読の隣がある側にだけ
// 出るんや。
func TestHandleThreadViewFloatingBarUnreadLinks(t *testing.T) {
	newSrv := func(t *testing.T) *Server {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		seedNeighborThreads(t, srv)
		return srv
	}

	// B を開くで：バーには次の未読リンク（C へ）だけや。その
	// リンクは素のスレリンクや：表示モードはユーザーごとに1つだけの設定で、
	// 行き先のスレがそれに従うんや。
	bar := floatbarSection(t, openThread(t, newSrv(t), neighborThreadB))
	wantNext := `<a href="/thread?url=` + url.QueryEscape(neighborThreadC) + `" title="thread C">次の未読や →</a>`
	if !strings.Contains(bar, wantNext) {
		t.Fatalf("bar should link next to unread thread C with the plain thread href; bar = %s", bar)
	}
	if strings.Contains(bar, "前の未読") {
		t.Fatal("bar for B should have no previous-unread link (A is fully read)")
	}

	// C を開くで：バーには前の未読リンク（B へ）だけや。
	bar = floatbarSection(t, openThread(t, newSrv(t), neighborThreadC))
	wantPrev := `<a href="/thread?url=` + url.QueryEscape(neighborThreadB) + `" title="thread B">← 前の未読や</a>`
	if !strings.Contains(bar, wantPrev) {
		t.Fatalf("bar should link back to unread thread B with the plain thread href; bar = %s", bar)
	}
	if strings.Contains(bar, "次の未読") {
		t.Fatal("bar for C should have no next-unread link")
	}
}

// iOS WebKit で #bottom へのフラグメントジャンプが効かない場合があるため、
// フロートバーの「↑ 先頭や」「↓ 末尾や」はクリック時に JS で文書先頭・末尾へ
// 即時スクロールするで。従来の #top / #bottom マーカーと href はそのまま維持する。
func TestFloatingBarTopBottomScrollScript(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	for _, path := range []string{
		"/thread?url=" + viewerThreadURL,
		"/thread?url=" + viewerThreadURL + "&view=tree",
	} {
		body := getThreadView(t, srv, path)
		for _, marker := range []string{
			`bar.addEventListener('click',`,
			`a[href="#top"], a[href="#bottom"]`,
			`event.preventDefault();`,
			`window.scrollTo(0, 0);`,
			`doc.scrollHeight`,
			`window.scrollTo(0, maxY);`,
			`<a href="#top">↑ 先頭や</a>`,
			`<a href="#bottom">↓ 末尾や</a>`,
			`<h1 id="top">`,
			`<span id="bottom"></span>`,
		} {
			if !strings.Contains(body, marker) {
				t.Errorf("%s: viewer HTML missing %q", path, marker)
			}
		}
		if strings.Contains(body, "behavior: 'smooth'") || strings.Contains(body, `behavior: "smooth"`) {
			t.Errorf("%s: top/bottom scroll must jump immediately without smooth behavior", path)
		}
	}
}
