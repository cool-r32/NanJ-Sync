package app

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestFaviconEndpoints(t *testing.T) {
	srv := multiUserServer(t)
	h := srv.handler()

	cases := []struct {
		path     string
		wantType string
		wantSig  []byte
	}{
		{"/favicon.ico", "image/x-icon", []byte{0x00, 0x00, 0x01, 0x00}},
		{"/favicon-512.png", "image/png", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}},
	}

	for _, tc := range cases {
		// 未認証 GET で 200 を返し、CSRF cookie を発行しない。
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, want 200", tc.path, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != tc.wantType {
			t.Errorf("GET %s: Content-Type = %q, want %q", tc.path, got, tc.wantType)
		}
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=86400" {
			t.Errorf("GET %s: Cache-Control = %q, want public, max-age=86400", tc.path, got)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Errorf("GET %s: unexpected Set-Cookie: %v", tc.path, rec.Result().Cookies())
		}
		if !bytes.HasPrefix(rec.Body.Bytes(), tc.wantSig) {
			t.Errorf("GET %s: body prefix mismatch (len=%d)", tc.path, rec.Body.Len())
		}

		// 未認証 HEAD で 200・空ボディを返す。
		hreq := httptest.NewRequest(http.MethodHead, tc.path, nil)
		hrec := httptest.NewRecorder()
		h.ServeHTTP(hrec, hreq)
		if hrec.Code != http.StatusOK {
			t.Fatalf("HEAD %s: status = %d, want 200", tc.path, hrec.Code)
		}
		if hrec.Body.Len() != 0 {
			t.Errorf("HEAD %s: body len = %d, want 0", tc.path, hrec.Body.Len())
		}
		if got := hrec.Header().Get("Content-Length"); got != strconv.Itoa(rec.Body.Len()) {
			t.Errorf("HEAD %s: Content-Length = %q, want %d", tc.path, got, rec.Body.Len())
		}

		// POST は 405 Method Not Allowed（Allow ヘッダ付き）を返す（CSRF 除外パスのためハンドラまで到達）。
		preq := httptest.NewRequest(http.MethodPost, tc.path, nil)
		prec := httptest.NewRecorder()
		h.ServeHTTP(prec, preq)
		if prec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: status = %d, want 405", tc.path, prec.Code)
		}
		if got := prec.Header().Get("Allow"); got != "GET, HEAD" {
			t.Errorf("POST %s: Allow = %q, want GET, HEAD", tc.path, got)
		}
	}
}

func TestPagesIncludeFaviconLinks(t *testing.T) {
	srv := newTabBarTestServer(t)
	h := srv.handler()

	// ログイン画面（未認証）。
	lreq := httptest.NewRequest(http.MethodGet, "/login", nil)
	lrec := httptest.NewRecorder()
	h.ServeHTTP(lrec, lreq)
	if lrec.Code != http.StatusOK {
		t.Fatalf("GET /login = %d, want 200", lrec.Code)
	}
	assertFaviconLinks := func(name, body string) {
		t.Helper()
		for _, want := range []string{
			`<link rel="icon" href="/favicon.ico" sizes="any">`,
			`<link rel="icon" type="image/png" sizes="512x512" href="/favicon-512.png">`,
			`<link rel="apple-touch-icon" href="/favicon-512.png">`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", name, want)
			}
		}
	}
	assertFaviconLinks("/login", lrec.Body.String())

	// About 画面（未認証）。
	areq := httptest.NewRequest(http.MethodGet, "/about", nil)
	arec := httptest.NewRecorder()
	h.ServeHTTP(arec, areq)
	if arec.Code != http.StatusOK {
		t.Fatalf("GET /about = %d, want 200", arec.Code)
	}
	assertFaviconLinks("/about", arec.Body.String())

	for _, path := range []string{"/", "/?unread=1", "/boards", "/trash", "/history", "/replies", "/settings", "/settings/snapshots", "/settings/api-password", "/help"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		attachDefaultSession(t, srv, req)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, rec.Code)
		}
		assertFaviconLinks(path, rec.Body.String())
	}

	// /search（DAT キャッシュ有効時 200）。
	searchSrv := newHeaderTestServer(t)
	sreq := httptest.NewRequest(http.MethodGet, "/search", nil)
	attachDefaultSession(t, searchSrv, sreq)
	srec := httptest.NewRecorder()
	searchSrv.handler().ServeHTTP(srec, sreq)
	if srec.Code != http.StatusOK {
		t.Fatalf("GET /search = %d, want 200", srec.Code)
	}
	assertFaviconLinks("/search", srec.Body.String())

	// templates/*.html のうち <head> を持つ全 29 テンプレートに 3 行が入っていることも確認する。
	entries, err := filepath.Glob(filepath.Join("templates", "*.html"))
	if err != nil {
		t.Fatalf("glob templates: %v", err)
	}
	checked := 0
	for _, path := range entries {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(raw)
		if !strings.Contains(body, "<head>") {
			continue
		}
		assertFaviconLinks(path, body)
		checked++
	}
	if checked != 29 {
		t.Errorf("checked %d templates with <head>, want 29", checked)
	}
}

func TestSanitizeNextRejectsFaviconPaths(t *testing.T) {
	for _, p := range []string{"/favicon.ico", "/favicon-512.png"} {
		if got := sanitizeNext(p); got != "/" {
			t.Errorf("sanitizeNext(%q) = %q, want /", p, got)
		}
	}
}
