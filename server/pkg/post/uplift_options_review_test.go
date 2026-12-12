package post

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// uplift_options_review_test.go は、投稿ごとの UPLIFT オプトアウト（WishList 08）向けの2回目レビューのプローブを保持しとるんやで。最初の
// 実装のテストがカバーせんかったやつや。確認チェーンが
// 2ホップ深いやつやで。投稿フォームで下した選択は、
// 投稿が化ける全送信の選択でなあかんのや。最初のやつと各確認の再送信や。bbs.cgi が何回配信してもやで。

// twoHopBBS は最初の送信に確認ページで答えるんやで。最初の確認の再送信にはもう1つの
// 確認ページで答えて、2回目の再送信には成功で答えるんや。
type twoHopBBS struct {
	mu       sync.Mutex
	requests []capturedRequest
	confirms int
}

func (m *twoHopBBS) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	fields := decodePostedForm(raw)
	_, isConfirm := fieldValue(fields, "ticket")
	m.mu.Lock()
	m.requests = append(m.requests, capturedRequest{
		fields: fields,
		cookie: r.Header.Get("Cookie"),
	})
	hop := 0
	if isConfirm {
		m.confirms++
		hop = m.confirms
	}
	m.mu.Unlock()

	writeSJIS := func(page string) {
		encoded, err := EncodeSJIS(page)
		if err != nil {
			panic(err)
		}
		w.Header().Set("Content-Type", "text/html; charset=Shift_JIS")
		_, _ = w.Write(encoded)
	}
	switch {
	case !isConfirm:
		w.Header().Set("Set-Cookie", mockTicketCookie+"; Path=/; Expires=Wed, 01 Jan 2031 00:00:00 GMT")
		writeSJIS(confirmationPage(fields))
	case hop == 1:
		writeSJIS(confirmationPage(fields))
	default:
		writeSJIS(successPage())
	}
}

func (m *twoHopBBS) captured() []capturedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]capturedRequest{}, m.requests...)
}

func TestReviewNoUpliftSurvivesTwoConfirmationHops(t *testing.T) {
	run := func(t *testing.T, opts PostOptions, wantSID bool) {
		t.Helper()
		mock := &twoHopBBS{}
		server := httptest.NewServer(http.HandlerFunc(mock.handler))
		t.Cleanup(server.Close)
		service, err := NewService(filepath.Join(t.TempDir(), "cookies.json"))
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		service.SetUplift(NewUplift(UpliftConfig{SID: "static-sid-1"}))
		threadURL := server.URL + "/test/read.cgi/board/" + mockThreadKey + "/"

		result, err := service.PostWithOptions(context.Background(), threadURL, "", "", "confirm-me", opts)
		if err != nil {
			t.Fatalf("PostWithOptions: %v", err)
		}
		for hop := 1; hop <= 2; hop++ {
			if result.Kind != KindConfirmation {
				t.Fatalf("hop %d: kind = %v, want confirmation (%q)", hop, result.Kind, result.Message)
			}
			result, err = service.Confirm(context.Background(), result.Confirmation.Token)
			if err != nil {
				t.Fatalf("Confirm hop %d: %v", hop, err)
			}
		}
		if result.Kind != KindSuccess {
			t.Fatalf("final kind = %v, want success (%q)", result.Kind, result.Message)
		}
		requests := mock.captured()
		if len(requests) != 3 {
			t.Fatalf("bbs requests = %d, want 3 (submit + two confirmations)", len(requests))
		}
		for i, req := range requests {
			hasSID := strings.Contains(req.cookie, "sid=static-sid-1")
			if hasSID != wantSID {
				t.Errorf("request %d cookie = %q, sid present = %v, want %v", i, req.cookie, hasSID, wantSID)
			}
		}
	}

	t.Run("opted out", func(t *testing.T) {
		run(t, PostOptions{NoUplift: true}, false)
	})
	t.Run("opted in", func(t *testing.T) {
		run(t, PostOptions{}, true)
	})
}
