package dat

import "testing"

// TestHostFamilyFixedBaseline は hostFamily の現行入出力を固定する回帰テストや。
// 置換（publicsuffix 等）を行う際は、まず全件一致を確認すること。
func TestHostFamilyFixedBaseline(t *testing.T) {
	cases := []struct {
		host string
		want string
	}{
		{"egg.5ch.net", "5ch"},
		{"EGG.5ch.io.", "5ch"},
		{"agree.2ch.net", "5ch"},
		{"pinktower.bbspink.com", "bbspink.com"},
		{"egg.5ch.net:443", "5ch"},
		{"evil.5ch.xyz", "5ch.xyz"},
		{"evil.co.jp", "evil.co.jp"},
		{"good.co.jp", "good.co.jp"},
		{"foo.ne.jp", "foo.ne.jp"},
		{"bar.or.jp", "bar.or.jp"},
		{"a.co.uk", "a.co.uk"},
		{"b.com.au", "b.com.au"},
		{"example.com", "example.com"},
		{"sub.example.com", "example.com"},
		{"127.0.0.1", "127.0.0.1"},
		{"192.168.1.10:8080", "192.168.1.10"},
		{"[::1]:8080", "::1"},
		{"localhost", "localhost"},
		{"intranet", "intranet"},
		{"a.b.local", "b.local"},
		{"sub.example.test", "example.test"},
		{"co.jp", "co.jp"},
		{"foo.blogspot.com", "blogspot.com"},
	}
	for _, tc := range cases {
		if got := hostFamily(tc.host); got != tc.want {
			t.Errorf("hostFamily(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}
