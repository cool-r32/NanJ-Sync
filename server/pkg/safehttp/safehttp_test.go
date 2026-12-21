package safehttp

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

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
		"::1.2.3.4", "::ffff:0:1.2.3.4", "2001:2::1", "2001:10::1",
	}
	for _, raw := range blocked {
		if IsPublicIP(net.ParseIP(raw)) {
			t.Errorf("IsPublicIP(%s) = true, want false", raw)
		}
	}
	public := []string{
		"8.8.8.8", "1.1.1.1", "172.32.0.1", "100.128.0.1",
		"2606:4700:4700::1111", "::ffff:8.8.8.8",
	}
	for _, raw := range public {
		if !IsPublicIP(net.ParseIP(raw)) {
			t.Errorf("IsPublicIP(%s) = false, want true", raw)
		}
	}
}

func TestNewClientBlocksLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient(Options{})
	resp, err := c.Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatalf("expected loopback request to be blocked")
	}
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v, want ErrBlocked", err)
	}
}

func TestNewClientRequireHTTPSRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/downgraded", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()

	c := NewClient(Options{
		AllowPrivate:         true,
		RequireHTTPSRedirect: true,
	})
	resp, err := c.Get(srv.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatalf("expected non-https redirect to be blocked")
	}
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v, want ErrBlocked", err)
	}
}

func TestValidateURL(t *testing.T) {
	bad := []string{
		"ftp://example.com/a",
		"file:///etc/passwd",
		"https://user:pass@example.com/",
		"http:///nohost",
		"http://:8080/emptyhost",
		"javascript:alert(1)",
	}
	for _, raw := range bad {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if err := ValidateURL(u); !errors.Is(err, ErrBlocked) {
			t.Errorf("ValidateURL(%q) = %v, want ErrBlocked", raw, err)
		}
	}
}

func TestNewClientBlocksInitialURLUserinfoAndCrossHostRedirect(t *testing.T) {
	var otherHit atomic.Bool
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHit.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer otherSrv.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherSrv.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()

	c := NewClient(Options{
		AllowPrivate:            true,
		RequireSameHostRedirect: true,
	})

	// 初回リクエスト URL の userinfo を dial 前に拒否すること
	u, _ := url.Parse(srv.URL)
	u.User = url.UserPassword("user", "pass")
	if resp, err := c.Get(u.String()); err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected initial URL with userinfo to be blocked")
	} else if !errors.Is(err, ErrBlocked) {
		t.Fatalf("initial userinfo err = %v, want ErrBlocked", err)
	}

	// 307 クロスホストリダイレクトを拒否すること
	if resp, err := c.Post(srv.URL, "application/x-www-form-urlencoded", nil); err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected cross-host 307 redirect to be blocked")
	} else if !errors.Is(err, ErrBlocked) {
		t.Fatalf("cross-host redirect err = %v, want ErrBlocked", err)
	}
	if otherHit.Load() {
		t.Fatal("cross-host redirect target was contacted")
	}

	// 既定ポート正規化の確認
	u1, _ := url.Parse("https://uplift.5ch.io/log")
	u2, _ := url.Parse("https://UPLIFT.5ch.io:443/dashboard")
	u3, _ := url.Parse("https://uplift.5ch.io:8443/dashboard")
	if !SameHostPort(u1, u2) {
		t.Fatal("SameHostPort should match implicit and explicit default port 443")
	}
	if SameHostPort(u1, u3) {
		t.Fatal("SameHostPort should reject non-default port 8443")
	}
}
