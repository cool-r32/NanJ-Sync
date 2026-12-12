package app

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/syncxml"
)

func doSync2(t *testing.T, srv *Server, body string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/sync3", strings.NewReader(body))
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleSync(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestSimChMateNestedDirs(t *testing.T) {
	st := openAppTestStore(t)
	defer st.Close()
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	body := `<sync2ch_request sync_number="0" client_id="0" client_name="ChMate" client_version="1.0" os="Android">` +
		`<thread_group category="favorite" struct="default">` +
		`<dir name="★★★"><thread url="https://example.com/a/1/" title="A1" read="10" now="10" count="20"/></dir>` +
		`<dir name="★★★★★"><thread url="https://example.com/b/2/" title="B2" read="5" now="5" count="9"/></dir>` +
		`</thread_group></sync2ch_request>`
	fmt.Println("=== FORMAT A (nested dir>thread) RESPONSE ===")
	fmt.Println(doSync2(t, srv, body))
}

func TestSimChMateEntitiesIDList(t *testing.T) {
	st := openAppTestStore(t)
	defer st.Close()
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	body := `<sync2ch_request sync_number="0" client_id="0" client_name="ChMate" client_version="1.0" os="Android">` +
		`<entities>` +
		`<th id="0" url="https://example.com/a/1/" title="A1" read="10" now="10" count="20"/>` +
		`<th id="1" url="https://example.com/b/2/" title="B2" read="5" now="5" count="9"/>` +
		`</entities>` +
		`<thread_group category="favorite" struct="default">` +
		`<dir name="★★★" id_list="0"/><dir name="★★★★★" id_list="1"/>` +
		`</thread_group></sync2ch_request>`
	fmt.Println("=== FORMAT B (entities + id_list) RESPONSE ===")
	fmt.Println(doSync2(t, srv, body))
}

// TestSimChMateResponseMatchesUpstreamShape は ChMate 0.8.10 の本物の
// リクエスト形状（2026-12-03 にキャプチャしたやつ）を送るんや：
// ラベル 0-5 を定義する category="label" グループと、全スレを
// 単一の dir「★」に入れた struct なしのお気に入りグループ、
// そのうち1スレには rt/pt が付いとる、ちゅう形や。
//
// 2026-12-04 の revert 以降、sync3 の応答は本家 MonaSync の形状
// そのものでなあかんのや：
//   - ルート要素に account_type 属性はあらへん；
//   - ラベルグループはエコーされへん（お気に入りグループだけや）；
//   - <bd> の板エンティティはあらへん；
//   - th エンティティに rt/pt 属性はあらへん（rt/pt 自体はパースして保存はするけど、この経路では絶対に出さへんのや）；
//   - お気に入りグループは ref を <dir name="★"> で包む。フラットにはせえへん；
//   - マージ済みレコードの th エンティティは payload を持つ（store の
//     state の扱いは revert では変わっとらんから、ここに s="n" はあらへん）。
func TestSimChMateResponseMatchesUpstreamShape(t *testing.T) {
	st := openAppTestStore(t)
	defer st.Close()
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	body := `<sync2ch_request client_name="2chMate" client_version="0.8.10.251" sync_number="0" os="Android 13" device="samsung/SC-00A">` +
		`<thread_group category="label">` +
		`<dir name="0"><dir name="☆"/></dir><dir name="1"><dir name="★"/></dir>` +
		`<dir name="2"><dir name="★★"/></dir><dir name="3"><dir name="★★★"/></dir>` +
		`<dir name="4"><dir name="★★★★"/></dir><dir name="5"><dir name="★★★★★"/></dir>` +
		`</thread_group>` +
		`<thread_group category="favorite"><dir name="★">` +
		`<thread url="https://example.com/test/read.cgi/boarda/100/" title="A1" read="10" now="10" count="20" rt="1700000000" pt="1700000100"/>` +
		`<thread url="https://example.com/test/read.cgi/boarda/200/" title="A2" read="5" now="5" count="9"/>` +
		`<thread url="https://example.com/test/read.cgi/boardb/300/" title="B1" read="1" now="2" count="3"/>` +
		`</dir></thread_group></sync2ch_request>`
	resp := doSync2(t, srv, body)
	fmt.Println("=== UPSTREAM-SHAPE RESPONSE ===")
	fmt.Println(resp)

	if strings.Contains(resp, `account_type=`) {
		t.Fatal("upstream shape must not carry account_type")
	}
	if strings.Contains(resp, `<bd`) {
		t.Fatal("upstream shape must not contain bd entities")
	}
	if strings.Contains(resp, ` rt="`) || strings.Contains(resp, ` pt="`) {
		t.Fatal("upstream shape must not serve rt/pt attributes")
	}
	if strings.Contains(resp, `category="label"`) {
		t.Fatal("upstream shape must not echo the label group")
	}
	if !strings.Contains(resp, `<thread_group category="favorite" struct="default">`) {
		t.Fatal("response favorite group should carry struct=default")
	}
	if !strings.Contains(resp, `<dir name="★">`) {
		t.Fatal("response favorite group should wrap refs in dir ★")
	}
	if strings.Contains(resp, `s="n"`) {
		t.Fatal("response must never contain payload-less s=n entities")
	}

	var parsed syncxml.Response
	if err := xml.Unmarshal([]byte(resp), &parsed); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(parsed.ThreadGroup) != 1 {
		t.Fatalf("thread_groups = %d, want exactly 1 (favorite only)", len(parsed.ThreadGroup))
	}
	favoriteGroup := parsed.ThreadGroup[0]
	if favoriteGroup.Category != "favorite" {
		t.Fatalf("thread_group category = %q, want favorite", favoriteGroup.Category)
	}
	if favoriteGroup.Struct != "default" {
		t.Fatalf("favorite struct = %q, want default", favoriteGroup.Struct)
	}
	if len(favoriteGroup.Threads) != 0 {
		t.Fatal("favorite group must not hold flat refs")
	}
	if len(favoriteGroup.Dirs) != 1 || favoriteGroup.Dirs[0].Name != "★" {
		t.Fatalf("favorite dirs = %+v, want a single dir ★", favoriteGroup.Dirs)
	}
	if len(favoriteGroup.Dirs[0].Threads) != 3 {
		t.Fatalf("favorite dir refs = %d, want 3", len(favoriteGroup.Dirs[0].Threads))
	}

	if len(parsed.Entities) != 1 {
		t.Fatalf("entities blocks = %d, want 1", len(parsed.Entities))
	}
	entities := parsed.Entities[0]
	if len(entities.Threads) != 3 {
		t.Fatalf("th entities = %d, want 3", len(entities.Threads))
	}
	for _, thread := range entities.Threads {
		if thread.State != "a" && thread.State != "u" {
			t.Fatalf("thread %s state = %q, want a/u with payload", thread.URL, thread.State)
		}
		if thread.Title == "" || thread.Read == nil || thread.Now == nil || thread.Count == nil {
			t.Fatalf("thread %s should carry a full payload: %+v", thread.URL, thread)
		}
	}

	// 変更なし同期（お気に入りグループが空）でも、同じエンティティが
	// 同じ上流形状で返らなあかんのや。
	emptyBody := `<sync2ch_request client_name="2chMate" client_version="0.8.10.251" sync_number="1" os="Android 13" device="samsung/SC-00A">` +
		`<thread_group category="favorite"></thread_group></sync2ch_request>`
	resp2 := doSync2(t, srv, emptyBody)
	if strings.Contains(resp2, `account_type=`) || strings.Contains(resp2, `<bd`) {
		t.Fatalf("second response must keep the upstream shape: %s", resp2)
	}
	var parsed2 syncxml.Response
	if err := xml.Unmarshal([]byte(resp2), &parsed2); err != nil {
		t.Fatalf("unmarshal second response: %v", err)
	}
	if len(parsed2.Entities) != 1 || len(parsed2.Entities[0].Threads) != 3 {
		t.Fatalf("second response should still list 3 threads: %s", resp2)
	}
}
