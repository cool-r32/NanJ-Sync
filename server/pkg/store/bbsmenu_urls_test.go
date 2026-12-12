package store

import (
	"context"
	"testing"
)

// WishList 10: bbsmenu URL リストや。リストキーは WishList 04 の
// 単一 URL キーに取って代わるんや、そっちは移行元として生き残るんやで:
// 単一 URL しか抱えてへんストアはそいつをリストの内容として報告するから、
// 既存のカスタムメニューはスロット 1 になって決して失われへんのや。
func TestBBSMenuURLsMigrationFromSingle(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	got, err := st.BBSMenuURLs(ctx, "user")
	if err != nil || got != "" {
		t.Fatalf("BBSMenuURLs (unset) = %q, %v; want empty", got, err)
	}

	// WishList-10 より前のストアや: 単一 URL しかあらへんのや。
	if err := st.SetBBSMenuURL(ctx, "user", "https://example.com/custom-menu.html"); err != nil {
		t.Fatalf("SetBBSMenuURL: %v", err)
	}
	got, err = st.BBSMenuURLs(ctx, "user")
	if err != nil || got != "https://example.com/custom-menu.html" {
		t.Fatalf("BBSMenuURLs (legacy only) = %q, %v; want the legacy URL as the list", got, err)
	}

	// リストを保存したらそっちが引き継ぐんや; レガシー値はもう
	// 透けて見えへんのやで。
	if err := st.SetBBSMenuURLs(ctx, "user", "https://a.example/menu.html\nhttps://b.example/menu.html"); err != nil {
		t.Fatalf("SetBBSMenuURLs: %v", err)
	}
	got, err = st.BBSMenuURLs(ctx, "user")
	if err != nil || got != "https://a.example/menu.html\nhttps://b.example/menu.html" {
		t.Fatalf("BBSMenuURLs = %q, %v; want the saved list", got, err)
	}

	// リストを消してもレガシー URL は復活せえへんのや: リストキーは
	// 存在するから (空で保存されとるんや)、そいつが完全に勝って
	// 実効構成は "no menus" (デフォルトや) になるんやで。
	if err := st.SetBBSMenuURLs(ctx, "user", ""); err != nil {
		t.Fatalf("SetBBSMenuURLs (clear): %v", err)
	}
	if got, _ := st.BBSMenuURLs(ctx, "user"); got != "" {
		t.Fatalf("BBSMenuURLs after clear = %q, want empty (no legacy resurrection)", got)
	}
}

// WishList 10: リストは入力されたまま往復するんや — スロット順と
// 空スロット (空行や) は保持されるんやで、スロット位置はメニューが
// 参照される順序そのものやからな。
func TestBBSMenuURLsRoundTrip(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	want := "https://a.example/menu.html\n\nhttps://c.example/menu.html"
	if err := st.SetBBSMenuURLs(ctx, "user", want); err != nil {
		t.Fatalf("SetBBSMenuURLs: %v", err)
	}
	got, err := st.BBSMenuURLs(ctx, "user")
	if err != nil || got != want {
		t.Fatalf("BBSMenuURLs = %q, %v; want %q", got, err, want)
	}
}
