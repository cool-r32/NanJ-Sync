package store

import (
	"context"
	"testing"
)

// WishList 20: テーマ設定や。デフォルトは light や (今の見た目やねん);
// 保存された値は light/dark/auto/hai のいずれかへ正規化されて、
// 知らん値はページを壊す代わりに light へフォールバックするんやで。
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

	// 灰 (hai) も 4 つ目の値として通るんや。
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

	// 知らん値は light へ正規化されて保存されるんや。
	if err := st.SetTheme(ctx, "user", "banana"); err != nil {
		t.Fatalf("SetTheme (unknown): %v", err)
	}
	if got, _ := st.Theme(ctx, "user"); got != ThemeLight {
		t.Fatalf("Theme after unknown write = %q, want %q", got, ThemeLight)
	}

	// 壊れた保存値はデフォルトとして読み戻されるんや。
	if err := st.SetSetting(ctx, "user", SettingTheme, "banana"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	if got, _ := st.Theme(ctx, "user"); got != ThemeLight {
		t.Fatalf("Theme with corrupt value = %q, want %q", got, ThemeLight)
	}
}
