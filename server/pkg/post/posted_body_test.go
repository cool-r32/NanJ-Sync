package post

import (
	"context"
	"testing"
)

// 書き込み履歴 (WishList 18) の抜粋用: 成功した投稿の結果に
// 送った本文そのものが含まれることの確認である。直接成功と確認経由の
// 両方で、抜粋の元が取れる。
func TestPostedBodyOnImmediateSuccess(t *testing.T) {
	service, _, threadURL := newMockService(t)

	result, err := service.Post(context.Background(), threadURL, "名無し", "sage", "テスト書き込みです")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindSuccess {
		t.Fatalf("kind = %v, want success", result.Kind)
	}
	if result.PostedBody != "テスト書き込みです" {
		t.Errorf("PostedBody = %q, want the posted message", result.PostedBody)
	}
}

func TestPostedBodyOnConfirmedPost(t *testing.T) {
	service, _, threadURL := newMockService(t)

	result, err := service.Post(context.Background(), threadURL, "", "", "confirm 書きこみました！")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.Kind != KindConfirmation || result.Confirmation == nil {
		t.Fatalf("kind = %v, want confirmation", result.Kind)
	}
	confirmed, err := service.Confirm(context.Background(), result.Confirmation.Token)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if confirmed.Kind != KindSuccess {
		t.Fatalf("confirm kind = %v, want success", confirmed.Kind)
	}
	if confirmed.PostedBody != "confirm 書きこみました！" {
		t.Errorf("PostedBody = %q, want the posted message", confirmed.PostedBody)
	}
}

func TestPostedBodyHelper(t *testing.T) {
	if got := postedBody([]formField{{Name: "MESSAGE", Value: "本文"}}); got != "本文" {
		t.Errorf("postedBody = %q, want 本文", got)
	}
	if got := postedBody([]formField{{Name: "FROM", Value: "名無し"}}); got != "" {
		t.Errorf("postedBody without MESSAGE = %q, want empty", got)
	}
}
