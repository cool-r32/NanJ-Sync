package dat

import (
	"fmt"
	"reflect"
	"testing"
)

func TestFirstAnchor(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"plain stored anchor", "&gt;&gt;2 それな", 2},
		{"no anchor", "本文のみ", 0},
		{"empty", "", 0},
		{"range anchors to first number", "&gt;&gt;1-5 まとめて", 1},
		{"range with dash variant", "&gt;&gt;10-12", 10},
		{"multiple anchors take the first", "&gt;&gt;3 &gt;&gt;5", 3},
		{"comma separated anchors", "&gt;&gt;3,&gt;&gt;5", 3},
		{"readcgi link", `<a href="../test/read.cgi/board/1234567890/7">&gt;&gt;7</a> です`, 7},
		{"readcgi absolute link", `<a href="https://example.com/test/read.cgi/board/1234567890/12">&gt;&gt;12</a>`, 12},
		{"external link is not an anchor", `<a href="http://example.com">http://example.com</a> &gt;&gt;4`, 4},
		{"uppercase readcgi tag", `<A HREF="../test/read.cgi/board/1234567890/5">click</A>`, 5},
		{"anchor inside external link text", `<a href="http://example.com">&gt;&gt;5</a> tail`, 5},
		{"anchor inside javascript link text", `<a href="javascript:void(0)">&gt;&gt;6</a>`, 6},
		{"anchor inside readcgi link with zero number", `<a href="../test/read.cgi/board/1234567890/0">&gt;&gt;4</a>`, 4},
		{"invalid anchor inside link text is skipped", `<a href="http://example.com">&gt;&gt;0 &gt;&gt;5</a>`, 5},
		{"zero is not an anchor", "&gt;&gt;0 &gt;&gt;6", 6},
		{"raw unescaped anchor", ">>9 こちら", 9},
		{"anchor after text", "ああ &gt;&gt;8 これ", 8},
		{"triple bracket", "&gt;&gt;&gt;5", 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FirstAnchor(tc.body); got != tc.want {
				t.Fatalf("FirstAnchor(%q) = %d, want %d", tc.body, got, tc.want)
			}
		})
	}
}

func treePosts(bodies ...string) []Post {
	posts := make([]Post, 0, len(bodies))
	for i, body := range bodies {
		posts = append(posts, Post{Number: i + 1, Body: body})
	}
	return posts
}

func entryNumbers(entries []TreeEntry) []int {
	numbers := make([]int, 0, len(entries))
	for _, e := range entries {
		numbers = append(numbers, e.Post.Number)
	}
	return numbers
}

func entryDepths(entries []TreeEntry) []int {
	depths := make([]int, 0, len(entries))
	for _, e := range entries {
		depths = append(depths, e.Depth)
	}
	return depths
}

func TestBuildTreeBasic(t *testing.T) {
	posts := treePosts(
		"root",         // 1
		"&gt;&gt;1 子",  // 2 → 1
		"&gt;&gt;1 子2", // 3 → 1
		"&gt;&gt;2 孫",  // 4 → 2
		"別の root",      // 5
	)
	entries := BuildTree(posts)
	if got, want := entryNumbers(entries), []int{1, 2, 4, 3, 5}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if got, want := entryDepths(entries), []int{0, 1, 2, 1, 0}; !reflect.DeepEqual(got, want) {
		t.Fatalf("depths = %v, want %v", got, want)
	}
}

func TestBuildTreeMultipleAnchorsFirstOnly(t *testing.T) {
	posts := treePosts(
		"root",                   // 1
		"root2",                  // 2
		"&gt;&gt;2 &gt;&gt;1 両方", // 3 → 2 only
	)
	entries := BuildTree(posts)
	if got, want := entryNumbers(entries), []int{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if got, want := entryDepths(entries), []int{0, 0, 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("depths = %v, want %v (3 must hang under 2, not 1)", got, want)
	}
}

func TestBuildTreeAnchorCycleStaysFinite(t *testing.T) {
	// 1 が 2 を引用（前方）、2 が 1 を引用：テキスト上の循環。
	// 前のレスはルートのままで、後のレスはその下にぶら下がる。
	posts := treePosts(
		"&gt;&gt;2 先取り", // 1 → forward reference, root
		"&gt;&gt;1 返信",  // 2 → 1
		"&gt;&gt;2 返信",  // 3 → 2
	)
	entries := BuildTree(posts)
	if got, want := entryNumbers(entries), []int{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if got, want := entryDepths(entries), []int{0, 1, 2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("depths = %v, want %v", got, want)
	}
}

func TestBuildTreeForwardReferenceIsRoot(t *testing.T) {
	posts := treePosts(
		"root",         // 1
		"&gt;&gt;4 未来", // 2 → 4 (forward), root
		"root3",        // 3
		"root4",        // 4
	)
	entries := BuildTree(posts)
	if got, want := entryNumbers(entries), []int{1, 2, 3, 4}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if got, want := entryDepths(entries), []int{0, 0, 0, 0}; !reflect.DeepEqual(got, want) {
		t.Fatalf("depths = %v, want %v", got, want)
	}
}

func TestBuildTreeNonexistentAndSelfAnchorAreRoots(t *testing.T) {
	posts := treePosts(
		"root",             // 1
		"&gt;&gt;99 存在しない", // 2 → 99, root
		"&gt;&gt;3 自分自身",   // 3 → 3 (self), root
	)
	entries := BuildTree(posts)
	if got, want := entryNumbers(entries), []int{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if got, want := entryDepths(entries), []int{0, 0, 0}; !reflect.DeepEqual(got, want) {
		t.Fatalf("depths = %v, want %v", got, want)
	}
}

func TestBuildTreeDepthCap(t *testing.T) {
	const n = MaxTreeDepth + 15
	bodies := make([]string, 0, n)
	bodies = append(bodies, "root")
	for i := 2; i <= n; i++ {
		bodies = append(bodies, fmt.Sprintf("&gt;&gt;%d chain", i-1))
	}
	entries := BuildTree(treePosts(bodies...))
	if len(entries) != n {
		t.Fatalf("entries = %d, want %d (every post exactly once)", len(entries), n)
	}
	for i, e := range entries {
		if e.Post.Number != i+1 {
			t.Fatalf("entry %d is post %d, want the chain in order", i, e.Post.Number)
		}
		want := i
		if want > MaxTreeDepth {
			want = MaxTreeDepth
		}
		if e.Depth != want {
			t.Fatalf("post %d depth = %d, want %d", e.Post.Number, e.Depth, want)
		}
	}
}

func TestBuildTreeNoAnchorsKeepsOrder(t *testing.T) {
	posts := treePosts("a", "b", "c", "d")
	entries := BuildTree(posts)
	if got, want := entryNumbers(entries), []int{1, 2, 3, 4}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v (same as normal view)", got, want)
	}
	if got, want := entryDepths(entries), []int{0, 0, 0, 0}; !reflect.DeepEqual(got, want) {
		t.Fatalf("depths = %v, want %v", got, want)
	}
}

func TestBuildTreeDeterministic(t *testing.T) {
	posts := treePosts(
		"root",       // 1
		"&gt;&gt;1",  // 2 → 1
		"root3",      // 3
		"&gt;&gt;2",  // 4 → 2
		"&gt;&gt;1",  // 5 → 1
		"&gt;&gt;99", // 6 → dangling, root
	)
	first := BuildTree(posts)
	second := BuildTree(posts)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("same input gave different output:\n%v\n%v", first, second)
	}
	// 出力は入力順ではなくレスの集合に依存しなければならない。
	shuffled := []Post{posts[3], posts[0], posts[5], posts[2], posts[4], posts[1]}
	if got := BuildTree(shuffled); !reflect.DeepEqual(got, first) {
		t.Fatalf("shuffled input gave different output:\n%v\n%v", got, first)
	}
	if got, want := entryNumbers(first), []int{1, 2, 4, 5, 3, 6}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestBuildTreeAnchorInsideLinkTextParent(t *testing.T) {
	// レンダラは外部リンクのテキストとして書かれた >> アンカーを
	// リンク化するため、ツリーもそれを親として扱わなければならない。
	posts := treePosts(
		"root",
		`<a href="http://example.com">&gt;&gt;1</a> リンク内アンカー`,
	)
	entries := BuildTree(posts)
	if got, want := entryDepths(entries), []int{0, 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("depths = %v, want %v (anchor inside link text must count as a parent)", got, want)
	}
}

func TestBuildTreeReadcgiLinkParent(t *testing.T) {
	posts := treePosts(
		"root",
		`<a href="../test/read.cgi/board/1234567890/1">&gt;&gt;1</a> リンク形式`,
	)
	entries := BuildTree(posts)
	if got, want := entryDepths(entries), []int{0, 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("depths = %v, want %v (read.cgi link must count as an anchor)", got, want)
	}
}
