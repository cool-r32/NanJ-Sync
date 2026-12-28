package store

import (
	"context"
	"testing"
)

// WishList 20: テーマ設定。デフォルトは light (今の見た目)。
// 保存された値は light/dark/auto/hai のいずれかへ正規化され、
// 不明な値はページを壊す代わりに light へフォールバックする。
func TestThemeSetting(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	got, err := st.Theme(ctx, "user")
	if err != nil {
		t.Fatalf("Theme (unset): %v", err)
	}
	if got != ThemeLight {
		t.Fatalf("Theme (unset) = %q, want %q", got, ThemeLight)
	}

	if err := st.SetTheme(ctx, "user", ThemeDark); err != nil {
		t.Fatalf("SetTheme: %v", err)
	}
	got, err = st.Theme(ctx, "user")
	if err != nil || got != ThemeDark {
		t.Fatalf("Theme = %q, %v; want %q", got, err, ThemeDark)
	}

	if err := st.SetTheme(ctx, "user", ThemeAuto); err != nil {
		t.Fatalf("SetTheme (auto): %v", err)
	}
	if got, _ := st.Theme(ctx, "user"); got != ThemeAuto {
		t.Fatalf("Theme after auto write = %q, want %q", got, ThemeAuto)
	}

	// 灰 (hai) も 4 つ目の値として通る。
	if err := st.SetTheme(ctx, "user", ThemeHai); err != nil {
		t.Fatalf("SetTheme (hai): %v", err)
	}
	if got, _ := st.Theme(ctx, "user"); got != ThemeHai {
		t.Fatalf("Theme after hai write = %q, want %q", got, ThemeHai)
	}
	if got := NormalizeTheme("hai"); got != ThemeHai {
		t.Fatalf("NormalizeTheme(\"hai\") = %q, want %q", got, ThemeHai)
	}
	if got := NormalizeTheme(" hai "); got != ThemeHai {
		t.Fatalf("NormalizeTheme(\" hai \") = %q, want %q", got, ThemeHai)
	}

	// 不明な値は light へ正規化されて保存される。
	if err := st.SetTheme(ctx, "user", "banana"); err != nil {
		t.Fatalf("SetTheme (unknown): %v", err)
	}
	if got, _ := st.Theme(ctx, "user"); got != ThemeLight {
		t.Fatalf("Theme after unknown write = %q, want %q", got, ThemeLight)
	}

	// 壊れた保存値はデフォルトとして読み戻される。
	if err := st.SetSetting(ctx, "user", SettingTheme, "banana"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	if got, _ := st.Theme(ctx, "user"); got != ThemeLight {
		t.Fatalf("Theme with corrupt value = %q, want %q", got, ThemeLight)
	}
}
