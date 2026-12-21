package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

// スレ内検索の表示テストや (WishList 23)。検索は JS だけの機能
// やから、ここでは検索ボックスとスクリプトがページに出ることと、
// あぼーんや文脈コピーを検索対象から外す仕組みが入っとることを見るで。
// 実際のハイライト・移動の動きは実ブラウザの smoke で確認するで。
func TestHandleThreadViewSearchBox(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	seedViewerThread(t, srv)

	req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleThreadView(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	for _, want := range []string{
		`id="thread-search"`,
		`id="thread-search-count"`,
		`id="thread-search-prev"`,
		`id="thread-search-next"`,
		`placeholder="スレ内検索やで"`,
		`mark.current`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("search UI should contain %q", want)
		}
	}
	// 検索対象の絞り込み：見える本文だけ (あぼーんの中身と
	// トグルボタンの文字は対象外)、文脈コピーは対象外、
	// 並びはレス番号順＋文書順や。日本語入力の変換中は
	// 検索を走らせへん (isComposing) や。
	for _, want := range []string{
		`:scope > .post-body`,
		`closest('button')`,
		`classList.contains('context')`,
		`compareDocumentPosition`,
		`isComposing`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("search script should contain %q", want)
		}
	}
}
