package post

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestEphemeralServiceConfirmCredentialsAndIsolation(t *testing.T) {
	prev := testAllowLoopback
	testAllowLoopback = true
	defer func() { testAllowLoopback = prev }()

	var mu sync.Mutex
	var seenCookies []string
	var bbsCalls int
	var loginCalls int

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/uplift/log":
			mu.Lock()
			loginCalls++
			mu.Unlock()
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), "bad%40") || strings.Contains(string(raw), "bad@") {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("<html>login failed</html>"))
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "EPHEMERAL_SID", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/donguri/login":
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), "bad%40") || strings.Contains(string(raw), "bad@") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "acorn", Value: "EPHEMERAL_ACORN", Path: "/"})
			w.WriteHeader(http.StatusFound)
		case "/test/bbs.cgi":
			mu.Lock()
			bbsCalls++
			call := bbsCalls
			seenCookies = append(seenCookies, r.Header.Get("Cookie"))
			mu.Unlock()
			if call == 1 {
				http.SetCookie(w, &http.Cookie{Name: "MonaTicket", Value: "TMP_TICKET_1", Path: "/"})
				w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
				b, _ := EncodeSJIS(`<html><head><title>書き込み確認</title></head><body>確認<form action="/test/bbs.cgi" method="post"><input type="hidden" name="key" value="1740123456"><input type="submit" name="submit" value="同意する"></form></body></html>`)
				_, _ = w.Write(b)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
			b, _ := EncodeSJIS(`<html><body>書きこみました</body></html>`)
			_, _ = w.Write(b)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	svc := NewEphemeralService()
	threadURL := server.URL + "/test/read.cgi/board/1740123456/"

	// 1. UPLIFT ログイン失敗時は未登録投稿へ劣化せずエラー停止し、bbs.cgi を叩かない。
	failRes, err := svc.PostWithOptions(t.Context(), threadURL, "", "", "本文", PostOptions{
		StrictCredentials: true,
		EphemeralUplift: &UpliftConfig{
			Email:    "bad@example.invalid",
			Password: "secret",
			LoginURL: server.URL + "/uplift/log",
		},
	})
	if err != nil {
		t.Fatalf("PostWithOptions(bad uplift): %v", err)
	}
	if failRes.Kind != KindError || !strings.Contains(failRes.Message, "UPLIFT") {
		t.Fatalf("bad uplift result = %+v, want KindError mentioning UPLIFT", failRes)
	}
	if bbsCalls != 0 {
		t.Fatalf("bbs.cgi called %d times on login failure, want 0", bbsCalls)
	}

	// 2. どんぐりログイン失敗時もエラー停止。
	dFailRes, err := svc.PostWithOptions(t.Context(), threadURL, "", "", "本文", PostOptions{
		StrictCredentials: true,
		EphemeralDonguri: &DonguriConfig{
			Email:    "bad@example.invalid",
			Password: "secret",
			LoginURL: server.URL + "/donguri/login",
		},
	})
	if err != nil {
		t.Fatalf("PostWithOptions(bad donguri): %v", err)
	}
	if dFailRes.Kind != KindError || !strings.Contains(dFailRes.Message, "どんぐり") {
		t.Fatalf("bad donguri result = %+v, want KindError mentioning どんぐり", dFailRes)
	}
	if bbsCalls != 0 {
		t.Fatalf("bbs.cgi called %d times on donguri failure, want 0", bbsCalls)
	}

	// 3. 成功 → 確認画面 → ConfirmPost で一時 jar と解決済み sid/acorn のみが引き継がれる。
	res, err := svc.PostWithOptions(t.Context(), threadURL, "", "", "本文", PostOptions{
		StrictCredentials: true,
		EphemeralUplift: &UpliftConfig{
			Email:    "ok@example.invalid",
			Password: "secret",
			LoginURL: server.URL + "/uplift/log",
		},
		EphemeralDonguri: &DonguriConfig{
			Email:    "ok@example.invalid",
			Password: "secret",
			LoginURL: server.URL + "/donguri/login",
		},
	})
	if err != nil {
		t.Fatalf("PostWithOptions(ok): %v", err)
	}
	if res.Kind != KindConfirmation || res.Confirmation == nil {
		t.Fatalf("expected confirmation, got %+v", res)
	}
	// pendingPost 内に平文資格情報が残っていないことを確認。
	svc.mu.Lock()
	pend := svc.pending[res.Confirmation.Token]
	svc.mu.Unlock()
	if pend == nil || pend.ephemeralSID != "EPHEMERAL_SID" || pend.ephemeralAcorn != "EPHEMERAL_ACORN" {
		t.Fatalf("unexpected pending ephemeral state: %+v", pend)
	}

	confRes, err := svc.ConfirmPost(t.Context(), res.Confirmation.Token)
	if err != nil {
		t.Fatalf("ConfirmPost: %v", err)
	}
	if confRes.Kind != KindSuccess {
		t.Fatalf("ConfirmPost result = %+v, want KindSuccess", confRes)
	}
	if len(seenCookies) != 2 {
		t.Fatalf("seenCookies len = %d, want 2", len(seenCookies))
	}
	if !strings.Contains(seenCookies[0], "sid=EPHEMERAL_SID") || !strings.Contains(seenCookies[0], "acorn=EPHEMERAL_ACORN") {
		t.Errorf("first submit cookies = %q", seenCookies[0])
	}
	if !strings.Contains(seenCookies[1], "MonaTicket=TMP_TICKET_1") ||
		!strings.Contains(seenCookies[1], "sid=EPHEMERAL_SID") ||
		!strings.Contains(seenCookies[1], "acorn=EPHEMERAL_ACORN") {
		t.Errorf("confirm submit cookies = %q", seenCookies[1])
	}

	// 4. 次の別送信には前回の cookie・sid・acorn が一切漏れない。
	loginBefore := loginCalls
	nextRes, err := svc.PostWithOptions(t.Context(), threadURL, "", "", "2回目", PostOptions{StrictCredentials: true})
	if err != nil {
		t.Fatalf("second PostWithOptions: %v", err)
	}
	if nextRes.Kind != KindSuccess {
		t.Fatalf("second submit result = %+v, want KindSuccess", nextRes)
	}
	if loginCalls != loginBefore {
		t.Errorf("second submit unexpectedly logged in again")
	}
	if len(seenCookies) != 3 {
		t.Fatalf("seenCookies len = %d, want 3", len(seenCookies))
	}
	if seenCookies[2] != "" {
		t.Errorf("cookies leaked across ephemeral submissions: %q", seenCookies[2])
	}
}

func TestEphemeralBrokenAcornDoesNotPanic(t *testing.T) {
	prev := testAllowLoopback
	testAllowLoopback = true
	defer func() { testAllowLoopback = prev }()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
		b, _ := EncodeSJIS(`<html><head><title>ＥＲＲＯＲ</title></head><body>ERROR: どんぐりが枯れてしまいました。 [broken_acorn]</body></html>`)
		_, _ = w.Write(b)
	}))
	defer server.Close()

	svc := NewEphemeralService()
	threadURL := server.URL + "/test/read.cgi/board/1740123456/"
	res, err := svc.PostWithOptions(t.Context(), threadURL, "", "", "本文", PostOptions{
		StrictCredentials: true,
		EphemeralDonguri:  &DonguriConfig{Acorn: "DEAD_ACORN"},
	})
	if err != nil {
		t.Fatalf("PostWithOptions: %v", err)
	}
	if res.Kind != KindError {
		t.Fatalf("expected KindError, got %+v", res)
	}
}

func TestEphemeralInvalidateClearsPending(t *testing.T) {
	svc := NewEphemeralService()
	tok, err := svc.storePendingWithState("https://example.invalid/t/1/", &extractedConfirmation{action: "https://example.invalid/bbs.cgi"}, false, false, false, nil, ephemeralState{active: true, sid: "S"})
	if err != nil {
		t.Fatalf("storePending: %v", err)
	}
	svc.Invalidate()
	res, err := svc.ConfirmPost(t.Context(), tok)
	if err != nil || res.Kind != KindError {
		t.Fatalf("ConfirmPost after Invalidate = (%+v, %v), want KindError", res, err)
	}
}

func TestEphemeralStaticTokenOnlyAndValidation(t *testing.T) {
	prev := testAllowLoopback
	testAllowLoopback = true
	defer func() { testAllowLoopback = prev }()

	var gotCookie string
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotCookie = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
		b, _ := EncodeSJIS(`<html><head><title>書きこみました。</title></head><body>書きこみが終わりました。</body></html>`)
		_, _ = w.Write(b)
	}))
	defer server.Close()

	svc := NewEphemeralService()
	threadURL := server.URL + "/test/read.cgi/board/1740123456/"

	// 1. 不正な文字（; や空白）を含む sid / acorn は送信前に拒否する。
	for _, tc := range []struct {
		name string
		opts PostOptions
	}{
		{"sid_semicolon", PostOptions{StrictCredentials: true, EphemeralUplift: &UpliftConfig{SID: "ABC; injected=1"}}},
		{"acorn_space", PostOptions{StrictCredentials: true, EphemeralDonguri: &DonguriConfig{Acorn: "DEAD BEEF"}}},
	} {
		res, err := svc.PostWithOptions(t.Context(), threadURL, "", "", "本文", tc.opts)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if res.Kind != KindError {
			t.Errorf("%s: got %+v, want KindError", tc.name, res)
		}
	}
	if hits != 0 {
		t.Fatalf("invalid cookie token must not hit upstream, got %d hits", hits)
	}

	// 2. SID のみ / acorn のみ（メール・パスワード空）で送信できる。
	res, err := svc.PostWithOptions(t.Context(), threadURL, "", "", "本文", PostOptions{
		StrictCredentials: true,
		EphemeralUplift:   &UpliftConfig{SID: "SID_ONLY_123"},
		EphemeralDonguri:  &DonguriConfig{Acorn: "ACORN_ONLY_456"},
	})
	if err != nil {
		t.Fatalf("static token post: %v", err)
	}
	if res.Kind != KindSuccess {
		t.Fatalf("static token post = %+v, want KindSuccess", res)
	}
	if !strings.Contains(gotCookie, "sid=SID_ONLY_123") || !strings.Contains(gotCookie, "acorn=ACORN_ONLY_456") {
		t.Errorf("got Cookie = %q, want sid and acorn", gotCookie)
	}
}
