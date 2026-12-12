package store

import "testing"

// Unread は Count - Read や、ゼロでクランプしとるで。ChMate データでは Now は単に
// Read を映すだけや (どっちも現在の読書位置やねん)、一方 Count は
// 既知の総数を運ぶんや — せやから積み残しは Count - Read で、Now は
// そいつに何の役も果たさへんのや。カウンタは独立したソースから最大値で
// マージされるから、Read より下の Count は "caught up" っちゅう意味や、
// 負の積み残しでは決してあらへんのやで。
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
