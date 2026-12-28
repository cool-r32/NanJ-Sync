package app

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/syncxml"
)

// floatbarSection は描画されたフローティングバーのマークアップを返す（バーの
// 開始タグからページ末尾まで）。そのためテストは、ページの残りではなく
// バー自身のリンクについて検証できる。
func floatbarSection(t *testing.T, body string) string {
	t.Helper()
	idx := strings.Index(body, `<nav class="floatbar">`)
	if idx < 0 {
		t.Fatal("page should render the floating nav bar")
	}
	return body[idx:]
}

// フローティングバーは通常表示で描かれる。モードトグル、
// 一覧へ戻るリンク、先頭へ戻るリンク付き。バーはページで
// 唯一のナビゲーションである（ヘッダーナビは廃止済み）。そのため各リンクは
// ページにちょうど1回だけ出る。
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
	// バーのトグルはこれだけ：ページにちょうど1回だけ出て、
	// 他のどこにも出ない。
	if got := strings.Count(body, "view=tree"); got != 1 {
		t.Fatalf("tree toggle links = %d, want 1 (floating bar only)", got)
	}
	if !strings.Contains(bar, `<a href="#top">↑ 先頭や</a>`) {
		t.Fatal("floating bar should link back to the top of the page")
	}
	// #top ターゲットはちょうど1つだけ存在する。バーが #resN ジャンプを
	// 壊すような重複レス id を持ち込むこともない。
	if got := strings.Count(body, `id="top"`); got != 1 {
		t.Fatalf(`id="top" occurrences = %d, want 1`, got)
	}
	for _, id := range []string{"res1", "res2", "res3", "res4", "res5"} {
		if got := strings.Count(body, `id="`+id+`"`); got != 1 {
			t.Fatalf("id=%q occurrences = %d, want 1 (no duplicates from the bar)", id, got)
		}
	}
}

// バーはトップレベル画面のタブバーと同様にレイアウトされている：
// 全リンクが等幅セグメントで、表示中のセグメント同士で全幅を
// 分け合うため、横スクロールにはみ出すものはない。
// （バーは以前スクロールしており、端のリンクの auto マージンで中央寄せして、
// 一番左のリンクがスクロール領域の中に残るようにしていた。セグメント
// レイアウトは、全リンクを構造的に収めることで、その仕掛けを
// 不要にしている。）フォントサイズはタブバーと同じ
// 0.92rem 固定（上部統一 §2.4.7 D-11 (a)）：以前の
// clamp(0.5rem, 2.2vw, 0.9rem)（ビューポートで伸縮）は
// タブバーと揃えるために置き換えた。
func TestFloatingBarTabStyleSegments(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)

	// セグメント構造：等分、ゼロまで縮小可能、
	// 中央寄せラベル、極細の区切り線 — タブバーの形。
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
	// スクロール＆中央寄せの仕掛けはもうない。
	barRule := body[strings.Index(body, "nav.floatbar {"):]
	barRule = barRule[:strings.Index(barRule, "}")]
	if strings.Contains(barRule, "overflow-x") {
		t.Fatal("floating bar must not scroll horizontally; the segments fit the width instead")
	}
	if strings.Contains(body, "nav.floatbar a:first-child") || strings.Contains(body, "nav.floatbar a:last-child") {
		t.Fatal("floating bar should not carry the old auto-margin centering rules for its edge links")
	}
}

// barAnchors はフローティングバー自身のマークアップを返す。バーの
// 閉じタグで切っているため、その後のスクリプトがアンカー数に
// 混ざり込むことはない。
func barAnchors(t *testing.T, body string) string {
	t.Helper()
	bar := floatbarSection(t, body)
	end := strings.Index(bar, "</nav>")
	if end < 0 {
		t.Fatal("floating bar should be a closed nav element")
	}
	return bar[:end]
}

// セグメントは、ページが実際に持つリンクに合わせて再配分される：
// 同じ静的セグメント CSS が、4リンクのバー（一覧、
// トグル、先頭、末尾）にも、未読の隣が1つある5リンクのバーにも、
// 書き込み・次スレ立てのリンクがある6リンクのバーにも使える —
// 件数ごとのルールはなく、全リンクがバーの中に収まる。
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

	// リンク4つ：素の seed スレ。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)
	count(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL), 4,
		"← 一覧やで", "ツリー表示やで", "↑ 先頭や", "↓ 末尾や")

	// リンク5つ：スレ B に次の未読セグメントが付く。
	st2 := openAppTestStore(t)
	t.Cleanup(func() { _ = st2.Close() })
	srv2 := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st2)
	srv2.dat = stubDatFetcher{result: sampleDatResult()}
	seedNeighborThreads(t, srv2)
	count(t, openThread(t, srv2, neighborThreadB), 5,
		"← 一覧やで", "ツリー表示やで", "次の未読や →", "↑ 先頭や", "↓ 末尾や")

	// もう一方のリンク6つ：書き込み可能なスレには、代わりに
	// 書き込み・次スレ立てセグメントが付く。
	srv3, _ := newPostingServer(t, &stubPoster{})
	count(t, getThreadView(t, srv3, "/thread?url="+url.QueryEscape(postableThreadURL)), 6,
		"← 一覧やで", "ツリー表示やで", "書き込みや", "次スレや", "↑ 先頭や", "↓ 末尾や")
}

// スマホでは、バーはページを開いた直後は欠けており、読者が
// スクロールして初めて出ていた：バー自身の backdrop-filter が
// バーを backdrop サンプリングレイヤーに乗せ、モバイルブラウザ
// （特に iOS Safari）が fixed 要素を、スクロールで再描画が強制されるまで
// 描画しなかったため。そのためバーは backdrop-filter なしで提供し、
// translateZ(0) 変換を持たせている。これにより自前の合成レイヤーが確保され、
// 最初の fragment/script ジャンプを跨いでビューポートに追随する。
// バー自身への変換は、バー自身の fixed 配置を妨げない（妨げるのは
// 祖先の変換だけ）。バーには fixed の
// 子孫もない。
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

// バーはレスリストの末尾（最新レス側）へもリンクする。先頭へ戻る
// リンクとペアになっている。#bottom ターゲットは最後のレスの後にあり、
// ちょうど1つだけ存在し、両モードとも同じリンクを
// 描く。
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

// レスリストの下にあったページ内ナビゲーション — prev/next 未読
// リンクの2つ目のコピーと、#bottom アンカーを運ぶ一覧/書き込みナビ — は
// もうない：常時表示のフローティングバーがそのジャンプを
// カバーしているため、ページの末尾に今あるのは、バーの「↓ 末尾や」リンクが
// ターゲットにする #bottom マーカーだけである。
// タイトル見出しとバー自身は変わっていない。両方の
// 表示モードで共通。
func TestHandleThreadViewNoBottomNav(t *testing.T) {
	// tail は最後のレスから <main> の終わりまでのマークアップを返す：
	// 撤去されたナビゲーションが以前描かれていた場所。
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
		// タイトル見出しとフローティングバーは従来どおり描かれる。
		if !strings.Contains(body, `<h1 id="top">`) || !strings.Contains(body, `<nav class="floatbar">`) {
			t.Fatalf("%s: title heading and floating bar should still render", path)
		}
	}

	// 未読の隣がある時：レスの上にあったページ内隣接ナビは、
	// ヘッダーと一緒に消えた — ページにはバーの外に一覧/隣接
	// ナビゲーションはなく、隣にはバーのリンク経由でしか
	// 辿り着けない。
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

	// 書き込み有効時（撤去されたナビに書き込みリンクがあったはずの時）：
	// 末尾は両モードとも素のまま。
	srv2, _ := newPostingServer(t, &stubPoster{})
	for _, path := range []string{
		"/thread?url=" + url.QueryEscape(postableThreadURL),
		"/thread?url=" + url.QueryEscape(postableThreadURL) + "&view=tree",
	} {
		assertTail(t, path, getThreadView(t, srv2, path))
	}
}

// モバイル描画修正の第2ラウンド：backdrop-filter を外してバーの
// レイヤーを昇格させた（第1ラウンド）だけでは iPhone では足りなかった —
// iOS WebKit（Chrome 含む）は、読者がスクロールするまで、最初のジャンプの
// 後も fixed バーを未描画のままにしていた。そのスクロールが再描画の
// トリガーになっていた。そのためページは小さいスクリプトを配信し、
// 読み込みが落ち着いたらそのトリガーを供給する：derived-jump
// スクリプトの有無に関係なく動く（ブラウザによる fragment
// ジャンプにも必要なため）。バーの後に配置し、その DOMContentLoaded
// リスナーはジャンプスクリプトのものの後に登録される。バーの
// 合成レイヤーを、変換を等価な表記に切り替えてレイアウトを読むことで
// 再描画させる。
// visualViewport の resize フックは、バーの下でブラウザツールバーが
// 伸縮するのをカバーする。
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
		// スクリプトは、対象とするバーの後に来なければならない。
		if strings.Index(body, "document.querySelector('nav.floatbar')") < strings.Index(body, `<nav class="floatbar">`) {
			t.Fatal("repaint script should be placed after the floating bar markup")
		}
	}

	// derived ジャンプがある時（seed スレには未読レスがあるため、
	// head ジャンプスクリプトも描かれる）：両方のスクリプトが配信される。
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)
	assertShape(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL))
	assertShape(t, getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree"))

	// 初回オープン（derived ジャンプなし、head スクリプトなし）：再描画トリガーは
	// それでも配信される。ブラウザ自身の fragment ジャンプでバーが
	// 同じように取り残されることがあるため。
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

// バーには書き込みリンクも載っている。以前と同じ条件
// （書き込みモジュール有効 AND スレ URL が
// 書き込み可能な形式）。バーのコピーが今はページで唯一の
// 書き込みリンクである（ヘッダーナビが消えたため）。書き込みが
// 無効な時、または URL の形式が書き込み可能でないスレでは、バーは
// — ページの残りと同様 — 書き込みリンクを出さない。
// バーの他のリンクはどちらの場合も影響を受けない。
func TestHandleThreadViewFloatingBarPostLink(t *testing.T) {
	wantAnchor := `<a href="/threads/post?url=` + url.QueryEscape(postableThreadURL) + `">書き込みや</a>`

	// 有効 + 書き込み可能：バーは書き込みフォームへリンクする。
	// 両方の表示モードで、通常のリンクと並ぶ。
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
		// フローティングバーのコピーがページで唯一のリンク。
		if got := strings.Count(body, wantAnchor); got != 1 {
			t.Fatalf("%s: post link anchors = %d, want 1 (floating bar only)", path, got)
		}
	}

	// 無効：バーのどこにも書き込みリンクはない。
	srv.setPosterForTest(nil)
	bar := floatbarSection(t, getThreadView(t, srv, "/thread?url="+url.QueryEscape(postableThreadURL)))
	if strings.Contains(bar, "書き込み") || strings.Contains(bar, "/threads/post") {
		t.Fatalf("floating bar must not offer posting when the module is disabled; bar = %s", bar)
	}

	// 有効だがスレ URL が書き込み可能な形式でない時
	// （共有 viewer フィクスチャの短いキー）：バーのリンクはない。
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

// ツリーモードでは、バーは代わりに通常表示へトグルで戻る。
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

// バーは prev/next 未読リンクを運ぶ。素のスレ href で、
// 短縮ラベル付きで、未読の隣がある側にだけ
// 出る。
func TestHandleThreadViewFloatingBarUnreadLinks(t *testing.T) {
	newSrv := func(t *testing.T) *Server {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		seedNeighborThreads(t, srv)
		return srv
	}

	// B を開く：バーには次の未読リンク（C へ）だけが出る。その
	// リンクは素のスレリンク：表示モードはユーザーごとに1つだけの設定で、
	// 行き先のスレがそれに従う。
	bar := floatbarSection(t, openThread(t, newSrv(t), neighborThreadB))
	wantNext := `<a href="/thread?url=` + url.QueryEscape(neighborThreadC) + `" title="thread C">次の未読や →</a>`
	if !strings.Contains(bar, wantNext) {
		t.Fatalf("bar should link next to unread thread C with the plain thread href; bar = %s", bar)
	}
	if strings.Contains(bar, "前の未読") {
		t.Fatal("bar for B should have no previous-unread link (A is fully read)")
	}

	// C を開く：バーには前の未読リンク（B へ）だけが出る。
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
// 即時スクロールする。従来の #top / #bottom マーカーと href はそのまま維持する。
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
