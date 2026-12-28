package store

import (
	"context"
	"testing"
)

// スレを開いたときの新着チェック設定。既定は OFF で、ユーザー別に
// 保存される。
func TestCheckFreshOnOpen(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	enabled, err := st.CheckFreshOnOpen(ctx, "alice")
	if err != nil || enabled {
		t.Fatalf("CheckFreshOnOpen (unset) = %v, %v; want false", enabled, err)
	}

	if err := st.SetCheckFreshOnOpen(ctx, "alice", true); err != nil {
		t.Fatalf("SetCheckFreshOnOpen: %v", err)
	}
	enabled, _ = st.CheckFreshOnOpen(ctx, "alice")
	if !enabled {
		t.Fatal("after ON: enabled = false, want true")
	}

	// bob には影響しない (ユーザー別設定)。
	enabled, _ = st.CheckFreshOnOpen(ctx, "bob")
	if enabled {
		t.Fatal("bob CheckFreshOnOpen = true, want default false")
	}

	// OFF に戻せる。
	if err := st.SetCheckFreshOnOpen(ctx, "alice", false); err != nil {
		t.Fatalf("SetCheckFreshOnOpen false: %v", err)
	}
	enabled, _ = st.CheckFreshOnOpen(ctx, "alice")
	if enabled {
		t.Fatal("after OFF: enabled = true, want false")
	}
}
