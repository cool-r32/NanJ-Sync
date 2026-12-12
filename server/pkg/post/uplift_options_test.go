package post

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// uplift_options_test.go は投稿ごとの UPLIFT オプトアウトを試すんやで
// （WishList 08）。NoUplift をセットした PostWithOptions や。モックは
// uplift_test.go と post_test.go の UPLIFT ログインと bbs.cgi のダブルやで。ここにある何も実サービスには届かへんのや。

// オプトアウトした投稿は、セッションが利用できてもそれなしで出ていくんやで。プロバイダに相談すらせんのや（ログイン
// 試行はあらへんのや）。プロバイダのキャッシュ済みセッションは無傷で残すんや。前後の投稿は通常どおりセッションを提示するんやで。2回目のログインはあらへんのや。
func TestPostWithOptionsNoUpliftSkipsSessionAndKeepsCache(t *testing.T) {
	login := &mockUpliftLogin{}
	loginServer := login.start(t)

	bbs := &mockUpliftBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	clock := &fakeClock{t: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	})
	uplift.now = clock.now
	service.SetUplift(uplift)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	post := func(opts PostOptions) {
		t.Helper()
		result, err := service.PostWithOptions(context.Background(), threadURL, "", "sage", "テスト", opts)
		if err != nil {
			t.Fatalf("PostWithOptions(%+v): %v", opts, err)
		}
		if result.Kind != KindSuccess {
			t.Fatalf("PostWithOptions(%+v) kind = %v, want success (%q)", opts, result.Kind, result.Message)
		}
	}

	post(PostOptions{})
	post(PostOptions{NoUplift: true})
	post(PostOptions{})

	requests := bbs.captured()
	if len(requests) != 3 {
		t.Fatalf("bbs requests = %d, want 3", len(requests))
	}
	if !strings.Contains(requests[0].cookie, "sid=mock-sid-1") {
		t.Errorf("first post cookie = %q, want sid=mock-sid-1", requests[0].cookie)
	}
	if strings.Contains(requests[1].cookie, "sid=") {
		t.Errorf("opted-out post cookie = %q, want no sid at all", requests[1].cookie)
	}
	if !strings.Contains(requests[2].cookie, "sid=mock-sid-1") {
		t.Errorf("third post cookie = %q, want the cached sid=mock-sid-1 again", requests[2].cookie)
	}
	if got := login.attemptCount(); got != 1 {
		t.Errorf("login attempts = %d, want 1 (the opt-out neither logs in nor costs the cache)", got)
	}
}

// オプトアウトした投稿への「UPLIFTへのログインが必要です」拒否は、キャッシュ済みセッションを無効化したらあかんのやで。その投稿は
// 何も提示しとらんから、その拒否はプロバイダが保持するセッションについて何も言わへんのや。次のオプトインした投稿は、またログインせんとキャッシュ済み SID を再利用するんやで。
func TestPostWithOptionsNoUpliftRefusalKeepsCachedSession(t *testing.T) {
	login := &mockUpliftLogin{}
	loginServer := login.start(t)

	bbs := &mockUpliftBBS{}
	bbsServer := httptest.NewServer(http.HandlerFunc(bbs.handler))
	t.Cleanup(bbsServer.Close)

	service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	clock := &fakeClock{t: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
	uplift := NewUplift(UpliftConfig{
		Email:    mockUpliftEmail,
		Password: mockUpliftPassword,
		LoginURL: loginServer.URL,
	})
	uplift.now = clock.now
	service.SetUplift(uplift)
	threadURL := bbsServer.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

	// 普通の投稿でキャッシュ済みセッションを確立するんやで。
	result, err := service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}

	// オプトアウトした投稿はセッションが無いことで拒否されるんやで。
	result, err = service.PostWithOptions(context.Background(), threadURL, "", "", "need-uplift", PostOptions{NoUplift: true})
	if err != nil {
		t.Fatalf("PostWithOptions: %v", err)
	}
	if result.Kind != KindError {
		t.Fatalf("kind = %v, want the login-required refusal as an error", result.Kind)
	}

	// 次の普通の投稿はまだ最初の SID を提示するんやで。
	// 拒否は再ログインもキャッシュも失わせへんかったんや。
	result, err = service.Post(context.Background(), threadURL, "", "", "テスト")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}
	if got := login.attemptCount(); got != 1 {
		t.Errorf("login attempts = %d, want 1 (the cached session survived the opt-out refusal)", got)
	}
	requests := bbs.captured()
	if len(requests) != 3 {
		t.Fatalf("bbs requests = %d, want 3", len(requests))
	}
	if strings.Contains(requests[1].cookie, "sid=") {
		t.Errorf("opted-out request cookie = %q, want no sid", requests[1].cookie)
	}
	if !strings.Contains(requests[2].cookie, "sid=mock-sid-1") {
		t.Errorf("third request cookie = %q, want sid=mock-sid-1", requests[2].cookie)
	}
}

// 投稿ごとの選択は確認中継を通して運ばれるんやで。オプトアウトした投稿は確認もセッションなしで再送信するんや。オプトアウトせんかった投稿は両方の送信でそれを運ぶんやで。静的 SID がログインエンドポイントをこのテストの外に保つんや。
func TestPostWithOptionsNoUpliftSurvivesConfirmation(t *testing.T) {
	newService := func(t *testing.T) (*Service, *mockBBS, string) {
		t.Helper()
		service, mock, threadURL := newMockService(t)
		service.SetUplift(NewUplift(UpliftConfig{SID: "static-sid-1"}))
		if !service.UpliftEnabled() {
			t.Fatal("a static SID provider should report UpliftEnabled")
		}
		return service, mock, threadURL
	}

	t.Run("opted out", func(t *testing.T) {
		service, mock, threadURL := newService(t)
		result, err := service.PostWithOptions(context.Background(), threadURL, "", "", "confirm-me", PostOptions{NoUplift: true})
		if err != nil {
			t.Fatalf("PostWithOptions: %v", err)
		}
		if result.Kind != KindConfirmation {
			t.Fatalf("kind = %v, want confirmation", result.Kind)
		}
		confirmed, err := service.Confirm(context.Background(), result.Confirmation.Token)
		if err != nil {
			t.Fatalf("Confirm: %v", err)
		}
		if confirmed.Kind != KindSuccess {
			t.Fatalf("confirm kind = %v, want success (%q)", confirmed.Kind, confirmed.Message)
		}
		requests := mock.captured()
		if len(requests) != 2 {
			t.Fatalf("bbs requests = %d, want 2", len(requests))
		}
		for i, req := range requests {
			if strings.Contains(req.cookie, "sid=") {
				t.Errorf("request %d cookie = %q, want no sid (the post opted out)", i, req.cookie)
			}
		}
	})

	t.Run("opted in", func(t *testing.T) {
		service, mock, threadURL := newService(t)
		result, err := service.Post(context.Background(), threadURL, "", "", "confirm-me")
		if err != nil {
			t.Fatalf("Post: %v", err)
		}
		if result.Kind != KindConfirmation {
			t.Fatalf("kind = %v, want confirmation", result.Kind)
		}
		confirmed, err := service.Confirm(context.Background(), result.Confirmation.Token)
		if err != nil {
			t.Fatalf("Confirm: %v", err)
		}
		if confirmed.Kind != KindSuccess {
			t.Fatalf("confirm kind = %v, want success (%q)", confirmed.Kind, confirmed.Message)
		}
		requests := mock.captured()
		if len(requests) != 2 {
			t.Fatalf("bbs requests = %d, want 2", len(requests))
		}
		for i, req := range requests {
			if !strings.Contains(req.cookie, "sid=static-sid-1") {
				t.Errorf("request %d cookie = %q, want sid=static-sid-1", i, req.cookie)
			}
		}
	})
}

// UpliftEnabled は、投稿フォームがそもそもチェックボックス「UPLIFT で書き込むで」を出すかどうかのシグナルやで。プロバイダが無い場合か、不完全な設定から構築されたプロバイダの場合は、チェックボックスはあらへんのやで。
func TestUpliftEnabled(t *testing.T) {
	service, err := NewService("")
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if service.UpliftEnabled() {
		t.Error("no provider attached: UpliftEnabled = true, want false")
	}
	if provider := NewUplift(UpliftConfig{Email: mockUpliftEmail}); provider != nil {
		t.Fatalf("incomplete config built a provider: %+v", provider)
	}
	service.SetUplift(NewUplift(UpliftConfig{Email: mockUpliftEmail, Password: mockUpliftPassword}))
	if !service.UpliftEnabled() {
		t.Error("credentials configured: UpliftEnabled = false, want true")
	}
}
