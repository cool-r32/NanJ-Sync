package dat

import "testing"

func TestCanonicalBoardIdentityAndSeparation(t *testing.T) {
	cases := []struct {
		url      string
		wantKey  string
		wantOK   bool
		wantBURL string
	}{
		{"https://eagle.5ch.io/test/read.cgi/livejupiter/1700000001/", "5ch:livejupiter", true, "https://eagle.5ch.io/livejupiter/"},
		{"https://eagle.5ch.net/livejupiter/", "5ch:livejupiter", true, "https://eagle.5ch.net/livejupiter/"},
		{"https://swallow.2ch.net/test/read.cgi/livejupiter/1700000002/", "5ch:livejupiter", true, "https://swallow.2ch.net/livejupiter/"},
		{"https://mercury.bbspink.com/test/read.cgi/livejupiter/1700000003/", "bbspink:livejupiter", true, "https://mercury.bbspink.com/livejupiter/"},
		{"https://venus.bbspink.com/livejupiter/", "bbspink:livejupiter", true, "https://venus.bbspink.com/livejupiter/"},
		{"https://jbbs.shitaraba.net/bbs/read.cgi/sports/12345/1700000004/", "jbbs:jbbs.shitaraba.net/sports/12345", true, "https://jbbs.shitaraba.net/sports/12345/"},
		{"https://jbbs.shitaraba.net/sports/12345/", "jbbs:jbbs.shitaraba.net/sports/12345", true, "https://jbbs.shitaraba.net/sports/12345/"},
		{"https://jbbs.shitaraba.net/sports/12345/subject.txt", "jbbs:jbbs.shitaraba.net/sports/12345", true, "https://jbbs.shitaraba.net/sports/12345/"},
		{"https://example.bbs/test/read.cgi/tech/1700000005/", "bbs:example.bbs/tech", true, "https://example.bbs/tech/"},
		{"https://example.bbs/tech/", "bbs:example.bbs/tech", true, "https://example.bbs/tech/"},
		{"https://jbbs.shitaraba.net/sports/", "", false, ""},
		{"javascript:alert(1)", "", false, ""},
		{"", "", false, ""},
	}
	for _, tc := range cases {
		info, ok := ResolveBoardIdentity(tc.url)
		if ok != tc.wantOK {
			t.Errorf("ResolveBoardIdentity(%q) ok = %v, want %v (info=%+v)", tc.url, ok, tc.wantOK, info)
			continue
		}
		if !ok {
			if got := CanonicalBoardIdentity(tc.url); got != "" {
				t.Errorf("CanonicalBoardIdentity(%q) = %q, want empty", tc.url, got)
			}
			continue
		}
		if info.Key != tc.wantKey || info.BoardURL != tc.wantBURL {
			t.Errorf("ResolveBoardIdentity(%q) = %+v, want key=%q boardURL=%q", tc.url, info, tc.wantKey, tc.wantBURL)
		}
		if got := CanonicalBoardIdentity(tc.url); got != tc.wantKey {
			t.Errorf("CanonicalBoardIdentity(%q) = %q, want %q", tc.url, got, tc.wantKey)
		}
	}
}

func TestResolveThreadIdentity(t *testing.T) {
	k1, ok := ResolveThreadIdentity("https://eagle.5ch.net/test/read.cgi/livejupiter/1700000001/")
	if !ok || k1 != "5ch:livejupiter/1700000001" {
		t.Fatalf("got (%q, %v)", k1, ok)
	}
	k2, ok := ResolveThreadIdentity("https://swallow.5ch.io/test/read.cgi/livejupiter/1700000001/")
	if !ok || k2 != k1 {
		t.Fatalf("expected 5ch relocation match: %q vs %q", k1, k2)
	}
	ks, ok := ResolveThreadIdentity("https://jbbs.shitaraba.net/bbs/read.cgi/sports/12345/1700000002/")
	if !ok || ks != "jbbs:jbbs.shitaraba.net/sports/12345/1700000002" {
		t.Fatalf("shitaraba got (%q, %v)", ks, ok)
	}
	if _, ok := ResolveThreadIdentity("https://eagle.5ch.io/livejupiter/"); ok {
		t.Fatalf("board URL must not resolve as thread identity")
	}
	if _, ok := ResolveThreadIdentity("https://jbbs.shitaraba.net/sports/12345/"); ok {
		t.Fatalf("shitaraba board URL must not resolve as thread identity")
	}
}
