package dat

import (
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// MaxTreeDepth はツリー表示のインデント深さの上限。これより長い
// 返信チェーンは論理的には入れ子が続くが、表示の深さはここで
// 成長が止まる。1000レスのチェーンがレスをページの端の外へ
// 押し出してしまうことはない。
const MaxTreeDepth = 10

// TreeEntry はツリー（返信構造）順に配置されたレス1件。
type TreeEntry struct {
	Post  Post
	Depth int // 0 = ルート。上限は MaxTreeDepth
}

// anchorRefPattern は生の DAT 本文の中から >> アンカーの候補を
// 見つける：保存形式のプレーンなアンカー（"&gt;&gt;123" か、
// ソースがエスケープされていなかったときの生の ">>123"）か、
// BBS が生成した <a> タグ。タグの方は href でアンカーかどうかが
// 決まる（renderAnchor と同じホワイトリスト規則）。<a> の方は
// 大文字小文字を区別しない。render.go の markupPattern も同様のためである。
var anchorRefPattern = regexp.MustCompile(`(?:&gt;&gt;|>>)(\d+)|(?i:<a\s[^>]*?href="([^"]*)"[^>]*>(.*?)</a\s*>)`)

// plainAnchorPattern はプレーンテキストとして表示されるテキスト
// （本文セグメントまたはリンクの内側テキスト）の中からプレーンな
// >> アンカーを見つける。
var plainAnchorPattern = regexp.MustCompile(`(?:&gt;&gt;|>>)(\d+)`)

// firstPlainAnchor は s の中にある最初の有効なプレーン >> アンカーを
// 返す。無ければ 0。">>0" と int をオーバーフローする
// 数字はアンカーではないためスキップする。FirstAnchor と同じ。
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
// レス番号を返す。本文にアンカーが無ければ 0。
//
// 数えるのは最初のアンカーだけ（ChMate の規則：同じレスの
// 後ろのアンカーはツリー目的では無視される）。>>1-5 のような
// 範囲はその最初の数字にアンカーする。BBS が生成した read.cgi
// リンクは飛び先のレス番号で数える。それ以外のリンクはそれ自体は
// アンカーではないが、レンダラはその内側テキストをプレーン
// テキストとして出すため、そういうリンクの中に書かれた >> アンカーも
// 数える；スキャンはその後リンクの後ろから続く。
func FirstAnchor(body string) int {
	rest := body
	for len(rest) > 0 {
		loc := anchorRefPattern.FindStringSubmatchIndex(rest)
		if loc == nil {
			return 0
		}
		switch {
		case loc[2] >= 0:
			// プレーンな >>N：グループ1が数字。
			if n, err := strconv.Atoi(rest[loc[2]:loc[3]]); err == nil && n > 0 {
				return n
			}
			// ">>0" またはオーバーフローする数字はアンカーではない；
			// その後ろからスキャンを続ける。
		case loc[4] >= 0:
			// <a> タグ：グループ2が href。末尾にレス番号が付いた
			// read.cgi リンクだけがそれ自体アンカーになる（
			// renderAnchor とまったく同じ）。
			href := html.UnescapeString(strings.TrimSpace(rest[loc[4]:loc[5]]))
			if _, n, ok := readcgiPostNumber(href); ok {
				return n
			}
			// ジャンプリンクではない：renderAnchor は内側テキスト
			// （グループ3）をプレーンテキストとして出すため、リンクの中に
			// 書かれたアンカーも数える。
			if n := firstPlainAnchor(rest[loc[6]:loc[7]]); n > 0 {
				return n
			}
		}
		rest = rest[loc[1]:]
	}
	return 0
}

// BuildTree はレスを返信ツリーに並べる。行きがけ順に
// 平坦化している：レスの後にはその返信（レス番号順）が続き、
// ルートはレス番号順に現れる。全レスがちょうど1回ずつ現れる。
//
// レスの親はその最初の >> アンカー。ただし飛び先がスレ内に
// 実在する、それより前のレスのときだけである。自己参照、前方参照、
// 存在しない番号へのアンカーは、そのレスをルートに置く。親は常に
// 子より前に来るため、結果は構造上フォレストになる：テキスト内の
// アンカー循環（A が B を引用、B が A を引用）はループを作れない —
// ペアのうち前の方のレスがそのままルートに残るだけ。出力は
// レスの集合だけに依存し、入力順には依存しない。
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
			continue // 番号が重複している：最初のコピーが勝つ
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
