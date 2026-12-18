package app

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// 未読の合計を取り直して変わっとったら描き直すスクリプトが
// 未読ページに入っとるんや。開くたびに走る (戻る/進むの検出に
// 頼らへん — iOS Chrome では navigation.type が back_forward
// にならへんことがあって、検出式やと取り直しが走らへんかった)。
// 通常の開き方でも走るけど、変わってへんかったら何もせえへん
// (チラつき無し)。
func TestUnreadPageRechecksTotalOnEveryLoad(t *testing.T) {
	srv := newTabBarTestServer(t)

	_, _, body := doGet(t, srv, "/unread", srv.handleUnreadPage)
	if !strings.Contains(body, `data-total-unread="12"`) {
		t.Errorf("unread page should carry the total in a data attribute, got a page without it")
	}
	for _, want := range []string{
		"setTimeout",           // ビーコンが届くのを少し待つ
		"800",                  // 待ち時間
		"1500", "3000", "5000", // 遅いビーコン向けの取り直し
		"cache: 'no-store'",     // 取り直しはキャッシュを読まへん
		"pageshow", "persisted", // 戻る/進むキャッシュからの復元時も
		"window.fetch(window.location.href", // 合計を取り直す
		`data-total-unread="(\d+)"`,         // 取り直した合計との比較
		"window.location.reload()",          // 変わっとったら描き直す
	} {
		if !strings.Contains(body, want) {
			t.Errorf("unread page missing the recheck %q", want)
		}
	}
	// 戻る/進むの検出に頼ったらあかん: iOS Chrome (WKWebView)
	// では navigation.type が back_forward にならへんことがある。
	if strings.Contains(body, "back_forward") {
		t.Errorf("unread page must not depend on back_forward detection")
	}
}

// ツリー表示の既読は pagehide のビーコンで届く非同期報告やから、
// 戻るボタンの再取得 (no-store) がビーコンより先に処理されたら、
// 取り直した未読数が古いままになる。no-store だけでは足らへん
// ことの確認や: ビーコン処理前は古い 3 件、処理後は空になる。
func TestUnreadStaleBeforeBeacon(t *testing.T) {
	srv := newViewedServer(t)
	seedViewedThread(t, srv, 2, 2, 5) // Read 2 / Count 5 / 未読 3
	srv.dat = stubDatFetcher{result: sampleDatResult()}

	_, _, body := doGet(t, srv, "/unread", srv.handleUnreadPage)
	if !strings.Contains(body, "未読は合計 3 件やで") {
		t.Fatalf("before reading: unread page should say 3, got a different total")
	}

	// ツリー表示で開く: 既読位置は進まへん (Count だけ更新)。
	getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&view=tree")
	if read, _, _ := viewedRecord(t, srv); read != 2 {
		t.Fatalf("tree view GET advanced Read to %d, want 2", read)
	}

	// 戻るボタンで /unread が再取得される (no-store) —
	// けどビーコンがまだ処理されとらんかったら、古い 3 件が出る。
	code, header, body := doGet(t, srv, "/unread", srv.handleUnreadPage)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if !strings.Contains(body, "未読は合計 3 件やで") {
		t.Fatalf("before beacon: unread page should still say 3 (stale render)")
	}

	// ビーコンが届く (pagehide の報告)。
	rec := postViewed(t, srv, "url="+url.QueryEscape(viewerThreadURL)+"&seen=5")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("beacon status = %d, want 204", rec.Code)
	}

	// ビーコン処理後の再取得は正しい: スレは未読一覧から消える。
	_, _, body = doGet(t, srv, "/unread", srv.handleUnreadPage)
	if !strings.Contains(body, "未読のスレあらへんわ") {
		t.Fatalf("after beacon: unread page should be empty, still lists the thread")
	}
}
