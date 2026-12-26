package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
)

// WishList 14: レス番号クリックで返信ポップアップが出る。ポップアップは
// 「返信」（>>N だけ）と「引用返信」（>>N + 参照レスの引用）の2択で、
// 書き込みフォーム (/threads/post) は reply=N / quote=1 を受け取る。

func replyDatResult() *dat.Result {
	posts := []dat.Post{
		{Number: 1, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:15:30 ID:xxxxxxxx", Body: "一行目"},
		{Number: 2, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:16:30 ID:xxxxxxxx", Body: "引用する行1<br>引用する行2 &amp; ほげ"},
		{Number: 3, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:17:30 ID:xxxxxxxx", Body: "&gt;&gt;1 への返信"},
		{Number: 4, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:18:30 ID:xxxxxxxx", Body: "body text"},
		{Number: 5, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:19:30 ID:xxxxxxxx", Body: "body text"},
	}
	return &dat.Result{
		Thread: &dat.Thread{Title: "viewer thread", Posts: posts},
		Source: dat.SourceDat,
	}
}

func postFormBody(t *testing.T, srv *Server, target string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.handlePost(rec, authedRequest(t, srv, http.MethodGet, target, nil))
	return rec.Code, rec.Body.String()
}

// 返信だけのとき、本文欄には >>N だけが入って、参照レスの本文は
// 入らへん。書き込みフォームの textarea はエスケープされるから、
// >> は &gt;&gt; で見るで。
func TestPostFormReplyPrefill(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})
	srv.dat = stubDatFetcher{result: replyDatResult()}

	code, body := postFormBody(t, srv, "/threads/post?url="+url.QueryEscape(postableThreadURL)+"&reply=2")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", code, body)
	}
	if !strings.Contains(body, "&gt;&gt;2") {
		t.Errorf("reply prefill should contain >>2: %s", body)
	}
	if strings.Contains(body, "引用する行") {
		t.Errorf("plain reply must not quote the referenced res: %s", body)
	}
}

// 引用返信のとき、本文欄には >>N に続いて参照レスの本文が
// "> " 付きで入る。DAT の <br> は改行に戻って、実体参照は
// ほどかれてからフォーム用にエスケープされ直すで。
func TestPostFormQuotePrefill(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})
	srv.dat = stubDatFetcher{result: replyDatResult()}

	code, body := postFormBody(t, srv, "/threads/post?url="+url.QueryEscape(postableThreadURL)+"&reply=2&quote=1")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", code, body)
	}
	for _, want := range []string{"&gt;&gt;2", "&gt; 引用する行1", "&gt; 引用する行2 &amp; ほげ"} {
		if !strings.Contains(body, want) {
			t.Errorf("quote prefill missing %q: %s", want, body)
		}
	}
}

// 範囲外のレス番号は受け付けへん：存在せえへん番号、0 以下、
// 数字やないもんは全部 400 や。フォームは描かれへん。
func TestPostFormReplyOutOfRangeRejected(t *testing.T) {
	srv, _ := newPostingServer(t, &stubPoster{})
	srv.dat = stubDatFetcher{result: replyDatResult()}

	for _, reply := range []string{"99", "0", "-1", "abc", "2.5"} {
		code, body := postFormBody(t, srv, "/threads/post?url="+url.QueryEscape(postableThreadURL)+"&reply="+reply)
		if code != http.StatusBadRequest {
			t.Errorf("reply=%s: status = %d, want 400: %s", reply, code, body)
		}
		if strings.Contains(body, "&gt;&gt;") {
			t.Errorf("reply=%s: rejected request must not prefill a reply", reply)
		}
	}
}

// 書き込みが有効なスレでは、通常表示もツリー表示もレス番号が
// クリックできるボタンになって、ポップアップ（返信 / 引用返信）
// がページに出る。ツリー表示の本文中の >>N リンクは今まで通り
// #resN へのジャンプのままで、ポップアップとは別もんや。
// （viewer フィクスチャのキー "100" は書き込み不可 URL やから、
// 書き込み可の postableThreadURL のスレで見るで）
func TestResNumbersClickableInBothViews(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	srv.setPosterForTest(&stubPoster{})
	seedPostingThread(t, srv)

	for _, path := range []string{
		"/thread?url=" + postableThreadURL,
		"/thread?url=" + postableThreadURL + "&view=tree",
	} {
		body := getThreadView(t, srv, path)
		if !strings.Contains(body, `<button type="button" class="num" data-res="3" data-ng-name="名無しさん" data-ng-id="xxxxxxxx" data-ng-watchoi="">3</button>`) {
			t.Errorf("%s: res number should be a clickable button with NG data: %s", path, body)
		}
		if strings.Contains(body, `<span class="num">3</span>`) {
			t.Errorf("%s: res number must not be a plain span when posting is on", path)
		}
		for _, want := range []string{`id="reply-popup"`, "返信", "引用返信"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: reply popup missing %q", path, want)
			}
		}
		// 本文中の >>N はジャンプリンクのままや（ポップアップ対象やない）。
		if !strings.Contains(body, `<a href="#res1">&gt;&gt;1</a>`) {
			t.Errorf("%s: body >>N link should still jump to #resN", path)
		}
	}
}

// 書き込みが無効なサーバーでは、返信リンクは出えへんけど
// スレ内 NG 追加ポップアップはそのまま使えるんや。
func TestResNumbersPlainWhenPostingDisabled(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	seedViewerThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	if !strings.Contains(body, `id="reply-popup-ng-form"`) {
		t.Errorf("NG popup form should remain available when posting is off")
	}
	if strings.Contains(body, `id="reply-popup-reply"`) || strings.Contains(body, `id="reply-popup-quote"`) {
		t.Errorf("reply/quote links must not appear when posting is off")
	}
}

// 返信ポップアップは狭い画面でもはみ出したらあかん: レス番号が
// 3桁やと中身が 350px を越えて、320px 幅のスマホでは
// nowrap のままやと両端が切れる。幅上限と折り返しで
// 2行になっても収まるようにするで。
func TestReplyPopupFitsNarrowScreens(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: treeDatResult()}
	srv.setPosterForTest(&stubPoster{})
	seedPostingThread(t, srv)

	body := getThreadView(t, srv, "/thread?url="+postableThreadURL)
	rule := body[strings.Index(body, ".reply-popup {"):]
	rule = rule[:strings.Index(rule, "}")]
	if strings.Contains(rule, "white-space: nowrap") {
		t.Errorf("reply popup must not force nowrap (clips on narrow screens)")
	}
	if strings.Contains(rule, "position: fixed") {
		t.Errorf("reply popup should flow directly below clicked post, not stay fixed: %s", rule)
	}
	for _, want := range []string{"max-width: 100%", "flex-wrap: wrap"} {
		if !strings.Contains(rule, want) {
			t.Errorf("reply popup rule missing %q: %s", want, rule)
		}
	}
	if !strings.Contains(body, `article.insertAdjacentElement('afterend', popup)`) {
		t.Errorf("reply popup script should move popup directly after clicked article.post")
	}
}
