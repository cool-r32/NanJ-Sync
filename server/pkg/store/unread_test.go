package store

import "testing"

// Unread は Count - Read をゼロでクランプした値である。ChMate データでは Now は単に
// Read を映すだけ (どちらも現在の読書位置) である一方、Count は
// 既知の総数を持つ — そのため積み残しは Count - Read であり、Now は
// それに関与しない。カウンタは独立したソースから最大値で
// マージされるため、Read より下の Count は "caught up" を意味し、
// 負の積み残しではない。
func TestThreadRecordUnread(t *testing.T) {
	cases := []struct {
		name  string
		read  int64
		now   int64
		count int64
		want  int64
	}{
		{"chmate shape: read=now, count ahead", 10, 10, 20, 10},
		{"some unread", 2, 2, 5, 3},
		{"all read", 5, 5, 5, 0},
		{"count below read clamps to zero", 10, 10, 4, 0},
		{"nothing read yet", 0, 0, 7, 7},
		{"both zero", 0, 0, 0, 0},
		{"now above read is not unread", 5, 9, 5, 0},
		{"now below count does not hide unread", 5, 5, 9, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record := ThreadRecord{Read: tc.read, Now: tc.now, Count: tc.count}
			if got := record.Unread(); got != tc.want {
				t.Fatalf("Unread() for read=%d now=%d count=%d = %d, want %d", tc.read, tc.now, tc.count, got, tc.want)
			}
		})
	}
}
