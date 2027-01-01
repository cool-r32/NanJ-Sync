package dat

import (
	"errors"
	"html"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"
)

const (
	// MaxSearchQueryRunes は検索クエリ（前後空白除去後）の最大文字数。
	MaxSearchQueryRunes = 200
	// MaxSearchQueryTerms は検索クエリの最大キーワード数。
	MaxSearchQueryTerms = 8
	// DefaultSearchMaxExcerptsPerThread は 1 スレッドあたりの抜粋表示上限件数。
	DefaultSearchMaxExcerptsPerThread = 3

	snippetBeforeRunes   = 40
	snippetAfterRunes    = 80
	snippetFallbackRunes = 100
)

var (
	// ErrSearchQueryTooLong は検索クエリが MaxSearchQueryRunes を超えた場合のエラー。
	ErrSearchQueryTooLong = errors.New("dat: search query exceeds maximum length")
	// ErrSearchTooManyTerms は検索キーワード数が MaxSearchQueryTerms を超えた場合のエラー。
	ErrSearchTooManyTerms = errors.New("dat: search query exceeds maximum terms")
)

// PostSearchExcerpt は検索結果の 1 レス抜粋を表す。
type PostSearchExcerpt struct {
	Number      int
	Author      string
	AuthorHTML  string
	DateMain    string
	SnippetHTML string
}

// ThreadSearchMatch は 1 スレッド分の検索結果を表す。
type ThreadSearchMatch struct {
	Matched      bool
	Title        string
	TitleHTML    string
	TitleOnly    bool
	PostHitCount int
	Excerpts     []PostSearchExcerpt
}

type byteSpan struct {
	start int
	end   int
}

func isSearchSpace(r rune) bool {
	return unicode.IsSpace(r)
}

// ParseSearchQuery は検索クエリ文字列をトリム・検証し、正規化かつ重複除去済みの
// キーワード一覧を返す。空または空白のみの場合は ("", nil, nil) を返す。
func ParseSearchQuery(raw string) (string, []string, error) {
	trimmed := strings.TrimFunc(raw, isSearchSpace)
	if trimmed == "" {
		return "", nil, nil
	}
	if utf8.RuneCountInString(trimmed) > MaxSearchQueryRunes {
		return trimmed, nil, ErrSearchQueryTooLong
	}
	tokens := strings.FieldsFunc(trimmed, isSearchSpace)
	if len(tokens) > MaxSearchQueryTerms {
		return trimmed, nil, ErrSearchTooManyTerms
	}
	terms := make([]string, 0, len(tokens))
	seen := make(map[string]bool, len(tokens))
	for _, tok := range tokens {
		folded := FoldSearchString(tok)
		if folded == "" || seen[folded] {
			continue
		}
		seen[folded] = true
		terms = append(terms, folded)
	}
	if len(terms) == 0 {
		return "", nil, nil
	}
	return trimmed, terms, nil
}

// FoldSearchString は width.Fold と小文字化を適用して検索比較用の文字列へ正規化する。
// ASCII 大小文字、全角半角 ASCII、半角／全角カタカナ（濁点・半濁点結合を含む）を同一視する。
func FoldSearchString(s string) string {
	folded, _, _ := foldWithOffsets(s)
	return folded
}

// composeKatakanaMark は半角/全角カナの基底文字と濁点・半濁点記号を 1 ルーンに合成する。
// width.Fold は ｶﾞ を「カ＋濁点」の 2 文字へ展開するだけで合成しないためここで吸収する。
func composeKatakanaMark(base, mark rune) (rune, bool) {
	switch mark {
	case '\uFF9E', '\u3099':
		switch base {
		case 'カ', 'キ', 'ク', 'ケ', 'コ',
			'サ', 'シ', 'ス', 'セ', 'ソ',
			'タ', 'チ', 'ツ', 'テ', 'ト',
			'ハ', 'ヒ', 'フ', 'ヘ', 'ホ':
			return base + 1, true
		case 'ウ':
			return 'ヴ', true
		case 'ワ':
			return 'ヷ', true
		case 'ヰ':
			return 'ヸ', true
		case 'ヱ':
			return 'ヹ', true
		case 'ヲ':
			return 'ヺ', true
		}
	case '\uFF9F', '\u309A':
		switch base {
		case 'ハ', 'ヒ', 'フ', 'ヘ', 'ホ':
			return base + 2, true
		}
	}
	return 0, false
}

// foldWithOffsets は正規化後の各バイト位置が元文字列のどのバイト区間 [start, end)
// に由来するかを示す対応表とともに正規化文字列を返す。
// 半角カタカナ＋半角濁点/半濁点（例: ｶﾞ → ガ）は 2 ルーンを 1 単位として扱う。
func foldWithOffsets(orig string) (string, []int, []int) {
	if orig == "" {
		return "", nil, nil
	}
	var b strings.Builder
	b.Grow(len(orig))
	origStart := make([]int, 0, len(orig))
	origEnd := make([]int, 0, len(orig))

	for i := 0; i < len(orig); {
		_, w1 := utf8.DecodeRuneInString(orig[i:])
		unitEnd := i + w1
		unitFolded := width.Fold.String(orig[i:unitEnd])

		if unitEnd < len(orig) {
			r2, w2 := utf8.DecodeRuneInString(orig[unitEnd:])
			if r2 == '\uFF9E' || r2 == '\uFF9F' || r2 == '\u3099' || r2 == '\u309A' {
				if base, bw := utf8.DecodeRuneInString(unitFolded); bw == len(unitFolded) {
					if composed, ok := composeKatakanaMark(base, r2); ok {
						unitEnd += w2
						unitFolded = string(composed)
					}
				}
			}
		}
		unitFolded = strings.ToLower(unitFolded)
		b.WriteString(unitFolded)
		for k := 0; k < len(unitFolded); k++ {
			origStart = append(origStart, i)
			origEnd = append(origEnd, unitEnd)
		}
		i = unitEnd
	}
	return b.String(), origStart, origEnd
}

func findMatchSpans(orig string, terms []string) []byteSpan {
	if orig == "" || len(terms) == 0 {
		return nil
	}
	folded, origStart, origEnd := foldWithOffsets(orig)
	if folded == "" {
		return nil
	}
	var spans []byteSpan
	for _, term := range terms {
		if term == "" {
			continue
		}
		offset := 0
		for offset <= len(folded)-len(term) {
			idx := strings.Index(folded[offset:], term)
			if idx < 0 {
				break
			}
			mStart := offset + idx
			mEnd := mStart + len(term)
			if mEnd <= len(origEnd) {
				spans = append(spans, byteSpan{
					start: origStart[mStart],
					end:   origEnd[mEnd-1],
				})
			}
			// 次の検索は先頭 1 ルーン分進めて重なる一致も拾う。
			_, step := utf8.DecodeRuneInString(folded[mStart:])
			if step <= 0 {
				step = 1
			}
			offset = mStart + step
		}
	}
	return mergeSpans(spans)
}

func mergeSpans(spans []byteSpan) []byteSpan {
	if len(spans) <= 1 {
		return spans
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end < spans[j].end
	})
	merged := spans[:1]
	for _, sp := range spans[1:] {
		last := &merged[len(merged)-1]
		if sp.start <= last.end {
			if sp.end > last.end {
				last.end = sp.end
			}
			continue
		}
		merged = append(merged, sp)
	}
	return merged
}

func renderSpansHTML(orig string, spans []byteSpan) string {
	if len(spans) == 0 {
		return html.EscapeString(orig)
	}
	var out strings.Builder
	out.Grow(len(orig) + len(spans)*13)
	pos := 0
	for _, sp := range spans {
		if sp.start > pos {
			out.WriteString(html.EscapeString(orig[pos:sp.start]))
		}
		out.WriteString("<mark>")
		out.WriteString(html.EscapeString(orig[sp.start:sp.end]))
		out.WriteString("</mark>")
		pos = sp.end
	}
	if pos < len(orig) {
		out.WriteString(html.EscapeString(orig[pos:]))
	}
	return out.String()
}

// HighlightSearchHTML は orig を HTML エスケープしたうえで、正規化後キーワードに
// 一致する元文字列の区間だけを <mark>...</mark> で囲んで返す。
func HighlightSearchHTML(orig string, terms []string) string {
	if orig == "" {
		return ""
	}
	return renderSpansHTML(orig, findMatchSpans(orig, terms))
}

// CollapseSearchWhitespace は改行・タブ・全角空白を含む連続空白を単一の半角空白へ畳み、
// 前後の空白を除去する。
func CollapseSearchWhitespace(s string) string {
	if s == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(s))
	inSpace := false
	wroteAny := false
	for _, r := range s {
		if isSearchSpace(r) {
			inSpace = wroteAny
			continue
		}
		if inSpace {
			out.WriteByte(' ')
			inSpace = false
		}
		out.WriteRune(r)
		wroteAny = true
	}
	return out.String()
}

// BuildSearchSnippetHTML はプレーン本文を整形し、最初の一致位置の前後（前 40 文字・後ろ 80 文字）
// を切り出して HTML エスケープと <mark> 強調を施す。本文に一致が無い場合は先頭 100 文字を抜粋する。
func BuildSearchSnippetHTML(plainBody string, terms []string) string {
	collapsed := CollapseSearchWhitespace(plainBody)
	if collapsed == "" {
		return ""
	}
	runeOffsets := make([]int, 0, utf8.RuneCountInString(collapsed)+1)
	for i := range collapsed {
		runeOffsets = append(runeOffsets, i)
	}
	runeOffsets = append(runeOffsets, len(collapsed))
	totalRunes := len(runeOffsets) - 1
	spans := findMatchSpans(collapsed, terms)

	winStart := 0
	winEnd := totalRunes
	if len(spans) > 0 {
		firstStartRune := utf8.RuneCountInString(collapsed[:spans[0].start])
		firstEndRune := utf8.RuneCountInString(collapsed[:spans[0].end])
		winStart = firstStartRune - snippetBeforeRunes
		if winStart < 0 {
			winStart = 0
		}
		winEnd = firstEndRune + snippetAfterRunes
		if winEnd > totalRunes {
			winEnd = totalRunes
		}
	} else if winEnd > snippetFallbackRunes {
		winEnd = snippetFallbackRunes
	}

	byteStart := runeOffsets[winStart]
	byteEnd := runeOffsets[winEnd]
	sub := collapsed[byteStart:byteEnd]

	var subSpans []byteSpan
	for _, sp := range spans {
		if sp.end <= byteStart || sp.start >= byteEnd {
			continue
		}
		s := sp.start
		if s < byteStart {
			s = byteStart
		}
		e := sp.end
		if e > byteEnd {
			e = byteEnd
		}
		subSpans = append(subSpans, byteSpan{start: s - byteStart, end: e - byteStart})
	}

	var out strings.Builder
	if winStart > 0 {
		out.WriteString("…")
	}
	out.WriteString(renderSpansHTML(sub, subSpans))
	if winEnd < totalRunes {
		out.WriteString("…")
	}
	return out.String()
}

// SearchAuthorText は検索対象かつ抜粋表示用のプレーンな名前欄文字列を返す。
// 装飾タグを除去した名前部分（NameKey）とトリップ部分（TripKey）を連結する。
func SearchAuthorText(rawName string) string {
	name := NameKey(rawName)
	trip := TripKey(rawName)
	switch {
	case name != "" && trip != "":
		return name + " " + trip
	case trip != "":
		return trip
	case name != "":
		return name
	default:
		return plainNameText(rawName)
	}
}

// SearchThread は 1 スレッド分のレスを AND 条件で検査し、最大 maxExcerpts 件の抜粋を返す。
// 各レスは全キーワードが「スレタイ・名前欄・本文」の和集合に含まれ、かつ少なくとも 1 語が
// そのレス自身の名前欄または本文に含まれる場合にヒットとする。
// 個別レスが 0 件でもスレタイ単体で全キーワードを満たし #res1 が非 NG の場合は TitleOnly で 1 件返す。
func SearchThread(thread *Thread, fallbackTitle string, terms []string, isHidden func(Post) bool, maxExcerpts int) ThreadSearchMatch {
	if thread == nil || len(terms) == 0 {
		return ThreadSearchMatch{}
	}
	if maxExcerpts <= 0 {
		maxExcerpts = DefaultSearchMaxExcerptsPerThread
	}

	title := strings.TrimSpace(thread.Title)
	if title == "" {
		title = strings.TrimSpace(fallbackTitle)
	}
	foldedTitle := FoldSearchString(title)
	titleHas := make([]bool, len(terms))
	allInTitle := true
	for i, term := range terms {
		if strings.Contains(foldedTitle, term) {
			titleHas[i] = true
		} else {
			allInTitle = false
		}
	}

	result := ThreadSearchMatch{
		Title:     title,
		TitleHTML: HighlightSearchHTML(title, terms),
	}

	var firstPost *Post
	for i := range thread.Posts {
		post := thread.Posts[i]
		if firstPost == nil && (post.Number == 1 || i == 0) {
			pCopy := post
			firstPost = &pCopy
		} else if post.Number == 1 && firstPost.Number != 1 {
			pCopy := post
			firstPost = &pCopy
		}
		if isHidden != nil && isHidden(post) {
			continue
		}
		author := SearchAuthorText(post.Name)
		plainBody := PlainBodyText(post.Body)
		foldedAuthor := FoldSearchString(author)
		foldedBody := FoldSearchString(plainBody)

		allMatched := true
		matchedPostField := false
		for ti, term := range terms {
			inPost := strings.Contains(foldedAuthor, term) || strings.Contains(foldedBody, term)
			if inPost {
				matchedPostField = true
			} else if !titleHas[ti] {
				allMatched = false
				break
			}
		}
		if !allMatched || !matchedPostField {
			continue
		}

		result.Matched = true
		result.PostHitCount++
		if len(result.Excerpts) < maxExcerpts {
			result.Excerpts = append(result.Excerpts, PostSearchExcerpt{
				Number:      post.Number,
				Author:      author,
				AuthorHTML:  HighlightSearchHTML(author, terms),
				DateMain:    SplitHeader(post.Date).Main,
				SnippetHTML: BuildSearchSnippetHTML(plainBody, terms),
			})
		}
	}

	if !result.Matched && allInTitle && firstPost != nil {
		if isHidden != nil && isHidden(*firstPost) {
			return ThreadSearchMatch{}
		}
		author := SearchAuthorText(firstPost.Name)
		plainBody := PlainBodyText(firstPost.Body)
		result.Matched = true
		result.TitleOnly = true
		result.Excerpts = []PostSearchExcerpt{
			{
				Number:      firstPost.Number,
				Author:      author,
				AuthorHTML:  HighlightSearchHTML(author, terms),
				DateMain:    SplitHeader(firstPost.Date).Main,
				SnippetHTML: BuildSearchSnippetHTML(plainBody, terms),
			},
		}
	}
	return result
}
