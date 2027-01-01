package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
)

func TestServerClientIPKey(t *testing.T) {
	cases := []struct {
		name       string
		trustProxy bool
		remoteAddr string
		xff        []string
		nilReq     bool
		want       string
	}{
		{
			name:   "nil_request",
			nilReq: true,
			want:   "",
		},
		{
			name:       "trust_off_loopback_ignores_xff",
			trustProxy: false,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"203.0.113.50"},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_non_loopback_ignores_xff",
			trustProxy: true,
			remoteAddr: "198.51.100.9:54321",
			xff:        []string{"203.0.113.50"},
			want:       "198.51.100.9",
		},
		{
			name:       "trust_on_loopback_no_xff",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_loopback_single_ipv4",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"203.0.113.50"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_ipv6_loopback_single_ipv6",
			trustProxy: true,
			remoteAddr: "[::1]:54321",
			xff:        []string{"2001:db8:aaaa:bbbb:1111::2"},
			want:       "2001:db8:aaaa:bbbb::/64",
		},
		{
			name:       "trust_on_mapped_loopback_and_mapped_ipv4",
			trustProxy: true,
			remoteAddr: "[::ffff:127.0.0.1]:54321",
			xff:        []string{"::ffff:203.0.113.50"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_spoofed_leftmost_single_header",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"1.1.1.1, 203.0.113.50"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_multiple_xff_headers",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"1.1.1.1", "203.0.113.50"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_multihop_loopback_proxies",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"1.1.1.1, 203.0.113.50, 127.0.0.1, ::1"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_all_loopback",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"127.0.0.1, ::1"},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_malformed_rightmost_fail_closed",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"1.1.1.1, not-an-ip"},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_trailing_comma_fail_closed",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"1.1.1.1, "},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_ipv4_with_port",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"203.0.113.50:9999"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_zone_id_fail_closed",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"fe80::1%eth0"},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_blank_xff_header_fallback",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"   "},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_trailing_blank_xff_header_fail_closed",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"1.1.1.1", "   "},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_bracketed_ipv6_with_port",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"[2001:db8:aaaa:bbbb::1]:443"},
			want:       "2001:db8:aaaa:bbbb::/64",
		},
		{
			name:       "trust_on_invalid_port_fail_closed",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"203.0.113.50:notaport"},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_out_of_range_port_fail_closed",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"203.0.113.50:99999"},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_bracketed_ipv4_fail_closed",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"[203.0.113.50]"},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_unspecified_ipv4_fail_closed",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"0.0.0.0"},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_multicast_fail_closed",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"224.0.0.1"},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_link_local_unicast_fail_closed",
			trustProxy: true,
			remoteAddr: "127.0.0.1:54321",
			xff:        []string{"fe80::1"},
			want:       "127.0.0.1",
		},
		{
			name:       "trust_on_private_docker_172_uses_xff",
			trustProxy: true,
			remoteAddr: "172.18.0.3:54321",
			xff:        []string{"203.0.113.50"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_private_10_uses_xff",
			trustProxy: true,
			remoteAddr: "10.0.0.2:54321",
			xff:        []string{"1.1.1.1, 203.0.113.50"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_private_192_168_uses_xff",
			trustProxy: true,
			remoteAddr: "192.168.1.10:54321",
			xff:        []string{"203.0.113.50"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_mapped_private_ipv4_uses_xff",
			trustProxy: true,
			remoteAddr: "[::ffff:172.18.0.3]:54321",
			xff:        []string{"203.0.113.50"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_private_ipv6_ula_uses_xff",
			trustProxy: true,
			remoteAddr: "[fd00:1234:5678:9abc::3]:54321",
			xff:        []string{"203.0.113.50"},
			want:       "203.0.113.50",
		},
		{
			name:       "trust_on_private_ipv6_ula_malformed_xff_fail_closed",
			trustProxy: true,
			remoteAddr: "[fd00:1234:5678:9abc::3]:54321",
			xff:        []string{"1.1.1.1, not-an-ip"},
			want:       "fd00:1234:5678:9abc::/64",
		},
		{
			name:       "trust_on_private_peer_does_not_skip_private_xff_client",
			trustProxy: true,
			remoteAddr: "172.18.0.3:54321",
			xff:        []string{"1.1.1.1, 192.168.1.50"},
			want:       "192.168.1.50",
		},
		{
			name:       "trust_off_private_docker_172_ignores_xff",
			trustProxy: false,
			remoteAddr: "172.18.0.3:54321",
			xff:        []string{"203.0.113.50"},
			want:       "172.18.0.3",
		},
		{
			name:       "trust_off_private_ipv6_ula_ignores_xff",
			trustProxy: false,
			remoteAddr: "[fd00:1234:5678:9abc::3]:54321",
			xff:        []string{"203.0.113.50"},
			want:       "fd00:1234:5678:9abc::/64",
		},
		{
			name:       "trust_on_global_public_ipv4_ignores_xff",
			trustProxy: true,
			remoteAddr: "8.8.8.8:54321",
			xff:        []string{"203.0.113.50"},
			want:       "8.8.8.8",
		},
		{
			name:       "trust_on_global_public_ipv6_ignores_xff",
			trustProxy: true,
			remoteAddr: "[2606:4700:4700::1111]:54321",
			xff:        []string{"203.0.113.50"},
			want:       "2606:4700:4700::/64",
		},
		{
			name:       "trust_on_cgnat_peer_ignores_xff",
			trustProxy: true,
			remoteAddr: "100.64.0.1:54321",
			xff:        []string{"203.0.113.50"},
			want:       "100.64.0.1",
		},
		{
			name:       "trust_on_ipv4_link_local_peer_ignores_xff",
			trustProxy: true,
			remoteAddr: "169.254.1.1:54321",
			xff:        []string{"203.0.113.50"},
			want:       "169.254.1.1",
		},
		{
			name:       "trust_on_link_local_peer_ignores_xff",
			trustProxy: true,
			remoteAddr: "[fe80::1]:54321",
			xff:        []string{"203.0.113.50"},
			want:       "fe80::/64",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{cfg: config.Config{TrustProxy: tc.trustProxy}}
			var req *http.Request
			if !tc.nilReq {
				req = httptest.NewRequest(http.MethodGet, "http://example.local/", nil)
				req.RemoteAddr = tc.remoteAddr
				for _, v := range tc.xff {
					req.Header.Add("X-Forwarded-For", v)
				}
			}
			got := s.clientIPKey(req)
			if got != tc.want {
				t.Errorf("clientIPKey() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTrustProxyIntegrationRateLimitSignupAndPostIP(t *testing.T) {
	// 1. 認証レート制限: TrustProxy=true + 127.0.0.1 経由で XFF 単位に分離される。
	rlSrv := multiUserServer(t)
	rlSrv.cfg.TrustProxy = true
	rlH := rlSrv.handler()

	for i := 0; i < authFailMaxPerWindow; i++ {
		form := url.Values{
			"csrf":     {"tok"},
			"username": {"nouser"},
			"password": {"wrong"},
		}
		req := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(form.Encode()))
		req.RemoteAddr = "127.0.0.1:50000"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", "203.0.113.10")
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		rlH.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("fail %d = %d, want 401", i+1, rec.Code)
		}
	}

	// 同一 IP および左端偽装付き XFF は 429 で拒否される。
	for _, xff := range []string{"203.0.113.10", "1.1.1.1, 203.0.113.10"} {
		form := url.Values{"csrf": {"tok"}, "username": {"nouser"}, "password": {"wrong"}}
		req := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(form.Encode()))
		req.RemoteAddr = "127.0.0.1:50000"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", xff)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		rlH.ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Errorf("XFF %q = %d, want 429", xff, rec.Code)
		}
	}

	// 同じ 127.0.0.1 経由でも別 IP なら制限されない（401）。
	otherForm := url.Values{"csrf": {"tok"}, "username": {"nouser"}, "password": {"wrong"}}
	otherReq := httptest.NewRequest(http.MethodPost, "http://example.local/login", strings.NewReader(otherForm.Encode()))
	otherReq.RemoteAddr = "127.0.0.1:50000"
	otherReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	otherReq.Header.Set("X-Forwarded-For", "203.0.113.11")
	otherReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	otherRec := httptest.NewRecorder()
	rlH.ServeHTTP(otherRec, otherReq)
	if otherRec.Code != http.StatusUnauthorized {
		t.Errorf("other client via loopback proxy = %d, want 401", otherRec.Code)
	}

	// 2. サインアップの同一 IP チェック: TrustProxy=true で XFF を用いて判定される。
	suSrv, suSender := newMailEnabledServer(t)
	suSrv.cfg.TrustProxy = true
	suH := suSrv.handler()

	applyForm := url.Values{
		"csrf":         {"tok"},
		"agreed_terms": {"1"},
		"username":     {"tpuser"},
		"email":        {"tpuser@example.invalid"},
	}
	applyReq := httptest.NewRequest(http.MethodPost, "http://example.local/signup", strings.NewReader(applyForm.Encode()))
	applyReq.RemoteAddr = "127.0.0.1:50001"
	applyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	applyReq.Header.Set("X-Forwarded-For", "203.0.113.50")
	applyReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
	applyRec := httptest.NewRecorder()
	suH.ServeHTTP(applyRec, applyReq)
	if applyRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /signup = %d, want 303 (body=%s)", applyRec.Code, applyRec.Body.String())
	}
	if len(suSender.Messages()) != 1 {
		t.Fatalf("sent mails = %d, want 1", len(suSender.Messages()))
	}

	mismatchReq := httptest.NewRequest(http.MethodGet, "http://example.local/signup/verify", nil)
	mismatchReq.RemoteAddr = "127.0.0.1:50002"
	mismatchReq.Header.Set("X-Forwarded-For", "198.51.100.77")
	mismatchRec := httptest.NewRecorder()
	suH.ServeHTTP(mismatchRec, mismatchReq)
	if !strings.Contains(mismatchRec.Body.String(), errMsgIPMismatch) {
		t.Errorf("GET /signup/verify from different XFF missing mismatch message")
	}

	matchReq := httptest.NewRequest(http.MethodGet, "http://example.local/signup/verify", nil)
	matchReq.RemoteAddr = "172.18.0.3:50003"
	matchReq.Header.Set("X-Forwarded-For", "9.9.9.9, 203.0.113.50")
	matchRec := httptest.NewRecorder()
	suH.ServeHTTP(matchRec, matchReq)
	if strings.Contains(matchRec.Body.String(), errMsgIPMismatch) {
		t.Errorf("GET /signup/verify from matching XFF unexpectedly blocked")
	}
	if !strings.Contains(matchRec.Body.String(), `name="code"`) {
		t.Errorf("GET /signup/verify from matching XFF missing code input")
	}

	// 3. 投稿 IP 記録: TrustProxy=true かつループバック/プライベート接続元なら右端非ループバック IP、
	//    公開アドレス接続元または TrustProxy=false なら RemoteAddr。
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "monasync.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if err := st.CreateUser(t.Context(), "alice", "K9#mP2$vL7@q", false); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := st.SetUserPostEnabled(t.Context(), "alice", true); err != nil {
		t.Fatalf("SetUserPostEnabled: %v", err)
	}
	threadURL := "https://egg.5ch.io/test/read.cgi/software/1740123456/"
	if _, err := st.AddThread(t.Context(), "alice", threadURL, "TPテスト", "★", 10); err != nil {
		t.Fatalf("AddThread: %v", err)
	}

	cfg := config.Config{
		User:        "user",
		Password:    "pass",
		DailyLimit:  99,
		DBPath:      dbPath,
		EnvAccounts: []config.EnvAccount{{Username: "user", Password: "pass", IsSuperAdmin: true}},
		TrustProxy:  true,
	}
	postSrv := New(cfg, st)
	postSrv.setPosterForTest(&stubPoster{
		postResult: &post.Result{Kind: post.KindSuccess, ThreadURL: threadURL, PostedBody: "本文"},
	})
	postH := postSrv.handler()
	aliceSess := loginSessionCookie(t, postSrv, "alice", "K9#mP2$vL7@q")

	doPost := func(remoteAddr, xff string) {
		t.Helper()
		form := url.Values{"csrf": {"tok"}, "url": {threadURL}, "message": {"本文"}}
		req := httptest.NewRequest(http.MethodPost, "http://example.local/threads/post", strings.NewReader(form.Encode()))
		req.RemoteAddr = remoteAddr
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", xff)
		req.AddCookie(aliceSess)
		req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "tok"})
		rec := httptest.NewRecorder()
		postH.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /threads/post = %d, want 303", rec.Code)
		}
	}

	doPost("127.0.0.1:50004", "1.1.1.1, 203.0.113.88")
	doPost("172.18.0.3:50005", "1.1.1.1, 203.0.113.89")
	doPost("8.8.8.8:50006", "203.0.113.90")
	postSrv.cfg.TrustProxy = false
	doPost("172.18.0.3:50007", "203.0.113.91")

	ips := readPostHistoryIPs(t, dbPath, "alice")
	if len(ips) != 4 {
		t.Fatalf("post_history count = %d, want 4", len(ips))
	}
	wantIPs := []string{"203.0.113.88", "203.0.113.89", "8.8.8.8", "172.18.0.3"}
	for i, want := range wantIPs {
		if ips[i] != want {
			t.Errorf("post_history IP[%d] = %q, want %q (all=%#v)", i, ips[i], want, ips)
		}
	}
}
