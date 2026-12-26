package store

import (
	"context"
	"testing"
)

func TestNGIDCountThresholdSetting(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	// 未設定は 0（無効）や。
	got, err := st.NGIDCountThreshold(ctx, "alice")
	if err != nil {
		t.Fatalf("NGIDCountThreshold (unset): %v", err)
	}
	if got != 0 {
		t.Fatalf("NGIDCountThreshold (unset) = %d, want 0", got)
	}

	// 0, 1, 2, 10 の往復。1 は保存上そのまま保持されるで（無効扱いは消費側の責務）。
	for _, want := range []int{0, 1, 2, 10} {
		if err := st.SetNGIDCountThreshold(ctx, "alice", want); err != nil {
			t.Fatalf("SetNGIDCountThreshold(%d): %v", want, err)
		}
		got, err := st.NGIDCountThreshold(ctx, "alice")
		if err != nil || got != want {
			t.Fatalf("NGIDCountThreshold after set %d = %d, %v; want %d", want, got, err, want)
		}
	}

	// ユーザー分離: bob は既定 0 のままや。
	if got, err := st.NGIDCountThreshold(ctx, "bob"); err != nil || got != 0 {
		t.Fatalf("bob NGIDCountThreshold = %d, %v; want 0", got, err)
	}

	// 負数は保存時に 0 へ正規化されるで。
	for _, neg := range []int{-1, -99} {
		if err := st.SetNGIDCountThreshold(ctx, "alice", neg); err != nil {
			t.Fatalf("SetNGIDCountThreshold(%d): %v", neg, err)
		}
		if got, err := st.NGIDCountThreshold(ctx, "alice"); err != nil || got != 0 {
			t.Fatalf("NGIDCountThreshold after set %d = %d, %v; want 0", neg, got, err)
		}
		if raw, found, err := st.GetSetting(ctx, "alice", SettingNGIDCountThreshold); err != nil || !found || raw != "0" {
			t.Fatalf("raw stored value after set %d = %q (found=%v err=%v), want \"0\"", neg, raw, found, err)
		}
	}

	// 不正な保存値は 0 として読み戻されるで。
	for _, bad := range []string{"abc", "", "-5"} {
		if err := st.SetSetting(ctx, "alice", SettingNGIDCountThreshold, bad); err != nil {
			t.Fatalf("SetSetting(%q): %v", bad, err)
		}
		if got, err := st.NGIDCountThreshold(ctx, "alice"); err != nil || got != 0 {
			t.Fatalf("NGIDCountThreshold with corrupt %q = %d, %v; want 0", bad, got, err)
		}
	}
}
