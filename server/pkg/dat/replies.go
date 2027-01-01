package dat

import (
	"html"
	neturl "net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
)

// MaxAnchorRangeSpan は範囲アンカー（例: >>21-30）1 トークンで展開する
// 最大件数。>>1-1000 のような全レス指定による誤検出を防ぐ。
const MaxAnchorRangeSpan = 10

// MaxFallbackPostScan は投稿前のキャッシュ最終レス番号が不明な場合に、
// 投稿直後再取得の DAT 末尾から走査する最大件数。
const MaxFallbackPostScan = 30

var (
	replyAnchorListPattern = regexp.MustCompile(`>>[ \t]*(\d+(?:[ \t]*[-,][ \t]*\d+)*)`)
	datHRPattern           = regexp.MustCompile(`(?i)<hr\b`)
	datLeadingSSSPPattern  = regexp.MustCompile(`(?i)^\s*<img\s[^>]*src="sssp://[^"]*"[^>]*>\s*(?:<br\s*/?>)?`)
)

// CanonicalThreadIdentity は板移転や 5ch ドメイン揺れ（.5ch.net / .5ch.io 等）
// をまたいで同一スレを照合するための正規化識別キーを返す。
func CanonicalThreadIdentity(threadURL string) string {
	trimmed := strings.TrimSpace(threadURL)
	if sloc, ok := ParseShitarabaURL(trimmed); ok {
		return "jbbs:" + strings.ToLower(sloc.Host) + "/" + sloc.Category + "/" + sloc.Board + "/" + sloc.Key
	}
	if loc, ok := ParseThreadURL(trimmed); ok {
		if Is5chHost(loc.Host) {
			return "5ch:" + loc.Board + "/" + loc.Key
		}
		return "bbs:" + strings.ToLower(loc.Host) + "/" + loc.Board + "/" + loc.Key
	}
	return trimmed
}

// ThreadCreatedUnix は 5ch 系のスレ URL からスレ立て時刻（Unix 秒）を返す。
// したらばや非数値キーのスレでは false を返す。
func ThreadCreatedUnix(threadURL string) (int64, bool) {
	trimmed := strings.TrimSpace(threadURL)
	if IsShitarabaURL(trimmed) {
		return 0, false
	}
	loc, ok := ParseThreadURL(trimmed)
	if !ok || !isAllDigits(loc.Key) || len(loc.Key) < 9 || len(loc.Key) > 11 {
		return 0, false
	}
	sec, err := strconv.ParseInt(loc.Key, 10, 64)
	if err != nil || sec <= 0 {
		return 0, false
	}
	return sec, true
}

// ReplyTargetsBefore は生 DAT 本文中のすべての有効アンカーから、
// postNumber より前の参照先レス番号集合（重複除去・昇順）を返す。
//
// ツリー表示の親判定（FirstAnchor）とは異なり、複数指定（>>10,25）・
// 範囲指定（>>24-26）・全角表記（＞＞２５）・同一スレの read.cgi リンク
// を本文全体から抽出する。外部 URL や別スレへのリンク内の数字は除外し、
// 範囲幅が MaxAnchorRangeSpan 以上の過大範囲も展開しない。
func ReplyTargetsBefore(body string, postNumber int, currentThreadURL string) []int {
	if postNumber <= 1 || body == "" {
		return nil
	}
	var curLoc Location
	var hasLoc bool
	var curShi ShitarabaLocation
	var hasShi bool
	if trimmed := strings.TrimSpace(currentThreadURL); trimmed != "" {
		if sloc, ok := ParseShitarabaURL(trimmed); ok {
			curShi, hasShi = sloc, true
		} else if loc, ok := ParseThreadURL(trimmed); ok {
			curLoc, hasLoc = loc, true
		}
	}

	seen := make(map[int]bool)
	add := func(n int) {
		if n >= 1 && n < postNumber {
			seen[n] = true
		}
	}

	rest := body
	for len(rest) > 0 {
		loc := markupPattern.FindStringSubmatchIndex(rest)
		if loc == nil {
			collectPlainAnchorTargets(rest, add)
			break
		}
		if loc[0] > 0 {
			collectPlainAnchorTargets(rest[:loc[0]], add)
		}
		match := rest[loc[0]:loc[1]]
		if !strings.HasPrefix(strings.ToLower(match), "<br") {
			href := ""
			if loc[2] >= 0 {
				href = html.UnescapeString(strings.TrimSpace(rest[loc[2]:loc[3]]))
			}
			inner := ""
			if loc[4] >= 0 {
				inner = rest[loc[4]:loc[5]]
			}
			if isSameThreadAnchorHref(href, curLoc, hasLoc, curShi, hasShi) {
				if _, n, ok := readcgiPostNumber(href); ok {
					add(n)
				}
				collectPlainAnchorTargets(inner, add)
			}
		}
		rest = rest[loc[1]:]
	}

	if len(seen) == 0 {
		return nil
	}
	targets := make([]int, 0, len(seen))
	for n := range seen {
		targets = append(targets, n)
	}
	sort.Ints(targets)
	return targets
}

func isSameThreadAnchorHref(href string, curLoc Location, hasLoc bool, curShi ShitarabaLocation, hasShi bool) bool {
	if href == "" {
		return false
	}
	if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
		if hasShi {
			sloc, ok := ParseShitarabaURL(href)
			return ok && isSameShitarabaLocation(sloc, curShi)
		}
		if hasLoc {
			loc, ok := ParseThreadURL(href)
			return ok && isSameThreadLocation(loc, curLoc)
		}
		_, _, ok := readcgiPostNumber(href)
		return ok
	}
	// 相対 read.cgi リンク: 現在スレが分かっている場合は板・スレキー一致を要求する。
	pathStr := href
	if u, err := neturl.Parse(href); err == nil {
		pathStr = u.Path
	}
	segments, idx, ok := readcgiSegments(pathStr)
	if !ok {
		return false
	}
	if idx >= 1 && segments[idx-1] == "bbs" && idx+3 < len(segments) {
		if hasLoc {
			return false
		}
		if hasShi {
			cat, board, key := segments[idx+1], segments[idx+2], segments[idx+3]
			return curShi.Category == cat && curShi.Board == board && curShi.Key == key
		}
		return true
	}
	board, key := segments[idx+1], segments[idx+2]
	if !isValidSegment(board) || !isValidSegment(key) {
		return false
	}
	if hasShi {
		return false
	}
	if hasLoc {
		return curLoc.Board == board && curLoc.Key == key
	}
	return true
}

func collectPlainAnchorTargets(segment string, add func(int)) {
	if segment == "" {
		return
	}
	// URL 文字列内の数字や >> を誤認しないよう先に除去する。
	stripped := urlPattern.ReplaceAllString(segment, " ")
	text := normalizeFullwidthAnchorText(html.UnescapeString(stripped))
	matches := replyAnchorListPattern.FindAllStringSubmatch(text, -1)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		for _, part := range strings.Split(m[1], ",") {
			token := strings.TrimSpace(part)
			if token == "" {
				continue
			}
			if dash := strings.IndexByte(token, '-'); dash >= 0 {
				startStr := strings.TrimSpace(token[:dash])
				endStr := strings.TrimSpace(token[dash+1:])
				if startStr == "" || endStr == "" || strings.ContainsRune(endStr, '-') {
					continue
				}
				startNum, err1 := strconv.Atoi(startStr)
				endNum, err2 := strconv.Atoi(endStr)
				if err1 != nil || err2 != nil || startNum < 1 || endNum < startNum {
					continue
				}
				// 範囲幅上限は MaxAnchorRangeSpan（例: 21-30 の 10 件まで展開）。
				if endNum-startNum >= MaxAnchorRangeSpan {
					continue
				}
				for n := startNum; n <= endNum; n++ {
					add(n)
				}
				continue
			}
			if n, err := strconv.Atoi(token); err == nil && n >= 1 {
				add(n)
			}
		}
	}
}

func normalizeFullwidthAnchorText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '＞':
			b.WriteByte('>')
		case r >= '０' && r <= '９':
			b.WriteByte(byte('0' + (r - '０')))
		case r == '，' || r == '、':
			b.WriteByte(',')
		case r == '－':
			b.WriteByte('-')
		case r == '\u3000':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// NormalizeBodyForPostMatch は送信本文を DAT 照合用に正規化する。
func NormalizeBodyForPostMatch(raw string) string {
	return normalizeMatchLines(raw)
}

func cleanDatBodyForMatch(rawDATBody string) string {
	cleaned := rawDATBody
	if loc := datHRPattern.FindStringIndex(cleaned); loc != nil {
		cleaned = cleaned[:loc[0]]
	}
	cleaned = datLeadingSSSPPattern.ReplaceAllString(cleaned, "")
	return normalizeMatchLines(PlainBodyText(cleaned))
}

func normalizeMatchLines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	start := 0
	for start < len(lines) && lines[start] == "" {
		start++
	}
	end := len(lines)
	for end > start && lines[end-1] == "" {
		end--
	}
	if start >= end {
		return ""
	}
	return strings.Join(lines[start:end], "\n")
}

func encodingRoundTripBody(s string, isShitaraba bool) string {
	var enc encoding.Encoding = japanese.ShiftJIS
	if isShitaraba {
		enc = japanese.EUCJP
	}
	encoded, _, err := transform.String(encoding.ReplaceUnsupported(enc.NewEncoder()), s)
	if err != nil {
		return ""
	}
	if isShitaraba {
		return DecodeEUCJP([]byte(encoded))
	}
	return DecodeSJIS([]byte(encoded))
}

// MatchPostedNumber は投稿直後の再取得 DAT から送信本文に一致する最新の
// レス番号を返す。見つからない場合や本文が空の場合は 0 を返す。
func MatchPostedNumber(posts []Post, postedBody string, prevCachedLast int, isShitaraba bool) int {
	want := NormalizeBodyForPostMatch(postedBody)
	if want == "" || len(posts) == 0 {
		return 0
	}
	wantFallback := normalizeMatchLines(encodingRoundTripBody(postedBody, isShitaraba))

	scanned := 0
	for i := len(posts) - 1; i >= 0; i-- {
		p := posts[i]
		if prevCachedLast > 0 {
			if p.Number <= prevCachedLast {
				break
			}
		} else if scanned >= MaxFallbackPostScan {
			break
		}
		scanned++
		got := cleanDatBodyForMatch(p.Body)
		if got == want || (wantFallback != "" && got == wantFallback) {
			return p.Number
		}
	}
	return 0
}
