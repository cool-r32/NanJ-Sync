package app

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// 未読の合計を取り直して変わっとったら描き直すスクリプトが
// 一覧のページに入っとるんや（未読表示だけやのうて通常の一覧も）。
// 開くたびに走る (戻る/進むの検出に頼らへん — iOS Chrome では
// navigation.type が back_forward にならへんことがあって、検出式やと
// 取り直しが走らへんかった)。通常の開き方でも走るけど、変わって
// へんかったら何もせえへん (チラつき無し)。編集中はリロードせえへん。
func TestUnreadPageRechecksTotalOnEveryLoad(t *testing.T) {
	srv := newTabBarTestServer(t)

	_, _, body := doGet(t, srv, "/?unread=1", srv.handleAdminPage)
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
	// 再確認スクリプトは通常のスレ一覧にも入っとるで
	// (一覧にも同じ「戻ったときの未読数の古さ」があるからな)。
	_, _, listBody := doGet(t, srv, "/", srv.handleAdminPage)
	if !strings.Contains(listBody, `data-total-unread="12"`) {
		t.Errorf("admin page should carry the total in a data attribute, got a page without it")
	}
	for _, want := range []string{
		"window.fetch(window.location.href",
		"window.location.reload()",
		"edit-mode", // 編集中はリロードせえへんガード
	} {
		if !strings.Contains(listBody, want) {
			t.Errorf("admin page missing the recheck %q", want)
		}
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

	_, _, body := doGet(t, srv, "/?unread=1", srv.handleAdminPage)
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
	code, header, body := doGet(t, srv, "/?unread=1", srv.handleAdminPage)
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
	_, _, body = doGet(t, srv, "/?unread=1", srv.handleAdminPage)
	if !strings.Contains(body, "未読のスレあらへんわ") {
		t.Fatalf("after beacon: unread page should be empty, still lists the thread")
	}
}

// 未読表示でもスレ一覧と完全に同じ画面や：ヒーロー・新着チェック
// ボタン・DAT落ちチェックボックス・同期ログの表が出るで。
// 見出しとタイトルと空メッセージだけは未読表示のまま残る
// （決定済み、案B）。
func TestUnreadModeHasFullHeroAndSyncLogs(t *testing.T) {
	srv := newTabBarTestServer(t)
	srv.dat = stubDatFetcher{result: sampleDatResult()}

	_, _, body := doGet(t, srv, "/?unread=1", srv.handleAdminPage)
	for _, want := range []string{
		`class="hero"`,
		`<h1>未読やで</h1>`,
		`name="show_archived"`,
		`新着チェックやで`,
		`最近の同期やで`, // seed は ReplaceSnapshot 経由で同期ログを作る
		`name="return_to" value="/?unread=1"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("unread mode missing %q", want)
		}
	}
	// 「最近の同期やで」の見出しはインラインで色を指定せえへん：
	// 灰テーマの h2 ルール（黒文字＋オレンジ左罫）が効くようにするためや。
	if strings.Contains(body, `color: var(--accent-strong);">最近の同期やで</h2>`) {
		t.Errorf("sync logs heading should not carry an inline accent color")
	}
	// 統合のときの編集ボタンだけのツールバーはもうあらへん。
	if strings.Contains(body, `class="toolbar"`) {
		t.Errorf("unread mode should not carry the old edit-only toolbar")
	}
	// 通常の一覧では戻り先が "/" や。
	_, _, list := doGet(t, srv, "/", srv.handleAdminPage)
	if !strings.Contains(list, `name="return_to" value="/"`) {
		t.Errorf("admin page should carry return_to /")
	}
}
