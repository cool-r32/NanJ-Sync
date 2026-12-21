package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
)

func TestSettingsCheckFreshOnOpenSavedPerUser(t *testing.T) {
	srv := multiUserServer(t)
	ctx := context.Background()

	// alice は ON で保存するんや。
	form := url.Values{
		"default_view":        {"normal"},
		"font_size":           {"100"},
		"check_fresh_on_open": {"1"},
		"return":              {"settings"},
	}
	req := usersAuthedRequest(http.MethodPost, "/settings", "alice", "alice-pass", form)
	rec := httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("alice POST /settings = %d: %s", rec.Code, rec.Body.String())
	}
	if enabled, _ := srv.store.CheckFreshOnOpen(ctx, "alice"); !enabled {
		t.Fatal("alice check fresh on open = false, want true")
	}
	// bob は既定のままや。
	if enabled, _ := srv.store.CheckFreshOnOpen(ctx, "bob"); enabled {
		t.Fatal("bob check fresh on open = true, want default false")
	}

	// 設定画面にもチェック状態が出るんや。
	req = usersAuthedRequest(http.MethodGet, "/settings", "alice", "alice-pass", nil)
	rec = httptest.NewRecorder()
	srv.handleSettings(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, `name="check_fresh_on_open" value="1" checked`) {
		t.Fatal("settings page should show check_fresh_on_open checked for alice")
	}

	// 欄無しで保存したら OFF に戻るんや。
	form = url.Values{
		"default_view": {"normal"},
		"font_size":    {"100"},
		"return":       {"settings"},
	}
	req = usersAuthedRequest(http.MethodPost, "/settings", "alice", "alice-pass", form)
	rec = httptest.NewRecorder()
	srv.handleSettings(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("alice POST /settings (unchecked) = %d: %s", rec.Code, rec.Body.String())
	}
	if enabled, _ := srv.store.CheckFreshOnOpen(ctx, "alice"); enabled {
		t.Fatal("alice check fresh on open = true after unchecked save, want false")
	}
}

// cachedDatResult は seedViewerThread の Count=5 と揃った
// キャッシュや (最終レス番号 5)。seed の Count がキャッシュの
// 最終番号を追い越すと、ズレ検出時の取得 (§10.12) で OFF でも
// Fetch に落ちるから、「OFF はキャッシュだけ出す」の検証には
// 揃った状態が要るんや。
func cachedDatResult() *dat.Result {
	posts := []dat.Post{
		{Number: 1, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:15:30 ID:xxxxxxxx", Body: "キャッシュの本文"},
		{Number: 2, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:15:31 ID:xxxxxxxx", Body: "キャッシュの2レス目"},
		{Number: 3, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:15:32 ID:xxxxxxxx", Body: "キャッシュの3レス目"},
		{Number: 4, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:15:33 ID:xxxxxxxx", Body: "キャッシュの4レス目"},
		{Number: 5, Name: "名無しさん", Mail: "sage", Date: "2026/12/03(木) 20:15:34 ID:xxxxxxxx", Body: "キャッシュの5レス目"},
	}
	return &dat.Result{Thread: &dat.Thread{Title: "viewer thread", Posts: posts}, Source: dat.SourceDat}
}

func TestHandleThreadViewCheckFreshOnOpen(t *testing.T) {
	newServer := func(t *testing.T, stub stubDatFetcher) *Server {
		t.Helper()
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stub
		seedViewerThread(t, srv)
		return srv
	}
	getThread := func(t *testing.T, srv *Server) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/thread?url="+viewerThreadURL, nil)
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleThreadView(rec, req)
		return rec
	}

	t.Run("default OFF uses cache without Fetch", func(t *testing.T) {
		var fetchCalls, cachedCalls int
		srv := newServer(t, stubDatFetcher{result: sampleDatResult(), cached: cachedDatResult(), fetchCalls: &fetchCalls, cachedCalls: &cachedCalls})
		rec := getThread(t, srv)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, "キャッシュの本文") {
			t.Fatal("OFF should render the cached posts")
		}
		if fetchCalls != 0 {
			t.Fatalf("Fetch calls = %d, want 0 (cache hit, OFF)", fetchCalls)
		}
		if cachedCalls != 1 {
			t.Fatalf("FetchCached calls = %d, want 1", cachedCalls)
		}
	})

	t.Run("OFF without cache falls back to Fetch", func(t *testing.T) {
		var fetchCalls, cachedCalls int
		srv := newServer(t, stubDatFetcher{result: sampleDatResult(), fetchCalls: &fetchCalls, cachedCalls: &cachedCalls})
		rec := getThread(t, srv)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "body text") {
			t.Fatal("fallback should render the fetched posts")
		}
		if fetchCalls != 1 {
			t.Fatalf("Fetch calls = %d, want 1 (cache miss fallback)", fetchCalls)
		}
		if cachedCalls != 1 {
			t.Fatalf("FetchCached calls = %d, want 1", cachedCalls)
		}
	})

	t.Run("ON uses Fetch even with cache", func(t *testing.T) {
		var fetchCalls, cachedCalls int
		srv := newServer(t, stubDatFetcher{result: sampleDatResult(), cached: cachedDatResult(), fetchCalls: &fetchCalls, cachedCalls: &cachedCalls})
		if err := srv.store.SetCheckFreshOnOpen(context.Background(), "user", true); err != nil {
			t.Fatalf("SetCheckFreshOnOpen: %v", err)
		}
		rec := getThread(t, srv)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "body text") {
			t.Fatal("ON should render the fetched posts")
		}
		if fetchCalls != 1 {
			t.Fatalf("Fetch calls = %d, want 1 (ON)", fetchCalls)
		}
		if cachedCalls != 0 {
			t.Fatalf("FetchCached calls = %d, want 0 (ON skips the cache-only path)", cachedCalls)
		}
	})
}
