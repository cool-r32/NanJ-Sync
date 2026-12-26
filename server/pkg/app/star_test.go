package app

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
)

func TestHandleStarChange(t *testing.T) {
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	ctx := context.Background()

	egg := "https://egg.5ch.io/test/read.cgi/"
	threadURL := egg + "software/1001/"
	if _, err := srv.store.AddThread(ctx, "user", threadURL, "スレA", "★", 5); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	initRecord, _, _ := srv.store.GetThread(ctx, "user", threadURL)

	post := func(form url.Values, authed bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/threads/star", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if authed {
			req.Header.Set("Authorization", basicAuth("user", "pass"))
		}
		rec := httptest.NewRecorder()
		srv.handleStarChange(rec, req)
		return rec
	}

	// GET は 405 や。
	req := httptest.NewRequest(http.MethodGet, "/threads/star", nil)
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	rec := httptest.NewRecorder()
	srv.handleStarChange(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /threads/star = %d, want 405", rec.Code)
	}

	// 未認証は 401 や。
	rec = post(url.Values{"url": {threadURL}, "rank": {"3"}}, false)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth POST /threads/star = %d, want 401", rec.Code)
	}

	// 正常系: rank=3 -> ★★★, 303, 通知文あり, updated_at 不変。
	rec = post(url.Values{"url": {threadURL}, "rank": {"3"}}, true)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST rank=3: status = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	if got, want := rec.Header().Get("Location"), "/?message="+url.QueryEscape("星を「★★★」にしたで"); got != want {
		t.Fatalf("POST rank=3: Location = %q, want %q", got, want)
	}
	record, _, _ := srv.store.GetThread(ctx, "user", threadURL)
	if record.Dir != "★★★" {
		t.Fatalf("after rank=3: dir = %q, want ★★★", record.Dir)
	}
	if record.UpdatedAt != initRecord.UpdatedAt {
		t.Fatalf("after rank=3: updated_at = %q, want unchanged %q", record.UpdatedAt, initRecord.UpdatedAt)
	}

	// return_to=/?unread=1 なら未読表示へ戻るで。
	rec = post(url.Values{"url": {threadURL}, "rank": {"0"}, "return_to": {"/?unread=1"}}, true)
	if got, want := rec.Header().Get("Location"), "/?unread=1&message="+url.QueryEscape("星を「☆」にしたで"); got != want {
		t.Fatalf("POST unread return_to: Location = %q, want %q", got, want)
	}

	// 不正な return_to は / に落ちるで。
	rec = post(url.Values{"url": {threadURL}, "rank": {"5"}, "return_to": {"https://evil.example.com/"}}, true)
	if got, want := rec.Header().Get("Location"), "/?message="+url.QueryEscape("星を「★★★★★」にしたで"); got != want {
		t.Fatalf("POST evil return_to: Location = %q, want %q", got, want)
	}

	// 空 URL は 400 や。
	rec = post(url.Values{"url": {""}, "rank": {"2"}}, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST empty url: status = %d, want 400", rec.Code)
	}

	// 不正な rank は 400 で DB は変わらへん。
	for _, bad := range []string{"-1", "6", "abc", "+1", "1.5"} {
		rec = post(url.Values{"url": {threadURL}, "rank": {bad}}, true)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST rank=%q: status = %d, want 400", bad, rec.Code)
		}
	}
	record, _, _ = srv.store.GetThread(ctx, "user", threadURL)
	if record.Dir != "★★★★★" {
		t.Fatalf("after invalid ranks: dir = %q, want unchanged ★★★★★", record.Dir)
	}
	syncBeforeEmpty := record.Sync

	// rank が空文字の場合は変更せずリダイレクトする (カスタム Dir の保持選択肢)。
	rec = post(url.Values{"url": {threadURL}, "rank": {""}}, true)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("POST empty rank (/): code=%d location=%q, want 303 /", rec.Code, rec.Header().Get("Location"))
	}
	rec = post(url.Values{"url": {threadURL}, "rank": {""}, "return_to": {"/?unread=1"}}, true)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?unread=1" {
		t.Fatalf("POST empty rank (unread): code=%d location=%q, want 303 /?unread=1", rec.Code, rec.Header().Get("Location"))
	}
	record, _, _ = srv.store.GetThread(ctx, "user", threadURL)
	if record.Dir != "★★★★★" || record.Sync != syncBeforeEmpty || record.UpdatedAt != initRecord.UpdatedAt {
		t.Fatalf("after empty rank: record changed unexpectedly: %+v", record)
	}

	// 存在しない URL は 303 でメッセージ付き、変更なし。
	rec = post(url.Values{"url": {egg + "software/9999/"}, "rank": {"2"}}, true)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST missing url: status = %d, want 303", rec.Code)
	}
	if got, want := rec.Header().Get("Location"), "/?message="+url.QueryEscape("そのスレあらへんわ"); got != want {
		t.Fatalf("POST missing url: Location = %q, want %q", got, want)
	}
}

func TestHandleSyncStarScenariosEndToEnd(t *testing.T) {
	const threadURL = "https://example.com/test/read.cgi/board/700/"

	syncReqXML := func(syncNum, dir, read string) string {
		return `<?xml version="1.0" encoding="UTF-8"?>
<sync2ch_request sync_number="` + syncNum + `" client_id="0" client_name="ChMate" client_version="1.0" os="Android">
  <thread_group category="favorite">
    <dir name="` + dir + `">
      <thread url="` + threadURL + `" title="star sync thread" read="` + read + `" now="` + read + `" count="10"/>
    </dir>
  </thread_group>
</sync2ch_request>`
	}
	doLegacySync := func(t *testing.T, srv *Server, body string) syncxml.LegacyResponse {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/sync", strings.NewReader(body))
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleSync(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("/api/sync status = %d: %s", rec.Code, rec.Body.String())
		}
		var parsed syncxml.LegacyResponse
		if err := xml.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
			t.Fatalf("unmarshal legacy response: %v\n%s", err, rec.Body.String())
		}
		return parsed
	}
	findThreadDir := func(resp syncxml.LegacyResponse, target string) (string, string, bool) {
		for _, g := range resp.ThreadGroup {
			for _, d := range g.Dirs {
				for _, th := range d.Threads {
					if th.URL == target {
						return d.Name, th.State, true
					}
				}
			}
		}
		return "", "", false
	}

	t.Run("scenario_a_webui_star_survives_stale_legacy_sync", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

		doLegacySync(t, srv, syncReqXML("0", "★", "1"))

		// WebUI で星を ★★★★ (rank=4) に変更する。
		form := url.Values{"url": {threadURL}, "rank": {"4"}}
		req := httptest.NewRequest(http.MethodPost, "/threads/star", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", basicAuth("user", "pass"))
		rec := httptest.NewRecorder()
		srv.handleStarChange(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /threads/star status = %d", rec.Code)
		}

		// 古い sync_number=1 と古い Dir=★ で同期する。
		resp := doLegacySync(t, srv, syncReqXML("1", "★", "1"))
		dirName, state, ok := findThreadDir(resp, threadURL)
		if !ok {
			t.Fatalf("thread missing from legacy response: %+v", resp)
		}
		if dirName != "★★★★" || state != "u" {
			t.Fatalf("legacy response thread = (dir=%q, state=%q), want (★★★★, u)", dirName, state)
		}
		stored, _, _ := srv.store.GetThread(context.Background(), "user", threadURL)
		if stored.Dir != "★★★★" {
			t.Fatalf("DB dir = %q, want ★★★★", stored.Dir)
		}
	})

	t.Run("scenario_b_chmate_star_change_applies_without_server_change", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

		doLegacySync(t, srv, syncReqXML("0", "★", "1"))
		resp := doLegacySync(t, srv, syncReqXML("1", "★★★", "1"))
		dirName, _, ok := findThreadDir(resp, threadURL)
		if !ok || dirName != "★★★" {
			t.Fatalf("legacy response thread = (dir=%q, ok=%v), want ★★★", dirName, ok)
		}
		stored, _, _ := srv.store.GetThread(context.Background(), "user", threadURL)
		if stored.Dir != "★★★" {
			t.Fatalf("DB dir = %q, want ★★★", stored.Dir)
		}
	})

	t.Run("scenario_c_normal_sync_without_star_change", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)

		doLegacySync(t, srv, syncReqXML("0", "★★", "1"))
		resp := doLegacySync(t, srv, syncReqXML("1", "★★", "4"))
		dirName, state, ok := findThreadDir(resp, threadURL)
		if !ok || dirName != "★★" || state != "a" {
			t.Fatalf("legacy response thread = (dir=%q, state=%q, ok=%v), want (★★, a, true)", dirName, state, ok)
		}
		stored, _, _ := srv.store.GetThread(context.Background(), "user", threadURL)
		if stored.Dir != "★★" || stored.Read != 4 {
			t.Fatalf("DB record = %+v, want dir=★★ read=4", stored)
		}
	})
}

func TestThreadCardStarSelect(t *testing.T) {
	// 純粋な星ランク (0/1/5) は 6 択で現在値のみ selected、保持選択肢なし。
	for _, tc := range []struct {
		dir      string
		wantRank string
	}{
		{"☆", "0"},
		{"★", "1"},
		{"★★★★★", "5"},
	} {
		html, err := renderThreadCard(store.ThreadRecord{
			URL:   "https://egg.5ch.io/test/read.cgi/software/1001/",
			Title: "星テスト",
			Dir:   tc.dir,
			Read:  1, Now: 1, Count: 5,
		}, "tok-123", nil, true)
		if err != nil {
			t.Fatalf("renderThreadCard(%q): %v", tc.dir, err)
		}
		body := string(html)
		start := strings.Index(body, `<form class="star-form"`)
		if start < 0 {
			t.Fatalf("missing star-form for %q", tc.dir)
		}
		end := strings.Index(body[start:], `</form>`)
		starForm := body[start : start+end]
		for _, want := range []string{
			`method="post" action="/threads/star"`,
			`<input type="hidden" name="csrf" value="tok-123">`,
			`<input type="hidden" name="return_to" value="/?unread=1">`,
			`<input type="hidden" name="url" value="https://egg.5ch.io/test/read.cgi/software/1001/">`,
			`<select name="rank" aria-label="星">`,
			`<option value="` + tc.wantRank + `" selected>`,
		} {
			if !strings.Contains(starForm, want) {
				t.Errorf("dir=%q star form missing %q:\n%s", tc.dir, want, starForm)
			}
		}
		if strings.Contains(starForm, `<option value=""`) {
			t.Errorf("dir=%q pure star form must not contain empty keep option:\n%s", tc.dir, starForm)
		}
		for _, wantOpt := range []string{"☆", "★", "★★", "★★★", "★★★★", "★★★★★"} {
			if !strings.Contains(starForm, ">"+wantOpt+"</option>") {
				t.Errorf("dir=%q star form missing option label %q:\n%s", tc.dir, wantOpt, starForm)
			}
		}
		if got := strings.Count(starForm, " selected"); got != 1 {
			t.Errorf("dir=%q selected count = %d, want 1", tc.dir, got)
		}
	}

	// カスタム Dir は先頭に保持選択肢 (value="" selected, 表示=現在値) を置く。
	customHTML, err := renderThreadCard(store.ThreadRecord{
		URL:   "https://egg.5ch.io/test/read.cgi/software/1002/",
		Title: "カスタムDir",
		Dir:   "メモ",
		Read:  1, Now: 1, Count: 5,
	}, "tok-456", nil, false)
	if err != nil {
		t.Fatalf("renderThreadCard(custom): %v", err)
	}
	body := string(customHTML)
	start := strings.Index(body, `<form class="star-form"`)
	end := strings.Index(body[start:], `</form>`)
	starForm := body[start : start+end]
	if !strings.Contains(starForm, `<option value="" selected>メモ</option>`) {
		t.Errorf("custom dir missing keep option:\n%s", starForm)
	}
	if strings.Index(starForm, `<option value="" selected>メモ</option>`) > strings.Index(starForm, `<option value="0">☆</option>`) {
		t.Errorf("custom dir keep option must come first:\n%s", starForm)
	}
	if got := strings.Count(starForm, " selected"); got != 1 {
		t.Errorf("custom dir selected count = %d, want 1", got)
	}
	if !strings.Contains(starForm, `<input type="hidden" name="return_to" value="/">`) {
		t.Errorf("list return_to should be /:\n%s", starForm)
	}

	// 一覧以外のページ（ゴミ箱・スレ・板）には星フォームを出さない。
	srv := newBoardTestServer(t)
	_, _, trashBody := doGet(t, srv, "/trash", srv.handleTrashPage)
	if strings.Contains(trashBody, `action="/threads/star"`) {
		t.Errorf("trash page should not contain star form")
	}
	_, _, boardBody := doGet(t, srv, "/board?from="+url.QueryEscape(viewerThreadURL), srv.handleBoardPage)
	if strings.Contains(boardBody, `action="/threads/star"`) {
		t.Errorf("board page should not contain star form")
	}
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	threadBody := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	if strings.Contains(threadBody, `action="/threads/star"`) {
		t.Errorf("thread page should not contain star form")
	}
}
