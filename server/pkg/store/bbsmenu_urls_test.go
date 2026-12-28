package store

import (
	"context"
	"testing"
)

// WishList 10: bbsmenu URL リスト。リストキーは WishList 04 の
// 単一 URL キーに取って代わり、単一 URL キーは移行元として残る:
// 単一 URL しか持たないストアはそれをリストの内容として報告するため、
// 既存のカスタムメニューはスロット 1 になり失われない。
func TestBBSMenuURLsMigrationFromSingle(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	got, err := st.BBSMenuURLs(ctx, "user")
	if err != nil || got != "" {
		t.Fatalf("BBSMenuURLs (unset) = %q, %v; want empty", got, err)
	}

	// WishList-10 より前のストア: 単一 URL しかない。
	if err := st.SetBBSMenuURL(ctx, "user", "https://example.com/custom-menu.html"); err != nil {
		t.Fatalf("SetBBSMenuURL: %v", err)
	}
	got, err = st.BBSMenuURLs(ctx, "user")
	if err != nil || got != "https://example.com/custom-menu.html" {
		t.Fatalf("BBSMenuURLs (legacy only) = %q, %v; want the legacy URL as the list", got, err)
	}

	// リストを保存したらそちらが引き継ぐ。レガシー値はもう
	// 透けて見えない。
	if err := st.SetBBSMenuURLs(ctx, "user", "https://a.example/menu.html\nhttps://b.example/menu.html"); err != nil {
		t.Fatalf("SetBBSMenuURLs: %v", err)
	}
	got, err = st.BBSMenuURLs(ctx, "user")
	if err != nil || got != "https://a.example/menu.html\nhttps://b.example/menu.html" {
		t.Fatalf("BBSMenuURLs = %q, %v; want the saved list", got, err)
	}

	// リストを消してもレガシー URL は復活しない: リストキーは
	// 存在するため (空で保存されている)、それが優先されて
	// 実効構成は "no menus" (デフォルト) になる。
	if err := st.SetBBSMenuURLs(ctx, "user", ""); err != nil {
		t.Fatalf("SetBBSMenuURLs (clear): %v", err)
	}
	if got, _ := st.BBSMenuURLs(ctx, "user"); got != "" {
		t.Fatalf("BBSMenuURLs after clear = %q, want empty (no legacy resurrection)", got)
	}
}

// WishList 10: リストは入力されたまま往復する — スロット順と
// 空スロット (空行) は保持される。スロット位置はメニューが
// 参照される順序そのものだからである。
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
