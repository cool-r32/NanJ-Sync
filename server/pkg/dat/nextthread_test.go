package dat

import (
	"testing"
)

func TestNextThreadMatcherPositivesAndNegatives(t *testing.T) {
	baseURL := "https://egg.5ch.io/test/read.cgi/software/1700000000/"
	build5ch := func(key string) (string, bool) {
		return ThreadURL(baseURL, key)
	}

	cases := []struct {
		name      string
		srcURL    string
		srcTitle  string
		subjects  []SubjectThread
		wantKey   string
		wantTier  int
		wantFound bool
	}{
		{
			name:     "Part23 to Part24 with boilerplate noise",
			srcURL:   baseURL,
			srcTitle: "○○総合スレ Part23 [無断転載禁止]©2ch.net",
			subjects: []SubjectThread{
				{Key: "1700001000", Title: "○○総合スレ Ｐａｒｔ２４ (ﾜｯﾁｮｲW 1234-abcd) ©5ch.io", Count: 42},
			},
			wantKey:   "1700001000",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Part09 to part 10 fullwidth",
			srcURL:   baseURL,
			srcTitle: "ツール相談スレッド Ｐａｒｔ０９",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "ツール相談スレッド PART 10 【ワッチョイ】", Count: 15},
			},
			wantKey:   "1700002000",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Part japanese counter and dai marker",
			srcURL:   baseURL,
			srcTitle: "アニメ感想 第5幕 【IP有】",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "アニメ感想 第6幕 【どんぐり】", Count: 10},
			},
			wantKey:   "1700002000",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Sure counter and star markers",
			srcURL:   baseURL,
			srcTitle: "技術雑談 12スレ目",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "技術雑談 13スレ目", Count: 8},
			},
			wantKey:   "1700002000",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Star marker progression",
			srcURL:   baseURL,
			srcTitle: "【野球】応援スレ ★2",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "【野球】応援スレ ★3", Count: 50},
			},
			wantKey:   "1700002000",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Sure+digits to Part+digits",
			srcURL:   baseURL,
			srcTitle: "AI動画生成スレ23",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "AI動画生成スレ Part24", Count: 10},
			},
			wantKey:   "1700002000",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Unnumbered 6+ runes to explicit Part2",
			srcURL:   baseURL,
			srcTitle: "プログラミング雑談スレ",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "プログラミング雑談スレ Part2", Count: 5},
			},
			wantKey:   "1700002000",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Unnumbered 6+ runes to explicit Sure2",
			srcURL:   baseURL,
			srcTitle: "プログラミング雑談スレ",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "プログラミング雑談スレ2", Count: 5},
			},
			wantKey:   "1700002000",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Tier 2 full date progression",
			srcURL:   "https://egg.5ch.io/test/read.cgi/software/1767052800/",
			srcTitle: "【市況】日経平均実況 2026/12/30",
			subjects: []SubjectThread{
				{Key: "1767139200", Title: "【市況】日経平均実況 2026/12/31", Count: 100},
			},
			wantKey:   "1767139200",
			wantTier:  2,
			wantFound: true,
		},
		{
			name:     "Tier 2 year rollover M/D with serial reset to 1",
			srcURL:   "https://egg.5ch.io/test/read.cgi/software/1767150000/", // 2025-12-31
			srcTitle: "年末年始スポーツ実況 12/31(水) ★3",
			subjects: []SubjectThread{
				{Key: "1767236400", Title: "年末年始スポーツ実況 1/1(木) ★1", Count: 30},
			},
			wantKey:   "1767236400",
			wantTier:  2,
			wantFound: true,
		},
		{
			name:     "Tier 2 same day serial increment uses Tier 1",
			srcURL:   "https://egg.5ch.io/test/read.cgi/software/1767150000/",
			srcTitle: "年末年始スポーツ実況 12/31 ★2",
			subjects: []SubjectThread{
				{Key: "1767153600", Title: "年末年始スポーツ実況 12/31 ★3", Count: 30},
			},
			wantKey:   "1767153600",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Tier 3 exact same title 8+ runes",
			srcURL:   baseURL,
			srcTitle: "毎日定点観測スレッド",
			subjects: []SubjectThread{
				{Key: "1700005000", Title: "毎日定点観測スレッド", Count: 12},
			},
			wantKey:   "1700005000",
			wantTier:  3,
			wantFound: true,
		},
		{
			name:     "Tier 1 beats Tier 3 when both exist",
			srcURL:   baseURL,
			srcTitle: "プログラミング雑談スレ",
			subjects: []SubjectThread{
				{Key: "1700003000", Title: "プログラミング雑談スレ", Count: 100},
				{Key: "1700004000", Title: "プログラミング雑談スレ Part2", Count: 5},
			},
			wantKey:   "1700004000",
			wantTier:  1,
			wantFound: true,
		},
		// --- Negative / false-positive guard cases ---
		{
			name:     "Reject iPhone 16 -> iPhone 17 model number",
			srcURL:   baseURL,
			srcTitle: "iPhone 16 総合スレ",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "iPhone 17 総合スレ", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject trailing ASCII-letter + bare number (Windows 10 -> 11)",
			srcURL:   baseURL,
			srcTitle: "Windows 10",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "Windows 11", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject PS5 -> PS6",
			srcURL:   baseURL,
			srcTitle: "PS5",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "PS6", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject different topic brackets",
			srcURL:   baseURL,
			srcTitle: "【巨人】応援スレ ★1",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "【阪神】応援スレ ★2", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject anti / shelter spinoff threads",
			srcURL:   baseURL,
			srcTitle: "○○スレ Part23",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "○○スレ Part24 アンチスレ", Count: 50},
				{Key: "1700003000", Title: "○○スレ 避難所 Part24", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject older Part22 and non-newer timestamp",
			srcURL:   baseURL,
			srcTitle: "○○スレ Part23",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "○○スレ Part22", Count: 100},
				{Key: "1699999999", Title: "○○スレ Part24", Count: 100},
			},
			wantFound: false,
		},
		{
			name:     "Reject skipped serial Part23 -> Part25",
			srcURL:   baseURL,
			srcTitle: "○○スレ Part23",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "○○スレ Part25", Count: 100},
			},
			wantFound: false,
		},
		{
			name:     "Reject short unnumbered stem -> Part2 (<6 runes)",
			srcURL:   baseURL,
			srcTitle: "雑談",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "雑談 Part2", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject Tier 3 exact title shorter than 8 runes",
			srcURL:   baseURL,
			srcTitle: "雑談総合スレッ", // 7 runes
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "雑談総合スレッ", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject 4-digit year progression",
			srcURL:   baseURL,
			srcTitle: "2026年のニュース",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "2027年のニュース", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject mid-word ver/vol/no markers in ASCII words",
			srcURL:   baseURL,
			srcTitle: "Server 1 総合スレ",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "Server 2 総合スレ", Count: 50},
				{Key: "1700002100", Title: "Silver 2 総合スレ", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject mid-word no marker (Piano 2 -> Piano 3)",
			srcURL:   baseURL,
			srcTitle: "Piano 2 総合スレ",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "Piano 3 総合スレ", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject mid-word vol marker (Revol 1 -> Revol 2)",
			srcURL:   baseURL,
			srcTitle: "Revol 1 総合スレ",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "Revol 2 総合スレ", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject sure + 4-digit year or age bracket",
			srcURL:   baseURL,
			srcTitle: "○○スレ 2026年ニュース",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "○○スレ 2027年ニュース", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject sure + age bracket (50代 -> 51代)",
			srcURL:   baseURL,
			srcTitle: "○○スレ 50代",
			subjects: []SubjectThread{
				{Key: "1700002000", Title: "○○スレ 51代", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject date partial match inside fraction (1/100 -> 1/110)",
			srcURL:   "https://egg.5ch.io/test/read.cgi/software/1767052800/",
			srcTitle: "模型コレクションスレ 1/100",
			subjects: []SubjectThread{
				{Key: "1767139200", Title: "模型コレクションスレ 1/110", Count: 50},
			},
			wantFound: false,
		},
		{
			name:     "Reject date delta > 14 days",
			srcURL:   "https://egg.5ch.io/test/read.cgi/software/1767052800/",
			srcTitle: "【市況】日経平均実況 2026/12/01",
			subjects: []SubjectThread{
				{Key: "1767139200", Title: "【市況】日経平均実況 2026/12/20", Count: 100},
			},
			wantFound: false,
		},
		{
			name:     "Reject date rollover with non-1 serial",
			srcURL:   "https://egg.5ch.io/test/read.cgi/software/1767052800/",
			srcTitle: "年末年始スポーツ実況 12/30 ★4",
			subjects: []SubjectThread{
				{Key: "1767139200", Title: "年末年始スポーツ実況 12/31 ★2", Count: 100},
			},
			wantFound: false,
		},
		{
			name:     "Duplicate tie-break: resident adopted (>=20 and >=2x)",
			srcURL:   baseURL,
			srcTitle: "○○スレ Part23",
			subjects: []SubjectThread{
				{Key: "1700001000", Title: "○○スレ Part24", Count: 5},
				{Key: "1700001100", Title: "○○スレ Part24", Count: 45},
			},
			wantKey:   "1700001100",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Duplicate tie-break: close counts pick earliest created",
			srcURL:   baseURL,
			srcTitle: "○○スレ Part23",
			subjects: []SubjectThread{
				{Key: "1700001200", Title: "○○スレ Part24", Count: 12},
				{Key: "1700001000", Title: "○○スレ Part24", Count: 8},
			},
			wantKey:   "1700001000",
			wantTier:  1,
			wantFound: true,
		},
		{
			name:     "Duplicate tie-break: live preferred over full thread",
			srcURL:   baseURL,
			srcTitle: "○○スレ Part23",
			subjects: []SubjectThread{
				{Key: "1700001000", Title: "○○スレ Part24", Count: 1000},
				{Key: "1700001100", Title: "○○スレ Part24", Count: 5},
			},
			wantKey:   "1700001100",
			wantTier:  1,
			wantFound: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := FindNextThread(tc.srcURL, tc.srcTitle, tc.subjects, build5ch, nil)
			if ok != tc.wantFound {
				t.Fatalf("found=%v (cand=%+v), want %v", ok, got, tc.wantFound)
			}
			if !tc.wantFound {
				return
			}
			if got.Key != tc.wantKey || got.Tier != tc.wantTier {
				t.Fatalf("got key=%s tier=%d, want key=%s tier=%d", got.Key, got.Tier, tc.wantKey, tc.wantTier)
			}
		})
	}
}

func TestParseSubjectSupportsCGIKeysAndBoardGroupKey(t *testing.T) {
	raw := []byte("1700000001.dat<>テスト1 (10)\n1700000002.cgi<>テスト2 (20)\n")
	threads := ParseSubject(raw)
	if len(threads) != 2 || threads[0].Key != "1700000001" || threads[1].Key != "1700000002" {
		t.Fatalf("unexpected ParseSubject result: %+v", threads)
	}

	k1, ok1 := NextThreadBoardGroupKey("https://egg.5ch.net/test/read.cgi/software/1700000001/")
	k2, ok2 := NextThreadBoardGroupKey("https://egg.5ch.io/test/read.cgi/software/1700000002/")
	k3, ok3 := NextThreadBoardGroupKey("https://mercury.bbspink.com/test/read.cgi/software/1700000003/")
	k4, ok4 := NextThreadBoardGroupKey("https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1700000004/")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("expected all board keys ok")
	}
	if k1 != k2 {
		t.Fatalf("5ch.net and 5ch.io should share key: %q vs %q", k1, k2)
	}
	if k1 == k3 || k1 == k4 || k3 == k4 {
		t.Fatalf("distinct networks must have distinct keys: %q %q %q", k1, k3, k4)
	}
}
