package dat

import (
	"reflect"
	"testing"
)

func TestCanonicalThreadIdentity(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{
			name: "5ch net",
			url:  "https://egg.5ch.net/test/read.cgi/livejupiter/1740123456/",
			want: "5ch:livejupiter/1740123456",
		},
		{
			name: "5ch io relocated",
			url:  "https://eagle.5ch.io/test/read.cgi/livejupiter/1740123456/l50",
			want: "5ch:livejupiter/1740123456",
		},
		{
			name: "shitaraba",
			url:  "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/",
			want: "jbbs:jbbs.shitaraba.net/computer/44649/1504256668",
		},
		{
			name: "other readcgi",
			url:  "https://open.example.com/test/read.cgi/news/1700000001/",
			want: "bbs:open.example.com/news/1700000001",
		},
		{
			name: "unparseable fallback",
			url:  "  https://example.com/custom  ",
			want: "https://example.com/custom",
		},
	}
	for _, tc := range cases {
		if got := CanonicalThreadIdentity(tc.url); got != tc.want {
			t.Errorf("%s: CanonicalThreadIdentity(%q) = %q, want %q", tc.name, tc.url, got, tc.want)
		}
	}
}

func TestThreadCreatedUnix(t *testing.T) {
	if sec, ok := ThreadCreatedUnix("https://egg.5ch.io/test/read.cgi/software/1740123456/"); !ok || sec != 1740123456 {
		t.Errorf("5ch URL: got (%d, %v), want (1740123456, true)", sec, ok)
	}
	if _, ok := ThreadCreatedUnix("https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"); ok {
		t.Errorf("shitaraba URL should return false")
	}
	if _, ok := ThreadCreatedUnix("https://egg.5ch.io/test/read.cgi/software/abc/"); ok {
		t.Errorf("non-numeric key should return false")
	}
}

func TestReplyTargetsBefore(t *testing.T) {
	const cur5ch = "https://egg.5ch.io/test/read.cgi/livejupiter/1740123456/"
	const curJBBS = "https://jbbs.shitaraba.net/bbs/read.cgi/computer/44649/1504256668/"

	cases := []struct {
		name string
		body string
		num  int
		cur  string
		want []int
	}{
		{
			name: "single escaped",
			body: "&gt;&gt;25 おはよう",
			num:  30,
			cur:  cur5ch,
			want: []int{25},
		},
		{
			name: "second anchor in body",
			body: "&gt;&gt;10 そうやな <br> &gt;&gt;25 ええと思うで",
			num:  30,
			cur:  cur5ch,
			want: []int{10, 25},
		},
		{
			name: "comma list",
			body: "&gt;&gt;10,25,10,30,35",
			num:  30,
			cur:  cur5ch,
			want: []int{10, 25},
		},
		{
			name: "range max 10 allowed",
			body: "&gt;&gt;21-30",
			num:  40,
			cur:  cur5ch,
			want: []int{21, 22, 23, 24, 25, 26, 27, 28, 29, 30},
		},
		{
			name: "range 11 ignored",
			body: "&gt;&gt;21-31",
			num:  40,
			cur:  cur5ch,
			want: nil,
		},
		{
			name: "mass range ignored",
			body: "&gt;&gt;1-1000",
			num:  1001,
			cur:  cur5ch,
			want: nil,
		},
		{
			name: "mixed comma and range",
			body: "&gt;&gt;5,24-26,1-100",
			num:  30,
			cur:  cur5ch,
			want: []int{5, 24, 25, 26},
		},
		{
			name: "fullwidth syntax",
			body: "＞＞１０，１２－１４、２５",
			num:  30,
			cur:  cur5ch,
			want: []int{10, 12, 13, 14, 25},
		},
		{
			name: "fullwidth space after anchor",
			body: "＞＞\u3000２５",
			num:  30,
			cur:  cur5ch,
			want: []int{25},
		},
		{
			name: "same thread relative readcgi link with range text",
			body: `<a href="../test/read.cgi/livejupiter/1740123456/24-26" rel="noopener noreferrer">&gt;&gt;24-26</a>`,
			num:  30,
			cur:  cur5ch,
			want: []int{24, 25, 26},
		},
		{
			name: "same thread absolute 5ch mirror link",
			body: `<a href="https://eagle.5ch.net/test/read.cgi/livejupiter/1740123456/18">&gt;&gt;18</a>`,
			num:  30,
			cur:  cur5ch,
			want: []int{18},
		},
		{
			name: "other thread readcgi link ignored",
			body: `<a href="https://egg.5ch.io/test/read.cgi/livejupiter/1740999999/18">&gt;&gt;18</a>`,
			num:  30,
			cur:  cur5ch,
			want: nil,
		},
		{
			name: "other thread relative readcgi link ignored",
			body: `<a href="../test/read.cgi/livejupiter/1740999999/18">&gt;&gt;18</a>`,
			num:  30,
			cur:  cur5ch,
			want: nil,
		},
		{
			name: "external URL ignored",
			body: `<a href="https://example.com/18">&gt;&gt;18</a> https://example.com/a?x=>>19`,
			num:  30,
			cur:  cur5ch,
			want: nil,
		},
		{
			name: "shitaraba same thread link",
			body: `<a href="/bbs/read.cgi/computer/44649/1504256668/7">&gt;&gt;7</a>`,
			num:  10,
			cur:  curJBBS,
			want: []int{7},
		},
		{
			name: "shitaraba other thread link ignored",
			body: `<a href="/bbs/read.cgi/computer/44649/1504999999/7">&gt;&gt;7</a>`,
			num:  10,
			cur:  curJBBS,
			want: nil,
		},
		{
			name: "zero and forward references ignored",
			body: "&gt;&gt;0 &gt;&gt;30 &gt;&gt;31 &gt;&gt;999",
			num:  30,
			cur:  cur5ch,
			want: nil,
		},
	}

	for _, tc := range cases {
		got := ReplyTargetsBefore(tc.body, tc.num, tc.cur)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: ReplyTargetsBefore(%q, %d) = %v, want %v", tc.name, tc.body, tc.num, got, tc.want)
		}
	}
}

func TestMatchPostedNumber(t *testing.T) {
	posts := []Post{
		{Number: 1, Body: "スレ立て本文やで"},
		{Number: 2, Body: "他の人のレス"},
		{Number: 3, Body: `<img src="sssp://img.5ch.io/ico/test.gif"><br> テスト1行目 <br> テスト2行目 <br><hr><font color="blue">Monazilla</font>`},
		{Number: 4, Body: " &gt;&gt;2 <br> お疲れさん "},
	}

	if got := MatchPostedNumber(posts, "テスト1行目\r\nテスト2行目", 2, false); got != 3 {
		t.Errorf("match with sssp/br/hr: got %d, want 3", got)
	}
	if got := MatchPostedNumber(posts, ">>2\nお疲れさん", 2, false); got != 4 {
		t.Errorf("match escaped anchor: got %d, want 4", got)
	}
	// prevCachedLast より前のレスは候補外になる。
	if got := MatchPostedNumber(posts, "テスト1行目\nテスト2行目", 3, false); got != 0 {
		t.Errorf("match before prevCachedLast: got %d, want 0", got)
	}
	// キャッシュなし (0) は末尾から走査する。
	if got := MatchPostedNumber(posts, "テスト1行目\nテスト2行目", 0, false); got != 3 {
		t.Errorf("match without cache: got %d, want 3", got)
	}
	// 重複本文は新しいレス番号を優先する。
	dup := append(append([]Post{}, posts...), Post{Number: 5, Body: " お疲れさん "}, Post{Number: 6, Body: " お疲れさん "})
	if got := MatchPostedNumber(dup, "お疲れさん", 4, false); got != 6 {
		t.Errorf("duplicate body should pick newest: got %d, want 6", got)
	}
}
