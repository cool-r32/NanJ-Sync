package store

import (
	"context"
	"testing"
)

// WishList 13: サムネイル表示とモザイクの設定や。既定は両方
// ON (出すけど伏せる安全側) で、ユーザー別に保存されるんやで。
func TestThumbSettings(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	enabled, err := st.ThumbEnabled(ctx, "alice")
	if err != nil || !enabled {
		t.Fatalf("ThumbEnabled (unset) = %v, %v; want true", enabled, err)
	}
	mosaic, err := st.ThumbMosaic(ctx, "alice")
	if err != nil || !mosaic {
		t.Fatalf("ThumbMosaic (unset) = %v, %v; want true", mosaic, err)
	}

	if err := st.SetThumbEnabled(ctx, "alice", false); err != nil {
		t.Fatalf("SetThumbEnabled: %v", err)
	}
	if err := st.SetThumbMosaic(ctx, "alice", false); err != nil {
		t.Fatalf("SetThumbMosaic: %v", err)
	}
	enabled, _ = st.ThumbEnabled(ctx, "alice")
	mosaic, _ = st.ThumbMosaic(ctx, "alice")
	if enabled || mosaic {
		t.Fatalf("after OFF: enabled=%v mosaic=%v, want both false", enabled, mosaic)
	}

	// bob には影響せえへんのや (ユーザー別設定や)。
	enabled, _ = st.ThumbEnabled(ctx, "bob")
	mosaic, _ = st.ThumbMosaic(ctx, "bob")
	if !enabled || !mosaic {
		t.Fatalf("bob settings = %v/%v, want defaults true/true", enabled, mosaic)
	}

	// ON に戻せるんや。
	if err := st.SetThumbEnabled(ctx, "alice", true); err != nil {
		t.Fatalf("SetThumbEnabled true: %v", err)
	}
	enabled, _ = st.ThumbEnabled(ctx, "alice")
	if !enabled {
		t.Fatal("ThumbEnabled after ON = false")
	}
}
