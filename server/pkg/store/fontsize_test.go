package store

import (
	"context"
	"testing"
)

// WishList 02: フォントサイズ設定や。デフォルトは 100 や (WebUI が
// 設計されたサイズやねん); 保存された値は 50–100 へクランプされて、
// 解析できん値はページを壊す代わりにデフォルトへフォールバックするんやで。
func TestFontSizePercentSetting(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	got, err := st.FontSizePercent(ctx, "user")
	if err != nil {
		t.Fatalf("FontSizePercent (unset): %v", err)
	}
	if got != 100 {
		t.Fatalf("FontSizePercent (unset) = %d, want 100", got)
	}

	if err := st.SetFontSizePercent(ctx, "user", 70); err != nil {
		t.Fatalf("SetFontSizePercent: %v", err)
	}
	got, err = st.FontSizePercent(ctx, "user")
	if err != nil || got != 70 {
		t.Fatalf("FontSizePercent = %d, %v; want 70", got, err)
	}

	// 範囲外の書き込みはサポート範囲へクランプされるんや。
	if err := st.SetFontSizePercent(ctx, "user", 20); err != nil {
		t.Fatalf("SetFontSizePercent (low): %v", err)
	}
	if got, _ := st.FontSizePercent(ctx, "user"); got != FontSizeMinPercent {
		t.Fatalf("FontSizePercent after low write = %d, want %d", got, FontSizeMinPercent)
	}
	if err := st.SetFontSizePercent(ctx, "user", 400); err != nil {
		t.Fatalf("SetFontSizePercent (high): %v", err)
	}
	if got, _ := st.FontSizePercent(ctx, "user"); got != FontSizeMaxPercent {
		t.Fatalf("FontSizePercent after high write = %d, want %d", got, FontSizeMaxPercent)
	}

	// 壊れた保存値はデフォルトとして読み戻されるんや。
	if err := st.SetSetting(ctx, "user", SettingFontSizePercent, "banana"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	if got, _ := st.FontSizePercent(ctx, "user"); got != FontSizeDefaultPercent {
		t.Fatalf("FontSizePercent with corrupt value = %d, want %d", got, FontSizeDefaultPercent)
	}
}

// WishList 04 (ストア側半分や): BBS メニュー URL 設定は往復して
// "" へ戻って消えるんや (消費側のデフォルトやで)。
func TestBBSMenuURLSetting(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	got, err := st.BBSMenuURL(ctx, "user")
	if err != nil || got != "" {
		t.Fatalf("BBSMenuURL (unset) = %q, %v; want empty", got, err)
	}
	if err := st.SetBBSMenuURL(ctx, "user", "  https://example.com/bbsmenu.html  "); err != nil {
		t.Fatalf("SetBBSMenuURL: %v", err)
	}
	got, err = st.BBSMenuURL(ctx, "user")
	if err != nil || got != "https://example.com/bbsmenu.html" {
		t.Fatalf("BBSMenuURL = %q, %v; want the trimmed URL", got, err)
	}
	if err := st.SetBBSMenuURL(ctx, "user", ""); err != nil {
		t.Fatalf("SetBBSMenuURL (clear): %v", err)
	}
	if got, _ := st.BBSMenuURL(ctx, "user"); got != "" {
		t.Fatalf("BBSMenuURL after clear = %q, want empty", got)
	}
}
