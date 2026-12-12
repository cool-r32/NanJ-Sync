package dat

// 二周目レビューの追加分や（WishList バッチ）：実装のテーブルに
// 無かったヘッダ分解のエッジ形式と、メニュー URL 変更の失敗
// セマンティクスやで（WishList 04）。

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestSplitHeaderEdgeForms(t *testing.T) {
	cases := []struct {
		date    string
		id      string
		watchoi string
	}{
		{
			// 半角マーカーに全角 W サフィックスや。
			date:    "2026/12/03(木) 20:15:30.12 ﾜｯﾁｮｲＷ ab12-cd34",
			watchoi: "ab12-cd34",
		},
		{
			// W サフィックスが全く無いんや。
			date:    "2026/12/03(木) 20:15:30.12 ﾜｯﾁｮｲ ab12-cd34",
			watchoi: "ab12-cd34",
		},
		{
			// 3セグメントのワッチョイコードは丸ごと取られるで。
			date:    "2026/12/03(木) 20:15:30.12 ﾜｯﾁｮｲW ab12-cd34-ef56",
			watchoi: "ab12-cd34-ef56",
		},
		{
			// ID の前にワッチョイや：両方とも抽出されるで。
			date:    "2026/12/03(木) 20:15:30.12 ﾜｯﾁｮｲW ab12-cd34 ID:AbCdEf12",
			id:      "AbCdEf12",
			watchoi: "ab12-cd34",
		},
		{
			// ワッチョイコードの後のトークンはその外に残るで。
			date:    "2026/12/03(木) 20:15:30.12 ﾜｯﾁｮｲW ab12-cd34 BE:12345",
			watchoi: "ab12-cd34",
		},
		{
			// フィールドの中に識別子だけや。
			date: "ID:AbCdEf12",
			id:   "AbCdEf12",
		},
	}
	for _, tc := range cases {
		parts := SplitHeader(tc.date)
		if parts.ID != tc.id || parts.Watchoi != tc.watchoi {
			t.Errorf("SplitHeader(%q) = id %q watchoi %q, want id %q watchoi %q",
				tc.date, parts.ID, parts.Watchoi, tc.id, tc.watchoi)
		}
	}
	// 末尾の BE トークンは Main に生き残るんや；ワッチョイコードは
	// そこに漏れへんで。
	parts := SplitHeader("2026/12/03(木) 20:15:30.12 ﾜｯﾁｮｲW ab12-cd34 BE:12345")
	if parts.Main != "2026/12/03(木) 20:15:30.12 BE:12345" {
		t.Errorf("Main = %q, want the date and BE token only", parts.Main)
	}
}

// WishList 04 の失敗セマンティクスや：メニュー URL が届かへん
// やつに変更された後も、解決は古いキャッシュ済みメニュー
// （変更前のコピー）から動き続けるんや — 壊れた設定は古い
// 挙動に劣化するで、解決無しには絶対にならへん。
func TestMenuURLChangeToDeadFallsBackToStale(t *testing.T) {
	cache := openTestCache(t)
	serve := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/board/dat/1234567890.dat" || r.URL.Path == "/board2/dat/1234567890.dat" {
			_, _ = w.Write(toSJIS(t, moveTestDAT))
			return
		}
		http.NotFound(w, r)
	}
	newSrv, _ := moveTestServer(t, serve)
	oldSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	menuSrv, _ := menuServer(t,
		[2]string{"board", newSrv.URL},
		[2]string{"board2", newSrv.URL},
	)

	svc := NewService(cache)
	svc.Fetcher.Client = &http.Client{}
	svc.Fetcher.MenuURL = menuSrv.URL

	// board を1回解決するで：これはメニューをキャッシュするんや
	// （ほんで board の移転は覚えるけど、board2 のは覚えへん）。
	if _, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board/1234567890/"); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}

	// デフォルトメニューは今や死んだやつを指して、キャッシュコピーは
	// TTL を過ぎとるんや：更新は失敗して、古いメニューはそれでも
	// board2 を解決せなあかん。そいつには覚えた移転があらへんのや。
	deadSrv, _ := moveTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	})
	svc.Fetcher.MenuURL = deadSrv.URL
	// WishList 10 の機械的な適応や：単一の menuFetchedAt
	// フィールドは、メニューの URL に対する URL ごとキャッシュ
	// エントリになったんや。
	svc.Fetcher.moveMu.Lock()
	svc.Fetcher.menus[menuSrv.URL].fetchedAt = time.Now().Add(-2 * DefaultMenuTTL)
	svc.Fetcher.moveMu.Unlock()

	result, err := svc.Fetch(context.Background(), oldSrv.URL+"/test/read.cgi/board2/1234567890/")
	if err != nil {
		t.Fatalf("Fetch with dead menu URL: %v", err)
	}
	if len(result.Thread.Posts) != 1 {
		t.Fatalf("posts = %d, want 1 via the stale menu", len(result.Thread.Posts))
	}
}
