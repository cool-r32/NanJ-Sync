package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewClientEmptyBaseURLReturnsNil(t *testing.T) {
	c, err := NewClient(Config{BaseURL: "   "})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if c != nil {
		t.Fatal("expected nil client for empty base URL")
	}
}

func TestNewClientRejectsInvalidBaseURL(t *testing.T) {
	for _, raw := range []string{
		"ftp://localhost:8080/v1",
		"http://user:pass@localhost:8080/v1",
		"http:///v1",
		"http://localhost:8080/v1?foo=bar",
		"http://localhost:8080/v1#frag",
	} {
		if _, err := NewClient(Config{BaseURL: raw}); err == nil {
			t.Errorf("NewClient(%q): want error, got nil", raw)
		}
	}
}

func TestClientSummarizeWithAndWithoutAPIKey(t *testing.T) {
	var gotPath string
	var gotAuth string
	var gotModel string
	var gotContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotModel = req.Model
		if len(req.Messages) >= 2 {
			gotContent = req.Messages[1].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":" - 要点1\n - 要点2 "}}]}`))
	}))
	defer srv.Close()

	// 末尾スラッシュなし + API キーあり
	c1, err := NewClient(Config{BaseURL: srv.URL + "/v1", APIKey: "secret-test-key", Model: "local-model"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	summary, err := c1.Summarize(context.Background(), SummarizeInput{
		ThreadTitle: "テストスレ",
		Posts: []PostInput{
			{Number: 10, Name: "名無しさん", Body: "本文テスト"},
		},
	})
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if summary != "- 要点1\n - 要点2" {
		t.Errorf("summary = %q", summary)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", gotPath)
	}
	if gotAuth != "Bearer secret-test-key" {
		t.Errorf("auth = %q, want Bearer secret-test-key", gotAuth)
	}
	if gotModel != "local-model" {
		t.Errorf("model = %q, want local-model", gotModel)
	}
	if !strings.Contains(gotContent, "テストスレ") || !strings.Contains(gotContent, ">>10 名無しさん") || !strings.Contains(gotContent, "本文テスト") {
		t.Errorf("unexpected prompt content: %q", gotContent)
	}

	// 末尾スラッシュあり + API キーなし（Authorization ヘッダなし）+ 全体モード
	var gotSystem string
	origHandler := srv.Config.Handler
	_ = origHandler
	allSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if len(req.Messages) >= 2 {
			gotSystem = req.Messages[0].Content
			gotContent = req.Messages[1].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"- 全体要約"}}]}`))
	}))
	defer allSrv.Close()

	c2, err := NewClient(Config{BaseURL: allSrv.URL + "/v1/", Model: "local-model"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := c2.Summarize(context.Background(), SummarizeInput{
		ThreadTitle: "テストスレ",
		Mode:        SummarizeModeAll,
		Posts:       []PostInput{{Number: 1, Body: "abc"}},
	}); err != nil {
		t.Fatalf("Summarize without key: %v", err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path with trailing slash = %q, want /v1/chat/completions", gotPath)
	}
	if gotAuth != "" {
		t.Errorf("auth without key = %q, want empty", gotAuth)
	}
	if strings.Contains(gotSystem, "未読") {
		t.Errorf("all mode system prompt must not mention 未読: %q", gotSystem)
	}
	if !strings.Contains(gotSystem, "スレッド全体") {
		t.Errorf("all mode system prompt should mention スレッド全体: %q", gotSystem)
	}
	if strings.Contains(gotContent, "未読") || !strings.Contains(gotContent, "レス一覧:") {
		t.Errorf("all mode user prompt unexpected: %q", gotContent)
	}
	if !strings.Contains(SystemPrompt(SummarizeModeUnread), "未読") || !strings.Contains(SystemPrompt(""), "未読") {
		t.Errorf("unread/default system prompt should mention 未読")
	}
	if !strings.Contains(BuildUserPrompt(SummarizeInput{ThreadTitle: "t", Posts: []PostInput{{Number: 1, Body: "b"}}}), "未読レス一覧:") {
		t.Errorf("default user prompt should keep 未読レス一覧:")
	}
}

func TestClientBlocksCrossHostRedirect(t *testing.T) {
	hitOther := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitOther = true
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"bad"}}]}`))
	}))
	defer other.Close()

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/chat/completions", http.StatusTemporaryRedirect)
	}))
	defer primary.Close()

	c, err := NewClient(Config{BaseURL: primary.URL, Model: "m"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = c.Summarize(context.Background(), SummarizeInput{
		ThreadTitle: "t",
		Posts:       []PostInput{{Number: 1, Body: "b"}},
	})
	if !errors.Is(err, ErrBlockedDestination) {
		t.Fatalf("err = %v, want ErrBlockedDestination", err)
	}
	if hitOther {
		t.Fatal("client must not follow redirect to another host/port")
	}
}

func TestClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"late"}}]}`))
	}))
	defer srv.Close()

	c, err := NewClient(Config{BaseURL: srv.URL, Model: "m", Timeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = c.Summarize(context.Background(), SummarizeInput{
		ThreadTitle: "t",
		Posts:       []PostInput{{Number: 1, Body: "b"}},
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
}

type captureDeadlineRoundTripper struct {
	base        http.RoundTripper
	hasDeadline bool
	remaining   time.Duration
}

func (rt *captureDeadlineRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if dl, ok := req.Context().Deadline(); ok {
		rt.hasDeadline = true
		rt.remaining = time.Until(dl)
	}
	return rt.base.RoundTrip(req)
}

func TestClientTimeoutByMode(t *testing.T) {
	if DefaultTimeout != 120*time.Second {
		t.Fatalf("DefaultTimeout = %s, want 120s", DefaultTimeout)
	}
	if DefaultAllTimeout != 600*time.Second {
		t.Fatalf("DefaultAllTimeout = %s, want 600s", DefaultAllTimeout)
	}
	if got := DefaultTimeoutForMode(""); got != 120*time.Second {
		t.Fatalf("DefaultTimeoutForMode(empty) = %s, want 120s", got)
	}
	if got := DefaultTimeoutForMode(SummarizeModeUnread); got != 120*time.Second {
		t.Fatalf("DefaultTimeoutForMode(unread) = %s, want 120s", got)
	}
	if got := DefaultTimeoutForMode(SummarizeModeAll); got != 600*time.Second {
		t.Fatalf("DefaultTimeoutForMode(all) = %s, want 600s", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"- ok"}}]}`))
	}))
	defer srv.Close()

	c, err := NewClient(Config{BaseURL: srv.URL, Model: "m"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if got := c.TimeoutForMode(SummarizeModeUnread); got != 120*time.Second {
		t.Fatalf("c.TimeoutForMode(unread) = %s, want 120s", got)
	}
	if got := c.TimeoutForMode(SummarizeModeAll); got != 600*time.Second {
		t.Fatalf("c.TimeoutForMode(all) = %s, want 600s", got)
	}

	neg, err := NewClient(Config{BaseURL: srv.URL, Model: "m", Timeout: -1 * time.Second})
	if err != nil {
		t.Fatalf("NewClient(negative): %v", err)
	}
	if got := neg.TimeoutForMode(SummarizeModeUnread); got != 120*time.Second {
		t.Fatalf("neg.TimeoutForMode(unread) = %s, want 120s", got)
	}
	if got := neg.TimeoutForMode(SummarizeModeAll); got != 600*time.Second {
		t.Fatalf("neg.TimeoutForMode(all) = %s, want 600s", got)
	}

	override, err := NewClient(Config{BaseURL: srv.URL, Model: "m", Timeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewClient(override): %v", err)
	}
	if got := override.TimeoutForMode(SummarizeModeUnread); got != 50*time.Millisecond {
		t.Fatalf("override.TimeoutForMode(unread) = %s, want 50ms", got)
	}
	if got := override.TimeoutForMode(SummarizeModeAll); got != 50*time.Millisecond {
		t.Fatalf("override.TimeoutForMode(all) = %s, want 50ms", got)
	}

	baseRT := c.http.Transport
	cases := []struct {
		name         string
		outerTimeout time.Duration
		mode         SummarizeMode
		wantMin      time.Duration
		wantMax      time.Duration
	}{
		{
			name:    "default empty mode uses 120s",
			mode:    "",
			wantMin: 110 * time.Second,
			wantMax: 125 * time.Second,
		},
		{
			name:         "unread mode uses 120s",
			outerTimeout: 120 * time.Second,
			mode:         SummarizeModeUnread,
			wantMin:      110 * time.Second,
			wantMax:      125 * time.Second,
		},
		{
			name:         "all mode uses 600s and is not capped at 120s",
			outerTimeout: 600 * time.Second,
			mode:         SummarizeModeAll,
			wantMin:      590 * time.Second,
			wantMax:      605 * time.Second,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capRT := &captureDeadlineRoundTripper{base: baseRT}
			c.http.Transport = capRT
			defer func() { c.http.Transport = baseRT }()

			ctx := context.Background()
			if tc.outerTimeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.outerTimeout)
				defer cancel()
			}
			if _, err := c.Summarize(ctx, SummarizeInput{
				ThreadTitle: "t",
				Mode:        tc.mode,
				Posts:       []PostInput{{Number: 1, Body: "b"}},
			}); err != nil {
				t.Fatalf("Summarize: %v", err)
			}
			if !capRT.hasDeadline {
				t.Fatal("request context must have a deadline")
			}
			if capRT.remaining < tc.wantMin || capRT.remaining > tc.wantMax {
				t.Fatalf("request deadline remaining = %s, want within [%s, %s]", capRT.remaining, tc.wantMin, tc.wantMax)
			}
		})
	}
}

func TestClientErrorResponsesDoNotLeakAPIKey(t *testing.T) {
	const secret = "super-secret-token-xyz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid key: "+secret, http.StatusUnauthorized)
	}))
	defer srv.Close()

	c, err := NewClient(Config{BaseURL: srv.URL, APIKey: secret, Model: "m"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = c.Summarize(context.Background(), SummarizeInput{
		ThreadTitle: "t",
		Posts:       []PostInput{{Number: 1, Body: "b"}},
	})
	if err == nil {
		t.Fatal("expected error for HTTP 401")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked API key: %v", err)
	}

	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer emptySrv.Close()
	c2, err := NewClient(Config{BaseURL: emptySrv.URL, Model: "m"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := c2.Summarize(context.Background(), SummarizeInput{
		ThreadTitle: "t",
		Posts:       []PostInput{{Number: 1, Body: "b"}},
	}); err == nil {
		t.Fatal("expected error for empty choices")
	}
}
