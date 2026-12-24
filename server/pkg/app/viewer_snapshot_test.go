package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
)

const (
	snapThreadURL      = "https://egg.5ch.net/test/read.cgi/livejupiter/1000000001/"
	snapDeadThreadURL  = "https://egg.5ch.net/test/read.cgi/livejupiter/1000000002/"
	snapUnregThreadURL = "https://egg.5ch.net/test/read.cgi/livejupiter/1000000099/"
)

func newSnapshotServer(t *testing.T, res *dat.Result, readPos, count int64, source string) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.linkSecret.once.Do(func() {
		srv.linkSecret.secret = bytes.Repeat([]byte{0x42}, 32)
	})
	if res == nil {
		res = snapshotDatResult(source)
	}
	srv.dat = stubDatFetcher{result: res, cached: res}

	targetURL := snapThreadURL
	if source == dat.SourceOyster {
		targetURL = snapDeadThreadURL
	}
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: targetURL, Title: "snapshot thread", Read: readPos, Now: readPos, Count: count},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	return srv
}

func snapshotDatResult(source string) *dat.Result {
	posts := []dat.Post{
		{Number: 1, Name: "風吹けば名無し", Mail: "sage", Date: "2026/12/01(火) 10:00:00.00 ID:IDAAAA01", Body: "いちばんめのレスやで"},
		{Number: 2, Name: "コテハン◆TRIP1234", Mail: "", Date: "2026/12/01(火) 10:01:00.00 ID:IDBBBB02", Body: "NGターゲットの本文"},
		{Number: 3, Name: "風吹けば名無し", Mail: "", Date: "2026/12/01(火) 10:02:00.00 ID:IDAAAA01", Body: "&gt;&gt;2 への返信やで"},
		{Number: 4, Name: "風吹けば名無し", Mail: "", Date: "2026/12/01(火) 10:03:00.00 ID:IDCCCC03", Body: "&gt;&gt;1 新着レスや https://egg.5ch.net/test/read.cgi/livejupiter/1000000099/"},
		{Number: 5, Name: "風吹けば名無し", Mail: "", Date: "2026/12/01(火) 10:04:00.00 ID:IDDDDD04", Body: "&gt;&gt;4 最後の新着レスやで"},
	}
	return &dat.Result{
		Thread: &dat.Thread{Title: "snapshot thread", Posts: posts},
		Source: source,
	}
}

var (
	snapStylePattern  = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	snapScriptPattern = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
)

// normalizeSnapshotLF は改行コードを LF に揃えつつ、全シナリオ間で重複する
// インライン <style> / <script> 本文だけをプレースホルダ化して差分と容量を抑えるで。
func normalizeSnapshotLF(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = snapStylePattern.ReplaceAllString(s, "<style>/* stripped */</style>")
	s = snapScriptPattern.ReplaceAllString(s, "<script>/* stripped */</script>")
	return s
}

// TestViewerHTMLSnapshots は viewer.go 分解前後で主要7シナリオの応答 HTML が
// バイト単位で完全一致することを検証するゲートや。
func TestViewerHTMLSnapshots(t *testing.T) {
	ctx := context.Background()
	update := os.Getenv("UPDATE_VIEWER_SNAPSHOTS") == "1"
	dir := filepath.Join("testdata", "viewer_snapshots")

	scenarios := []struct {
		name string
		run  func(t *testing.T) string
	}{
		{
			name: "unread_normal",
			run: func(t *testing.T) string {
				srv := newSnapshotServer(t, nil, 2, 5, dat.SourceDat)
				req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(snapThreadURL), nil)
				req.Header.Set("Authorization", basicAuth("user", "pass"))
				rec := httptest.NewRecorder()
				srv.handleThreadView(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
				}
				return rec.Body.String()
			},
		},
		{
			name: "all_read_normal",
			run: func(t *testing.T) string {
				srv := newSnapshotServer(t, nil, 5, 5, dat.SourceDat)
				req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(snapThreadURL), nil)
				req.Header.Set("Authorization", basicAuth("user", "pass"))
				rec := httptest.NewRecorder()
				srv.handleThreadView(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
				}
				return rec.Body.String()
			},
		},
		{
			name: "filtered",
			run: func(t *testing.T) string {
				srv := newSnapshotServer(t, nil, 2, 5, dat.SourceDat)
				req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(snapThreadURL)+"&filter=id&fv=IDAAAA01", nil)
				req.Header.Set("Authorization", basicAuth("user", "pass"))
				rec := httptest.NewRecorder()
				srv.handleThreadView(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
				}
				return rec.Body.String()
			},
		},
		{
			name: "tree_view",
			run: func(t *testing.T) string {
				srv := newSnapshotServer(t, nil, 3, 5, dat.SourceDat)
				req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(snapThreadURL)+"&view=tree", nil)
				req.Header.Set("Authorization", basicAuth("user", "pass"))
				rec := httptest.NewRecorder()
				srv.handleThreadView(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
				}
				return rec.Body.String()
			},
		},
		{
			name: "archived_dead",
			run: func(t *testing.T) string {
				srv := newSnapshotServer(t, nil, 5, 5, dat.SourceOyster)
				req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(snapDeadThreadURL), nil)
				req.Header.Set("Authorization", basicAuth("user", "pass"))
				rec := httptest.NewRecorder()
				srv.handleThreadView(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
				}
				return rec.Body.String()
			},
		},
		{
			name: "signed_unregistered",
			run: func(t *testing.T) string {
				srv := newSnapshotServer(t, nil, 0, 5, dat.SourceDat)
				sig := srv.signThreadLink("user", snapUnregThreadURL)
				req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(snapUnregThreadURL)+"&sig="+url.QueryEscape(sig), nil)
				req.Header.Set("Authorization", basicAuth("user", "pass"))
				req.Header.Set("Sec-Fetch-Site", "same-origin")
				rec := httptest.NewRecorder()
				srv.handleThreadView(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
				}
				return rec.Body.String()
			},
		},
		{
			name: "ng_aboon",
			run: func(t *testing.T) string {
				srv := newSnapshotServer(t, nil, 2, 5, dat.SourceDat)
				if err := srv.store.AddNGRule(ctx, "user", store.NGRuleKindWord, "NGターゲット"); err != nil {
					t.Fatalf("AddNGRule: %v", err)
				}
				if err := srv.store.SetNGChainAboon(ctx, "user", true); err != nil {
					t.Fatalf("SetNGChainAboon: %v", err)
				}
				req := httptest.NewRequest(http.MethodGet, "/thread?url="+url.QueryEscape(snapThreadURL), nil)
				req.Header.Set("Authorization", basicAuth("user", "pass"))
				rec := httptest.NewRecorder()
				srv.handleThreadView(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
				}
				return rec.Body.String()
			},
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			got := normalizeSnapshotLF(sc.run(t))
			path := filepath.Join(dir, sc.name+".html")
			if update {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatalf("mkdir %s: %v", dir, err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatalf("write snapshot %s: %v", path, err)
				}
				return
			}
			wantBytes, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read snapshot %s: %v", path, err)
			}
			want := normalizeSnapshotLF(string(wantBytes))
			if got != want {
				t.Fatalf("HTML snapshot mismatch for %s (got %d bytes, want %d bytes)", sc.name, len(got), len(want))
			}
		})
	}
}
