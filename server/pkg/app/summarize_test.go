package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/llm"
	"github.com/romtenma/monasync/pkg/syncxml"
)

type stubSummarizer struct {
	mu     sync.Mutex
	fn     func(ctx context.Context, input llm.SummarizeInput) (string, error)
	inputs []llm.SummarizeInput
}

func (s *stubSummarizer) Summarize(ctx context.Context, input llm.SummarizeInput) (string, error) {
	s.mu.Lock()
	s.inputs = append(s.inputs, input)
	fn := s.fn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, input)
	}
	return "- 要約結果", nil
}

func newSummarizeTestServer(t *testing.T, sum threadSummarizer) *Server {
	t.Helper()
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	srv.llm = sum
	seedViewerThread(t, srv)
	return srv
}

func postSummarizeCSRF(t *testing.T, h http.Handler, username, password string, form url.Values, secFetchSite string) *httptest.ResponseRecorder {
	t.Helper()
	const token = "test-csrf-token-1234"
	formCopy := url.Values{}
	for k, v := range form {
		formCopy[k] = v
	}
	formCopy.Set("csrf", token)
	req := httptest.NewRequest(http.MethodPost, "/threads/summarize", strings.NewReader(formCopy.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", token)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: token})
	if username != "" {
		req.Header.Set("Authorization", basicAuth(username, password))
	}
	if secFetchSite != "" {
		req.Header.Set("Sec-Fetch-Site", secFetchSite)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func waitSummarizeDone(t *testing.T, srv *Server, username, password, jobID string) summarizeStatusResponse {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		req := httptest.NewRequest(http.MethodGet, "/threads/summarize/status?job_id="+url.QueryEscape(jobID), nil)
		req.Header.Set("Authorization", basicAuth(username, password))
		rec := httptest.NewRecorder()
		srv.handleSummarizeStatus(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status endpoint = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", cc)
		}
		var resp summarizeStatusResponse
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
			t.Fatalf("decode status: %v", err)
		}
		if resp.Status != summarizeStatusRunning {
			return resp
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("summarize job %s did not finish in time", jobID)
	return summarizeStatusResponse{}
}

func TestViewerSummarizeButtonVisibility(t *testing.T) {
	t.Run("hidden when llm disabled", func(t *testing.T) {
		srv := newSummarizeTestServer(t, nil)
		body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
		if strings.Contains(body, `id="summarize-btn"`) || strings.Contains(body, `id="summarize-all-btn"`) {
			t.Error("buttons must not render when LLM is not configured")
		}
	})

	t.Run("fully read shows all button only", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		srv.llm = &stubSummarizer{}
		seedViewerThreadRead(t, srv, 5, 5)
		body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
		if strings.Contains(body, `id="summarize-btn"`) {
			t.Error("unread button must not render on fully read thread")
		}
		if !strings.Contains(body, `id="summarize-all-btn"`) || !strings.Contains(body, "スレ全体を AI 要約するで") {
			t.Error("all button must render on fully read thread")
		}
	})

	t.Run("filtered view shows all button only", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		srv.llm = &stubSummarizer{}
		seedViewerThreadRead(t, srv, 2, 5)
		body := getThreadView(t, srv, "/thread?url="+viewerThreadURL+"&filter=id&fv=xxxxxxxx")
		if strings.Contains(body, `id="summarize-btn"`) {
			t.Error("unread button must not render on filtered view")
		}
		if !strings.Contains(body, `id="summarize-all-btn"`) {
			t.Error("all button must render on filtered view")
		}
	})

	t.Run("shown with both buttons when unread", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		srv.llm = &stubSummarizer{}
		seedViewerThreadRead(t, srv, 2, 5)
		body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
		if !strings.Contains(body, `id="summarize-btn"`) || !strings.Contains(body, `data-start="3"`) {
			t.Errorf("expected summarize button with data-start=3")
		}
		if !strings.Contains(body, "未読分を AI 要約するで") {
			t.Errorf("missing expected unread button label")
		}
		if !strings.Contains(body, `id="summarize-all-btn"`) || !strings.Contains(body, "スレ全体を AI 要約するで") {
			t.Errorf("missing expected all button")
		}
	})

	t.Run("shown with start=1 on first open", func(t *testing.T) {
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: sampleDatResult()}
		srv.llm = &stubSummarizer{}
		seedViewerThreadRead(t, srv, 0, 5)
		body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
		if !strings.Contains(body, `id="summarize-btn"`) || !strings.Contains(body, `data-start="1"`) {
			t.Errorf("expected summarize button with data-start=1 on first open")
		}
	})
}

func TestSummarizeSecurityAndValidation(t *testing.T) {
	srv := newSummarizeTestServer(t, &stubSummarizer{})
	h := srv.handler()

	// Auth required
	rec := postSummarizeCSRF(t, h, "", "", url.Values{"url": {viewerThreadURL}, "start": {"1"}}, "same-origin")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no auth: status = %d, want 401", rec.Code)
	}

	// CSRF required
	req := httptest.NewRequest(http.MethodPost, "/threads/summarize", strings.NewReader("url="+url.QueryEscape(viewerThreadURL)+"&start=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", basicAuth("user", "pass"))
	csrfRec := httptest.NewRecorder()
	h.ServeHTTP(csrfRec, req)
	if csrfRec.Code != http.StatusForbidden {
		t.Errorf("no csrf: status = %d, want 403", csrfRec.Code)
	}

	// Cross-site blocked
	rec = postSummarizeCSRF(t, h, "user", "pass", url.Values{"url": {viewerThreadURL}, "start": {"1"}}, "cross-site")
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-site: status = %d, want 403", rec.Code)
	}

	// Non-favorite thread rejected
	rec = postSummarizeCSRF(t, h, "user", "pass", url.Values{"url": {"https://example.com/test/read.cgi/board/999/"}, "start": {"1"}}, "same-origin")
	if rec.Code != http.StatusNotFound {
		t.Errorf("non-favorite: status = %d, want 404", rec.Code)
	}

	// Out-of-range start rejected
	for _, start := range []string{"0", "-1", "abc", "6"} {
		rec = postSummarizeCSRF(t, h, "user", "pass", url.Values{"url": {viewerThreadURL}, "start": {start}}, "same-origin")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("start=%q: status = %d, want 400", start, rec.Code)
		}
	}

	// Invalid mode rejected
	rec = postSummarizeCSRF(t, h, "user", "pass", url.Values{"url": {viewerThreadURL}, "mode": {"invalid"}}, "same-origin")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid mode: status = %d, want 400", rec.Code)
	}
}

func TestSummarizeAsyncFlowAndPlainText(t *testing.T) {
	sum := &stubSummarizer{
		fn: func(_ context.Context, input llm.SummarizeInput) (string, error) {
			return "- 要点A\n- 要点B", nil
		},
	}
	srv := newSummarizeTestServer(t, sum)
	rec := postSummarizeCSRF(t, srv.handler(), "user", "pass", url.Values{"url": {viewerThreadURL}, "start": {"3"}}, "same-origin")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("start Cache-Control = %q, want no-store", cc)
	}
	var started struct {
		JobID string `json:"job_id"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&started); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	if len(started.JobID) < 32 {
		t.Fatalf("job_id %q too short", started.JobID)
	}

	done := waitSummarizeDone(t, srv, "user", "pass", started.JobID)
	if done.Status != summarizeStatusDone || done.Summary != "- 要点A\n- 要点B" {
		t.Fatalf("done = %+v", done)
	}
	if done.TotalUnread != 3 || done.UsedPosts != 3 || done.Truncated {
		t.Fatalf("counts = %+v, want 3/3/false", done)
	}
	sum.mu.Lock()
	defer sum.mu.Unlock()
	if len(sum.inputs) != 1 || len(sum.inputs[0].Posts) != 3 {
		t.Fatalf("llm inputs = %+v", sum.inputs)
	}
	if sum.inputs[0].Posts[0].Number != 3 {
		t.Fatalf("first post number = %d, want 3", sum.inputs[0].Posts[0].Number)
	}
}

func TestSummarizeTruncatesToNewest200Posts(t *testing.T) {
	posts := make([]dat.Post, 0, 250)
	for i := 1; i <= 250; i++ {
		posts = append(posts, dat.Post{Number: i, Name: "名無しさん", Body: fmt.Sprintf("レス%d", i)})
	}
	sum := &stubSummarizer{}
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: &dat.Result{Thread: &dat.Thread{Title: "大スレ", Posts: posts}, Source: dat.SourceDat}}
	srv.llm = sum
	seedViewerThreadRead(t, srv, 10, 250)

	rec := postSummarizeCSRF(t, srv.handler(), "user", "pass", url.Values{"url": {viewerThreadURL}, "start": {"11"}}, "same-origin")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var started struct {
		JobID string `json:"job_id"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&started)
	done := waitSummarizeDone(t, srv, "user", "pass", started.JobID)
	if !done.Truncated || done.TotalUnread != 240 || done.UsedPosts != 200 {
		t.Fatalf("done = %+v, want truncated=true total=240 used=200", done)
	}
	sum.mu.Lock()
	defer sum.mu.Unlock()
	if got := sum.inputs[0].Posts[0].Number; got != 51 {
		t.Errorf("first sent post = %d, want 51 (newest 200 of 11..250)", got)
	}
	if got := sum.inputs[0].Posts[199].Number; got != 250 {
		t.Errorf("last sent post = %d, want 250", got)
	}
}

func TestSummarizeUserIsolationAndConcurrencyLimits(t *testing.T) {
	gate := make(chan struct{})
	sum := &stubSummarizer{
		fn: func(_ context.Context, _ llm.SummarizeInput) (string, error) {
			<-gate
			return "ok", nil
		},
	}
	st := openAppTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	srv := New(config.Config{User: "admin", Password: "admin-pass", DailyLimit: 99}, st)
	srv.dat = stubDatFetcher{result: sampleDatResult()}
	srv.llm = sum
	ctx := context.Background()
	for _, u := range []struct{ name, pass string }{
		{"alice", "alice-pass"},
		{"bob", "bob-pass"},
		{"carol", "carol-pass"},
	} {
		if err := st.CreateUser(ctx, u.name, u.pass, false); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.name, err)
		}
		req := syncxml.Request{
			SyncNumber: 0,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: viewerThreadURL, Title: "viewer thread", Read: 1, Now: 1, Count: 5},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
		}
		if _, _, err := st.ReplaceSnapshot(ctx, u.name, req, 99); err != nil {
			t.Fatalf("seed(%s): %v", u.name, err)
		}
	}

	h := srv.handler()
	recA := postSummarizeCSRF(t, h, "alice", "alice-pass", url.Values{"url": {viewerThreadURL}, "start": {"2"}}, "same-origin")
	if recA.Code != http.StatusAccepted {
		t.Fatalf("alice start = %d, want 202", recA.Code)
	}
	var startedA struct {
		JobID string `json:"job_id"`
	}
	_ = json.NewDecoder(recA.Body).Decode(&startedA)

	// 同一ユーザーの同時2件目は 429
	recA2 := postSummarizeCSRF(t, h, "alice", "alice-pass", url.Values{"url": {viewerThreadURL}, "start": {"2"}}, "same-origin")
	if recA2.Code != http.StatusTooManyRequests {
		t.Errorf("alice second concurrent = %d, want 429", recA2.Code)
	}

	// 他ユーザーから alice のジョブは引けない (404)
	statusReq := httptest.NewRequest(http.MethodGet, "/threads/summarize/status?job_id="+url.QueryEscape(startedA.JobID), nil)
	statusReq.Header.Set("Authorization", basicAuth("bob", "bob-pass"))
	statusRec := httptest.NewRecorder()
	srv.handleSummarizeStatus(statusRec, statusRecWriterCheck(statusRec, statusReq))
	if statusRec.Code != http.StatusNotFound {
		t.Errorf("bob reading alice job = %d, want 404", statusRec.Code)
	}

	// 全体2件目 (bob) は OK、3件目 (carol) は 429
	recB := postSummarizeCSRF(t, h, "bob", "bob-pass", url.Values{"url": {viewerThreadURL}, "start": {"2"}}, "same-origin")
	if recB.Code != http.StatusAccepted {
		t.Fatalf("bob start = %d, want 202", recB.Code)
	}
	recC := postSummarizeCSRF(t, h, "carol", "carol-pass", url.Values{"url": {viewerThreadURL}, "start": {"2"}}, "same-origin")
	if recC.Code != http.StatusTooManyRequests {
		t.Errorf("carol third global concurrent = %d, want 429", recC.Code)
	}

	close(gate)
	doneA := waitSummarizeDone(t, srv, "alice", "alice-pass", startedA.JobID)
	if doneA.Status != summarizeStatusDone {
		t.Fatalf("alice done = %+v", doneA)
	}

	// ユーザー削除相当でジョブが消える
	srv.forgetSummarizeJobs("alice")
	afterDelReq := httptest.NewRequest(http.MethodGet, "/threads/summarize/status?job_id="+url.QueryEscape(startedA.JobID), nil)
	afterDelReq.Header.Set("Authorization", basicAuth("alice", "alice-pass"))
	afterDelRec := httptest.NewRecorder()
	srv.handleSummarizeStatus(afterDelRec, afterDelReq)
	if afterDelRec.Code != http.StatusNotFound {
		t.Errorf("after forgetSummarizeJobs: status = %d, want 404", afterDelRec.Code)
	}
}

func statusRecWriterCheck(_ *httptest.ResponseRecorder, req *http.Request) *http.Request {
	return req
}

func TestSummarizeErrorReported(t *testing.T) {
	sum := &stubSummarizer{
		fn: func(_ context.Context, _ llm.SummarizeInput) (string, error) {
			return "", errors.New("LLM サーバーに接続できへんかったわ")
		},
	}
	srv := newSummarizeTestServer(t, sum)
	rec := postSummarizeCSRF(t, srv.handler(), "user", "pass", url.Values{"url": {viewerThreadURL}, "start": {"2"}}, "same-origin")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	var started struct {
		JobID string `json:"job_id"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&started)
	done := waitSummarizeDone(t, srv, "user", "pass", started.JobID)
	if done.Status != summarizeStatusError || !strings.Contains(done.Error, "接続できへんかった") {
		t.Fatalf("done = %+v, want error status with message", done)
	}
}

func TestSummarizeAllModeSendsFullThreadWithoutCap(t *testing.T) {
	t.Run("sends post 1..end even when thread has unread", func(t *testing.T) {
		sum := &stubSummarizer{
			fn: func(_ context.Context, input llm.SummarizeInput) (string, error) {
				return "- 全体要点", nil
			},
		}
		srv := newSummarizeTestServer(t, sum)
		// seedViewerThread は read=2, count=5（未読あり）やが、mode=all は 1..5 を送るで。
		rec := postSummarizeCSRF(t, srv.handler(), "user", "pass", url.Values{"url": {viewerThreadURL}, "mode": {"all"}}, "same-origin")
		if rec.Code != http.StatusAccepted {
			t.Fatalf("start status = %d, want 202: %s", rec.Code, rec.Body.String())
		}
		var started struct {
			JobID string `json:"job_id"`
			Mode  string `json:"mode"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&started); err != nil {
			t.Fatalf("decode start: %v", err)
		}
		if started.Mode != summarizeModeAll {
			t.Fatalf("start mode = %q, want all", started.Mode)
		}
		done := waitSummarizeDone(t, srv, "user", "pass", started.JobID)
		if done.Status != summarizeStatusDone || done.Mode != summarizeModeAll {
			t.Fatalf("done = %+v", done)
		}
		if done.TotalPosts != 5 || done.TotalUnread != 0 || done.UsedPosts != 5 || done.Truncated {
			t.Fatalf("counts = %+v, want total_posts=5 total_unread=0 used=5 truncated=false", done)
		}
		sum.mu.Lock()
		defer sum.mu.Unlock()
		if len(sum.inputs) != 1 || sum.inputs[0].Mode != llm.SummarizeModeAll {
			t.Fatalf("llm inputs = %+v", sum.inputs)
		}
		if len(sum.inputs[0].Posts) != 5 || sum.inputs[0].Posts[0].Number != 1 || sum.inputs[0].Posts[4].Number != 5 {
			t.Fatalf("sent posts = %+v, want 1..5", sum.inputs[0].Posts)
		}
	})

	t.Run("sends all 260 posts without truncation and separates status JSON keys", func(t *testing.T) {
		posts := make([]dat.Post, 0, 260)
		for i := 1; i <= 260; i++ {
			posts = append(posts, dat.Post{Number: i, Name: "名無しさん", Body: fmt.Sprintf("レス%d", i)})
		}
		sum := &stubSummarizer{}
		st := openAppTestStore(t)
		t.Cleanup(func() { _ = st.Close() })
		srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
		srv.dat = stubDatFetcher{result: &dat.Result{Thread: &dat.Thread{Title: "大スレ", Posts: posts}, Source: dat.SourceDat}}
		srv.llm = sum
		seedViewerThreadRead(t, srv, 260, 260) // 全既読スレ

		rec := postSummarizeCSRF(t, srv.handler(), "user", "pass", url.Values{"url": {viewerThreadURL}, "mode": {"all"}}, "same-origin")
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
		}
		var started struct {
			JobID string `json:"job_id"`
		}
		_ = json.NewDecoder(rec.Body).Decode(&started)
		done := waitSummarizeDone(t, srv, "user", "pass", started.JobID)
		if done.Truncated || done.Mode != summarizeModeAll || done.TotalPosts != 260 || done.TotalUnread != 0 || done.UsedPosts != 260 {
			t.Fatalf("done = %+v, want mode=all truncated=false total_posts=260 total_unread=0 used=260", done)
		}
		// 生 JSON で total_unread が含まれず total_posts / used_posts / truncated が期待どおりであることを確認するで。
		statusReq := httptest.NewRequest(http.MethodGet, "/threads/summarize/status?job_id="+url.QueryEscape(started.JobID), nil)
		statusReq.Header.Set("Authorization", basicAuth("user", "pass"))
		statusRec := httptest.NewRecorder()
		srv.handleSummarizeStatus(statusRec, statusReq)
		raw := statusRec.Body.String()
		if strings.Contains(raw, `"total_unread"`) || !strings.Contains(raw, `"total_posts":260`) || !strings.Contains(raw, `"used_posts":260`) || !strings.Contains(raw, `"truncated":false`) {
			t.Errorf("all mode JSON unexpected: %s", raw)
		}

		sum.mu.Lock()
		defer sum.mu.Unlock()
		if len(sum.inputs) != 1 || len(sum.inputs[0].Posts) != 260 {
			t.Fatalf("sent posts count = %d, want 260", len(sum.inputs[0].Posts))
		}
		if got := sum.inputs[0].Posts[0].Number; got != 1 {
			t.Errorf("first sent post = %d, want 1", got)
		}
		if got := sum.inputs[0].Posts[259].Number; got != 260 {
			t.Errorf("last sent post = %d, want 260", got)
		}
	})
}

func TestSummarizeTimeoutByMode(t *testing.T) {
	if got := summarizeTimeoutForMode(summarizeModeUnread); got != 120*time.Second {
		t.Fatalf("unread timeout = %s, want 120s", got)
	}
	if got := summarizeTimeoutForMode(""); got != 120*time.Second {
		t.Fatalf("default timeout = %s, want 120s", got)
	}
	if got := summarizeTimeoutForMode(summarizeModeAll); got != 600*time.Second {
		t.Fatalf("all timeout = %s, want 600s", got)
	}
	if summarizeTimeoutForMode(summarizeModeUnread) != llm.DefaultTimeoutForMode(llm.SummarizeModeUnread) {
		t.Fatal("app unread timeout must match llm unread default timeout")
	}
	if summarizeTimeoutForMode(summarizeModeAll) != llm.DefaultTimeoutForMode(llm.SummarizeModeAll) {
		t.Fatal("app all timeout must match llm all default timeout")
	}

	cases := []struct {
		name    string
		form    url.Values
		wantMin time.Duration
		wantMax time.Duration
	}{
		{
			name:    "unread mode uses 120s deadline",
			form:    url.Values{"url": {viewerThreadURL}, "mode": {"unread"}, "start": {"3"}},
			wantMin: 110 * time.Second,
			wantMax: 125 * time.Second,
		},
		{
			name:    "all mode uses 600s deadline",
			form:    url.Values{"url": {viewerThreadURL}, "mode": {"all"}},
			wantMin: 590 * time.Second,
			wantMax: 605 * time.Second,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var remaining time.Duration
			var hasDeadline bool
			sum := &stubSummarizer{
				fn: func(ctx context.Context, _ llm.SummarizeInput) (string, error) {
					if dl, ok := ctx.Deadline(); ok {
						hasDeadline = true
						remaining = time.Until(dl)
					}
					return "- ok", nil
				},
			}
			srv := newSummarizeTestServer(t, sum)
			rec := postSummarizeCSRF(t, srv.handler(), "user", "pass", tc.form, "same-origin")
			if rec.Code != http.StatusAccepted {
				t.Fatalf("start status = %d, want 202: %s", rec.Code, rec.Body.String())
			}
			var started struct {
				JobID string `json:"job_id"`
			}
			if err := json.NewDecoder(rec.Body).Decode(&started); err != nil {
				t.Fatalf("decode start: %v", err)
			}
			done := waitSummarizeDone(t, srv, "user", "pass", started.JobID)
			if done.Status != summarizeStatusDone {
				t.Fatalf("done = %+v", done)
			}
			if !hasDeadline {
				t.Fatal("summarizer ctx must have a deadline")
			}
			if remaining < tc.wantMin || remaining > tc.wantMax {
				t.Fatalf("deadline remaining = %s, want within [%s, %s]", remaining, tc.wantMin, tc.wantMax)
			}
		})
	}
}

func TestViewerSummarizePanelNoteScript(t *testing.T) {
	srv := newSummarizeTestServer(t, &stubSummarizer{})
	body := getThreadView(t, srv, "/thread?url="+viewerThreadURL)
	if !strings.Contains(body, `data.total_unread`) {
		t.Error("unread truncation note must remain in viewer summarize panel script")
	}
	if strings.Contains(body, `data.total_posts`) {
		t.Error("unreachable all-mode truncation note branch must be removed from viewer summarize panel script")
	}
}
