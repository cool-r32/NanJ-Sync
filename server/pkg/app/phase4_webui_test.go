package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/post"
	"github.com/romtenma/monasync/pkg/store"
)

type stubConfirmPoster struct {
	confirm *post.Result
}

func (p *stubConfirmPoster) Post(context.Context, string, string, string, string) (*post.Result, error) {
	return p.confirm, nil
}
func (p *stubConfirmPoster) PostWithOptions(context.Context, string, string, string, string, post.PostOptions) (*post.Result, error) {
	return p.confirm, nil
}
func (p *stubConfirmPoster) Confirm(context.Context, string) (*post.Result, error) {
	return p.confirm, nil
}
func (p *stubConfirmPoster) CreateThread(context.Context, string, string, string, string, string, post.PostOptions) (*post.Result, error) {
	return p.confirm, nil
}
func (p *stubConfirmPoster) UpliftEnabled() bool  { return false }
func (p *stubConfirmPoster) DonguriEnabled() bool { return false }
func (p *stubConfirmPoster) Invalidate()          {}

type stubStaticDat struct {
	res *dat.Result
}

func (d *stubStaticDat) Fetch(context.Context, string) (*dat.Result, error) { return d.res, nil }
func (d *stubStaticDat) FetchCached(context.Context, string) (*dat.Result, bool, error) {
	return d.res, true, nil
}

func TestPhase4ConfirmPageSetsCSPAndRejectsCrossSiteBoardAndMenu(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	threadURL := "https://egg.5ch.io/test/read.cgi/software/1740123456/"
	_, _ = st.AddThread(context.Background(), "admin", threadURL, "テストスレ", "★", 10)

	srv := New(config.Config{User: "admin", Password: "secret"}, st)
	srv.poster.factory = func(string) (threadPoster, error) {
		return &stubConfirmPoster{
			confirm: &post.Result{
				Kind:      post.KindConfirmation,
				ThreadURL: threadURL,
				Message:   "確認やで",
				Confirmation: &post.Confirmation{
					Token:       "tok1",
					BodyHTML:    "<p>確認本文</p>",
					SubmitLabel: "書き込む",
				},
			},
		}, nil
	}
	h := srv.handler()

	// POST /threads/post -> 確認画面に CSP ヘッダが付くこと
	adminSess := loginSessionCookie(t, srv, "admin", "secret")
	form := url.Values{"url": {threadURL}, "message": {"本文"}, "csrf": {"c1"}}
	req := httptest.NewRequest(http.MethodPost, "http://example.local/threads/post", strings.NewReader(form.Encode()))
	req.AddCookie(adminSess)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "c1"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'none'") {
		t.Fatalf("confirmation page missing strict CSP: %q", csp)
	}

	// /board と /boards/menu が cross-site GET を 403 拒否すること
	for _, path := range []string{
		"/board?boardurl=https://egg.5ch.io/software/",
		"/boards/menu",
	} {
		r := httptest.NewRequest(http.MethodGet, "http://example.local"+path, nil)
		r.AddCookie(adminSess)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("cross-site GET %s status = %d, want 403", path, w.Code)
		}
	}
}

func TestPhase4UpdateThreadRejectsNegativeAndFreshStatusNoStore(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	threadURL := "https://egg.5ch.io/test/read.cgi/software/1740123456/"
	_, _ = st.AddThread(context.Background(), "admin", threadURL, "テスト", "★", 10)
	srv := New(config.Config{User: "admin", Password: "secret"}, st)
	h := srv.handler()

	adminSess := loginSessionCookie(t, srv, "admin", "secret")
	form := url.Values{"url": {threadURL}, "read": {"-5"}, "now": {"0"}, "count": {"10"}, "csrf": {"c1"}}
	req := httptest.NewRequest(http.MethodPost, "http://example.local/threads/update", strings.NewReader(form.Encode()))
	req.AddCookie(adminSess)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "c1"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("negative read update status = %d, want 400", rec.Code)
	}

	statusReq := httptest.NewRequest(http.MethodGet, "http://example.local/threads/check-fresh/status", nil)
	statusReq.AddCookie(adminSess)
	statusRec := httptest.NewRecorder()
	h.ServeHTTP(statusRec, statusReq)
	if cc := statusRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("fresh status Cache-Control = %q, want no-store", cc)
	}
}

func TestPhase4ViewerNGPopupWithoutPostingAndNGReturnToAndAboonCount(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	threadURL := "https://egg.5ch.io/test/read.cgi/software/1740123456/"
	_, _ = st.AddThread(context.Background(), "admin", threadURL, "テスト", "★", 1)

	srv := New(config.Config{User: "admin", Password: "secret"}, st)
	// posterFactory = nil (投稿無効) でも NG ポップアップが出ること
	srv.dat = &stubStaticDat{
		res: &dat.Result{
			Thread: &dat.Thread{
				Title: "テスト",
				Posts: []dat.Post{{Number: 1, Name: "名無し", Date: "2026/12/01 ID:abc", Body: "本文"}},
			},
			Source: dat.SourceDat,
		},
	}
	h := srv.handler()

	adminSess := loginSessionCookie(t, srv, "admin", "secret")
	req := httptest.NewRequest(http.MethodGet, "http://example.local/thread?url="+url.QueryEscape(threadURL), nil)
	req.AddCookie(adminSess)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `id="reply-popup-ng-form"`) {
		t.Fatal("NG popup form missing when posting is disabled")
	}

	// NG 追加の return_to が ?view=tree&url=... を許可し、古い message= を除去すること
	ret := "/thread?view=tree&url=" + url.QueryEscape(threadURL) + "&message=olderr#res1"
	form := url.Values{"kind": {"id"}, "value": {"abc"}, "return_to": {ret}, "csrf": {"c1"}}
	ngReq := httptest.NewRequest(http.MethodPost, "http://example.local/settings/ng/add", strings.NewReader(form.Encode()))
	ngReq.AddCookie(adminSess)
	ngReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ngReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "c1"})
	ngRec := httptest.NewRecorder()
	h.ServeHTTP(ngRec, ngReq)
	loc := ngRec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/thread?") || strings.Contains(loc, "olderr") || !strings.HasSuffix(loc, "#res1") {
		t.Fatalf("NG redirect Location = %q, want /thread?...#res1 without stale message", loc)
	}

	// applyAboon が Context コピーを二重計上しないこと
	vps := []viewerPost{
		{Number: 5, Context: false},
		{Number: 5, Context: true},
		{Number: 5, Context: true},
	}
	_, cnt := applyAboon(vps, map[int]bool{5: true})
	if cnt != 1 {
		t.Fatalf("applyAboon count = %d, want 1 (context copies must not be double-counted)", cnt)
	}
}

func TestPhase4NextThreadTitleOverflowAndShowArchivedNeighbors(t *testing.T) {
	if got := nextThreadTitle("Part 99999999999999999999"); got != "Part 100000000000000000000" {
		t.Fatalf("large digits nextThreadTitle = %q", got)
	}
	if got := nextThreadTitle("スレ Part01"); got != "スレ Part02" {
		t.Fatalf("leading zero nextThreadTitle = %q, want スレ Part02", got)
	}
	if got := nextThreadTitle("   "); got != "" {
		t.Fatalf("empty nextThreadTitle = %q, want empty", got)
	}

	threads := []store.ThreadRecord{
		{URL: "u1", Title: "A", Dir: "★", Read: 10, Count: 20},
		{URL: "u2", Title: "B", Dir: "★", Read: 10, Count: 20, Archived: true},
		{URL: "u3", Title: "C", Dir: "★", Read: 10, Count: 20},
	}
	_, next := findUnreadNeighborsFiltered(threads, "u1", false)
	if next == nil || next.URL != "u3" {
		t.Fatalf("next unread with showArchived=false = %+v, want u3 (skipping dead u2)", next)
	}
}
