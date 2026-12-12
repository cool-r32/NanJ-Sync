package dat

import (
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// MaxTreeDepth はツリー表示のインデント深さの上限や。これより長い
// 返信チェーンは論理的には入れ子が続くけど、表示の深さはここで
// 成長が止まるで。1000レスのチェーンがレスをページの端の外へ
// 押し出してまうことはあらへん。
const MaxTreeDepth = 10

// TreeEntry はツリー（返信構造）順に配置されたレス1件や。
type TreeEntry struct {
	Post  Post
	Depth int // 0 = ルートや。上限は MaxTreeDepth やで
}

// anchorRefPattern は生の DAT 本文の中から >> アンカーの候補を
// 見つけるやつや：保存形式のプレーンなアンカー（"&gt;&gt;123" か、
// ソースがエスケープされとらんかったときの生の ">>123"）か、
// BBS が生成した <a> タグや。タグの方は href でアンカーかどうかが
// 決まるで（renderAnchor と同じホワイトリスト規則や）。<a> の方は
// 大文字小文字を区別せん。render.go の markupPattern もそうやからや。
var anchorRefPattern = regexp.MustCompile(`(?:&gt;&gt;|>>)(\d+)|(?i:<a\s[^>]*?href="([^"]*)"[^>]*>(.*?)</a\s*>)`)

// plainAnchorPattern はプレーンテキストとして表示されるテキスト
// （本文セグメントかリンクの内側テキスト）の中からプレーンな
// >> アンカーを見つけるやつや。
var plainAnchorPattern = regexp.MustCompile(`(?:&gt;&gt;|>>)(\d+)`)

// firstPlainAnchor は s の中にある最初の有効なプレーン >> アンカーを
// 返すやつや。無かったら 0 や。">>0" と int をオーバーフローする
// 数字はアンカーやあらへんからスキップするで。FirstAnchor と同じや。
func firstPlainAnchor(s string) int {
	for len(s) > 0 {
		loc := plainAnchorPattern.FindStringSubmatchIndex(s)
		if loc == nil {
			return 0
		}
		if n, err := strconv.Atoi(s[loc[2]:loc[3]]); err == nil && n > 0 {
			return n
		}
		s = s[loc[1]:]
	}
	return 0
}

// FirstAnchor は生の DAT 本文にある最初の >> アンカーが参照する
// レス番号を返すやつや。本文にアンカーが無かったら 0 やで。
//
// 数えるのは最初の アンカーだけや（ChMate の規則や：同じレスの
// 後ろのアンカーはツリー目的では無視されるんや）。>>1-5 みたいな
// 範囲はその最初の数字にアンカーするで。BBS が生成した read.cgi
// リンクは飛び先のレス番号で数えるんや。それ以外のリンクはそれ自体は
// アンカーやあらへんけど、レンダラはその内側テキストをプレーン
// テキストとして出すから、そういうリンクの中に書かれた >> アンカーは
// それでも数えるで；スキャンはその後リンクの後ろから続くんや。
func FirstAnchor(body string) int {
	rest := body
	for len(rest) > 0 {
		loc := anchorRefPattern.FindStringSubmatchIndex(rest)
		if loc == nil {
			return 0
		}
		switch {
		case loc[2] >= 0:
			// プレーンな >>N や：グループ1が数字やで。
			if n, err := strconv.Atoi(rest[loc[2]:loc[3]]); err == nil && n > 0 {
				return n
			}
			// ">>0" かオーバーフローする数字はアンカーやあらへん；
			// その後ろからスキャンを続けるで。
		case loc[4] >= 0:
			// <a> タグや：グループ2が href や。末尾にレス番号が付いた
			// read.cgi リンクだけがそれ自体アンカーになるんや、
			// renderAnchor とまったく同じやで。
			href := html.UnescapeString(strings.TrimSpace(rest[loc[4]:loc[5]]))
			if strings.Contains(href, "read.cgi") {
				if m := readcgiAnchorPattern.FindStringSubmatch(href); m != nil {
					if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
						return n
					}
				}
			}
			// ジャンプリンクやあらへん：renderAnchor は内側テキスト
			// （グループ3）をプレーンテキストとして出すから、リンクの中に
			// 書かれたアンカーはそれでも数えるんや。
			if n := firstPlainAnchor(rest[loc[6]:loc[7]]); n > 0 {
				return n
			}
		}
		rest = rest[loc[1]:]
	}
	return 0
}

// BuildTree はレスを返信ツリーに並べるやつや。行きがけ順に
// 平たくしとるで：レスの後にはその返信（レス番号順）が続き、
// ルートはレス番号順に現れるんや。全レスがちょうど1回ずつ現れるで。
//
// レスの親はその最初の >> アンカーや。ただし飛び先がスレ内に
// 実在する、それより前のレスのときだけやで。自己参照、前方参照、
// 存在せん番号へのアンカーは、そのレスをルートに置くんや。親は常に
// 子より前に来るから、結果は構造上フォレストになるで：テキスト内の
// アンカー循環（A が B を引用、B が A を引用）はループを作れへん —
// ペアのうち前の方のレスがそのままルートに残るだけや。出力は
// レスの集合だけに依存して、入力順には依存せんのや。
func BuildTree(posts []Post) []TreeEntry {
	byNumber := make(map[int]Post, len(posts))
	for _, post := range posts {
		if _, dup := byNumber[post.Number]; !dup {
			byNumber[post.Number] = post
		}
	}

	children := make(map[int][]int)
	var roots []int
	classified := make(map[int]bool, len(posts))
	for _, post := range posts {
		if classified[post.Number] {
			continue // 番号が重複しとる：最初のコピーが勝つで
		}
		classified[post.Number] = true
		if parent := FirstAnchor(post.Body); parent >= 1 && parent < post.Number {
			if _, ok := byNumber[parent]; ok {
				children[parent] = append(children[parent], post.Number)
				continue
			}
		}
		roots = append(roots, post.Number)
	}
	sort.Ints(roots)
	for _, kids := range children {
		sort.Ints(kids)
	}

	type frame struct {
		number int
		depth  int
	}
	entries := make([]TreeEntry, 0, len(posts))
	emitted := make(map[int]bool, len(posts))
	stack := make([]frame, 0, len(roots))
	for i := len(roots) - 1; i >= 0; i-- {
		stack = append(stack, frame{number: roots[i]})
	}
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if emitted[f.number] {
			continue
		}
		emitted[f.number] = true
		depth := f.depth
		if depth > MaxTreeDepth {
			depth = MaxTreeDepth
		}
		entries = append(entries, TreeEntry{Post: byNumber[f.number], Depth: depth})
		kids := children[f.number]
		for i := len(kids) - 1; i >= 0; i-- {
			stack = append(stack, frame{number: kids[i], depth: f.depth + 1})
		}
	}
	return entries
}
