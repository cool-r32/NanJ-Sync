package thumb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/romtenma/monasync/pkg/safehttp"
)

// 最小の PNG (マジックだけ正しい形や。中継はデコードせえへん
// から中身は問わへんで)。
var testPNG = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0, 0, 0, 0}

func openTestService(t *testing.T) *Service {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "thumb_cache.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	// モックはループバックで立てるから、テストだけプライベート
	// 接続を許すんや。本番経路の遮断は別テストで見るで。
	s.allowPrivate.Store(true)
	return s
}

func TestFetchCachesPerUser(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Referer") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("upstream got Referer/Cookie: %q %q", r.Header.Get("Referer"), r.Header.Get("Cookie"))
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNG)
	}))
	defer upstream.Close()

	s := openTestService(t)
	url := upstream.URL + "/a.png"
	img, err := s.Fetch(context.Background(), "alice", url)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if img.ContentType != "image/png" || len(img.Body) != len(testPNG) {
		t.Fatalf("Fetch = %+v", img)
	}
	// 同じユーザーの2回目はキャッシュからで、上流は叩かへん。
	if _, err := s.Fetch(context.Background(), "alice", url); err != nil {
		t.Fatalf("Fetch cached: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits.Load())
	}
	// 別ユーザーは別行やから、自分の分として取り直すんや
	// (同一 URL の共有はせえへん設計やで)。
	if _, err := s.Fetch(context.Background(), "bob", url); err != nil {
		t.Fatalf("Fetch bob: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("upstream hits = %d, want 2", hits.Load())
	}
}

func TestFetchRejectsNonImage(t *testing.T) {
	cases := []struct {
		name        string
		contentType string
		body        []byte
	}{
		{"html", "text/html", []byte("<html>hi</html>")},
		{"svg", "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)},
		{"magic mismatch", "image/png", []byte("<html>not png</html>")},
		{"octet-stream", "application/octet-stream", testPNG},
		{"no content type", "", testPNG},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				} else {
					w.Header()["Content-Type"] = nil
				}
				_, _ = w.Write(tc.body)
			}))
			defer upstream.Close()
			s := openTestService(t)
			_, err := s.Fetch(context.Background(), "alice", upstream.URL+"/a.png")
			if !errors.Is(err, ErrNotImage) {
				t.Fatalf("Fetch err = %v, want ErrNotImage", err)
			}
		})
	}
}

func TestFetchRejectsBadURLs(t *testing.T) {
	s := openTestService(t)
	for _, rawURL := range []string{
		"ftp://example.com/a.png",
		"file:///etc/passwd",
		"https://user:pass@example.com/a.png",
		"http:///a.png",
		"javascript:alert(1)",
	} {
		if _, err := s.Fetch(context.Background(), "alice", rawURL); !errors.Is(err, ErrBlocked) {
			t.Errorf("Fetch(%q) err = %v, want ErrBlocked", rawURL, err)
		}
	}
}

func TestFetchBlocksPrivateIPs(t *testing.T) {
	// 本番設定 (allowPrivate なし) では、ループバックや LAN 内
	// アドレスへの接続は Dialer の Control で拒否されるんや。
	s, err := Open(filepath.Join(t.TempDir(), "thumb_cache.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	for _, rawURL := range []string{
		"http://127.0.0.1:9/a.png",
		"http://192.168.1.10:8081/a.png",
		"http://10.0.0.1/a.png",
		"http://172.16.0.1/a.png",
		"http://169.254.169.254/latest/meta-data.png",
		"http://[::1]/a.png",
		"http://[::ffff:127.0.0.1]/a.png",
		"http://[fe80::1]/a.png",
		"http://100.64.0.1/a.png",
	} {
		_, err := s.Fetch(context.Background(), "alice", rawURL)
		if err == nil {
			t.Errorf("Fetch(%q) succeeded, want blocked", rawURL)
		} else if !strings.Contains(err.Error(), ErrBlocked.Error()) {
			t.Errorf("Fetch(%q) err = %v, want ErrBlocked", rawURL, err)
		}
	}
	// 整数・16進・省略形の IP 表記も接続できへんのや
	// (解決に失敗するか、解決先 IP の検証で弾かれるかやで)。
	for _, rawURL := range []string{
		"http://2130706433/a.png",
		"http://0x7f000001/a.png",
		"http://0177.0.0.1/a.png",
		"http://127.1/a.png",
		"http://[0:0:0:0:0:ffff:127.0.0.1]/a.png",
	} {
		if _, err := s.Fetch(context.Background(), "alice", rawURL); err == nil {
			t.Errorf("Fetch(%q) succeeded, want blocked", rawURL)
		}
	}
}

func TestIsPublicIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "172.31.255.255",
		"192.168.0.1", "169.254.1.1", "100.64.0.1", "100.127.0.1",
		"0.0.0.0", "192.0.2.1", "198.51.100.1", "203.0.113.1",
		"198.18.0.1", "224.0.0.1", "255.255.255.255",
		"192.31.196.1", "192.175.48.1",
		"::1", "::", "fe80::1", "fc00::1", "fd00::1", "ff02::1",
		"64:ff9b::7f00:1", "2001:db8::1", "::ffff:192.168.1.1",
		"fec0::1", "2001:20::1", "3fff::1",
	}
	for _, raw := range blocked {
		if safehttp.IsPublicIP(net.ParseIP(raw)) {
			t.Errorf("IsPublicIP(%s) = true, want false", raw)
		}
	}
	public := []string{
		"8.8.8.8", "1.1.1.1", "172.32.0.1", "100.128.0.1",
		"2606:4700:4700::1111", "::ffff:8.8.8.8",
	}
	for _, raw := range public {
		if !safehttp.IsPublicIP(net.ParseIP(raw)) {
			t.Errorf("IsPublicIP(%s) = false, want true", raw)
		}
	}
}

func TestFetchRedirects(t *testing.T) {
	var upstream *httptest.Server
	upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redir.png":
			http.Redirect(w, r, "/final.png", http.StatusFound)
		case "/loop.png":
			http.Redirect(w, r, "/loop.png", http.StatusFound)
		case "/to-file.png":
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(testPNG)
		}
	}))
	defer upstream.Close()
	s := openTestService(t)

	if _, err := s.Fetch(context.Background(), "alice", upstream.URL+"/redir.png"); err != nil {
		t.Fatalf("Fetch redirect: %v", err)
	}
	if _, err := s.Fetch(context.Background(), "alice", upstream.URL+"/loop.png"); err == nil {
		t.Fatal("Fetch redirect loop succeeded, want error")
	}
	if _, err := s.Fetch(context.Background(), "alice", upstream.URL+"/to-file.png"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("Fetch redirect to file err = %v, want ErrBlocked", err)
	}
}

func TestFetchSizeLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNG)
		chunk := make([]byte, 1<<20)
		for i := 0; i < 11; i++ {
			_, _ = w.Write(chunk)
		}
	}))
	defer upstream.Close()
	s := openTestService(t)
	if _, err := s.Fetch(context.Background(), "alice", upstream.URL+"/big.png"); err == nil {
		t.Fatal("Fetch oversized succeeded, want error")
	}
}

func TestCacheEvictionPerUser(t *testing.T) {
	s := openTestService(t)
	// 上限を小さくして追い出しを見るんや (本番は 100MB や)。
	s.limit = int64(len(testPNG)) * 2

	put := func(username, url string) {
		t.Helper()
		s.mu.Lock()
		gen := s.gen[username]
		s.mu.Unlock()
		if err := s.cachePut(context.Background(), username, url,
			Image{Body: testPNG, ContentType: "image/png"}, gen); err != nil {
			t.Fatalf("cachePut %s %s: %v", username, url, err)
		}
	}
	put("alice", "https://example.com/1.png")
	put("alice", "https://example.com/2.png")
	// 1 を使って最終使用を新しくしたら、追い出されるのは 2 の方や。
	if _, ok, err := s.cacheGet(context.Background(), "alice", "https://example.com/1.png"); err != nil || !ok {
		t.Fatalf("cacheGet 1: ok=%v err=%v", ok, err)
	}
	put("alice", "https://example.com/3.png")
	if _, ok, _ := s.cacheGet(context.Background(), "alice", "https://example.com/2.png"); ok {
		t.Fatal("oldest entry 2 was not evicted")
	}
	for _, url := range []string{"https://example.com/1.png", "https://example.com/3.png"} {
		if _, ok, _ := s.cacheGet(context.Background(), "alice", url); !ok {
			t.Fatalf("entry %s missing after eviction", url)
		}
	}
	// bob のキャッシュは alice の追い出しに巻き込まれへんのや。
	put("bob", "https://example.com/2.png")
	if _, ok, _ := s.cacheGet(context.Background(), "bob", "https://example.com/2.png"); !ok {
		t.Fatal("bob entry missing")
	}
	// ユーザー削除でそのユーザーの分だけ消えるんや。
	if err := s.DeleteUserThumbs(context.Background(), "alice"); err != nil {
		t.Fatalf("DeleteUserThumbs: %v", err)
	}
	if _, ok, _ := s.cacheGet(context.Background(), "alice", "https://example.com/1.png"); ok {
		t.Fatal("alice entry survived DeleteUserThumbs")
	}
	if _, ok, _ := s.cacheGet(context.Background(), "bob", "https://example.com/2.png"); !ok {
		t.Fatal("bob entry deleted by alice cleanup")
	}
}

func TestFetchUpstreamError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer upstream.Close()
	s := openTestService(t)
	if _, err := s.Fetch(context.Background(), "alice", upstream.URL+"/gone.png"); err == nil ||
		!strings.Contains(err.Error(), fmt.Sprintf("%d", http.StatusNotFound)) {
		t.Fatalf("Fetch err = %v, want 404 error", err)
	}
}

// ユーザー削除前に始まった取得が削除後に完了しても、キャッシュ
// 行は復活せえへんのや。同名再作成 (Revive) 後は本人の新しい
// 取得だけが保存されるで (WishList 13 二周目レビュー指摘2)。
func TestFetchDoesNotReviveCacheAfterUserDelete(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(entered)
			<-release
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNG)
	}))
	defer upstream.Close()

	s := openTestService(t)
	url := upstream.URL + "/a.png"

	type result struct {
		img Image
		err error
	}
	done := make(chan result, 1)
	go func() {
		img, err := s.Fetch(context.Background(), "alice", url)
		done <- result{img, err}
	}()

	// 取得が上流で止まっとる間にユーザーを削除するんや。
	<-entered
	if err := s.DeleteUserThumbs(context.Background(), "alice"); err != nil {
		t.Fatalf("DeleteUserThumbs: %v", err)
	}
	close(release)

	// 画像自体は返るけど、キャッシュには残らへんのや。
	res := <-done
	if res.err != nil {
		t.Fatalf("Fetch in-flight err = %v, want nil", res.err)
	}
	if len(res.img.Body) != len(testPNG) {
		t.Fatalf("Fetch in-flight body = %d bytes, want %d", len(res.img.Body), len(testPNG))
	}
	if _, ok, err := s.cacheGet(context.Background(), "alice", url); err != nil || ok {
		t.Fatalf("cache revived after delete: ok=%v err=%v", ok, err)
	}

	// 削除後・再作成前に始まった取得も保存せえへんのや
	// (dead 印が付いとる間やで)。
	if _, err := s.Fetch(context.Background(), "alice", url); err != nil {
		t.Fatalf("Fetch while dead: %v", err)
	}
	if _, ok, _ := s.cacheGet(context.Background(), "alice", url); ok {
		t.Fatal("cache saved while user dead")
	}

	// 同名再作成 (Revive) 後は本人の取得が保存されるんや。
	s.ReviveUserThumbs("alice")
	if _, err := s.Fetch(context.Background(), "alice", url); err != nil {
		t.Fatalf("Fetch after revive: %v", err)
	}
	if _, ok, _ := s.cacheGet(context.Background(), "alice", url); !ok {
		t.Fatal("cache not saved after revive")
	}
	// キャッシュヒットで上流は増えへんのや (初回・dead 時・
	// revive 後の3回だけやで)。
	if _, err := s.Fetch(context.Background(), "alice", url); err != nil {
		t.Fatalf("Fetch cached after revive: %v", err)
	}
	if hits.Load() != 3 {
		t.Fatalf("upstream hits = %d, want 3", hits.Load())
	}

	// 他ユーザーは alice の削除・復活に巻き込まれへんのや。
	if _, err := s.Fetch(context.Background(), "bob", url); err != nil {
		t.Fatalf("Fetch bob: %v", err)
	}
	if _, ok, _ := s.cacheGet(context.Background(), "bob", url); !ok {
		t.Fatal("bob cache missing")
	}
}

func TestStripURLFragmentTrailingHash(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"https://example.com/a.jpg#", "https://example.com/a.jpg"},
		{"https://example.com/a.jpg#frag", "https://example.com/a.jpg"},
		{"https://example.com/a.jpg?x=1#", "https://example.com/a.jpg?x=1"},
		{"https://example.com/a.jpg", "https://example.com/a.jpg"},
	} {
		if got := stripURLFragment(tc.in); got != tc.want {
			t.Errorf("stripURLFragment(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
