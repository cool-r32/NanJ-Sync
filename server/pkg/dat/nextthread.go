package dat

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	nextThreadDatePlaceholder = "<DATE>"

	minSerialStemRunes     = 3
	minUnnumberedTo2Runes  = 6
	minDateStemRunes       = 6
	minExactSameTitleRunes = 8
	maxNextDateDeltaDays   = 14

	minResidentCount  = 20
	residentLeadRatio = 2
)

// NextThreadCandidate は一致した次スレ候補 1 件を表す。
type NextThreadCandidate struct {
	Key         string
	URL         string
	Title       string
	Count       int64
	CreatedUnix int64
	Tier        int // 1: 連番遷移, 2: 日付進行, 3: 8文字以上の完全同名継続
}

var (
	noiseCopyTagRe   = regexp.MustCompile(`(?:\[|\(|【)(?:無断転載禁止|転載禁止)(?:\]|\)|】)`)
	noiseCopyrightRe = regexp.MustCompile(`(?:\(c\)|©)\s*(?:2ch\.net|5ch\.net|5ch\.io|bbspink\.com)`)
	noiseWatchoiRe   = regexp.MustCompile(`(?:【|\[|\()(?:ワッチョイ|ﾜｯﾁｮｲ)[^】\]\)]*(?:】|\]|\))`)
	noiseIPDonguriRe = regexp.MustCompile(`(?:【|\[)(?:ip(?:有|無|あり|なし)|どんぐり)(?:】|\])`)

	multiSpaceRe      = regexp.MustCompile(`\s+`)
	trimEdgeSepRunes  = " \t\r\n-–—―・/|:"
	fullDatePatternRe = regexp.MustCompile(`(\d{4})[/\-年](\d{1,2})[/\-月](\d{1,2})日?(?:\s*\([日月火水木金土]\))?`)
	mdDatePatternRe   = regexp.MustCompile(`(\d{1,2})[/月](\d{1,2})日?(?:\s*\([日月火水木金土]\))?`)

	serialPrefixRe   = regexp.MustCompile(`(?:part\.?|パート|vol\.?|ver\.?|その|[★☆]+|#|no\.?)\s*([0-9]+)`)
	serialDaiRe      = regexp.MustCompile(`第\s*([0-9]+)\s*(?:回|幕|弾|話|章|スレ|部|巻|集|節|戦|夜|陣|期|報)?`)
	serialSureRe     = regexp.MustCompile(`スレ\s*([0-9]+)`)
	serialSuffixRe   = regexp.MustCompile(`([0-9]+)\s*(?:スレ目|代目|周目|巡目|回戦|日目|冊目|本目|枚目|匹目|人目|杯目|発目)`)
	serialBracketEnd = regexp.MustCompile(`(?:\[([0-9]+)\]|\(([0-9]+)\))\s*$`)
	serialBareEndRe  = regexp.MustCompile(`([0-9]+)\s*$`)
)

// NormalizeTitleForNextMatch は次スレ照合用にスレタイトルを正規化する。
// 全角英数字・記号の半角化、英字小文字化、空白畳み込み、著作権・ワッチョイ等の
// 定型技術ノイズ除去のみを行い、トピックを表す一般の隅付き括弧は残す。
func NormalizeTitleForNextMatch(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			hr := r - 0xFEE0
			if hr >= 'A' && hr <= 'Z' {
				hr += 'a' - 'A'
			}
			b.WriteRune(hr)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		case r == '\u3000' || r == '\t' || r == '\r' || r == '\n':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	s := b.String()
	s = noiseCopyTagRe.ReplaceAllString(s, " ")
	s = noiseCopyrightRe.ReplaceAllString(s, " ")
	s = noiseWatchoiRe.ReplaceAllString(s, " ")
	s = noiseIPDonguriRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
}

// SubjectKeyCreatedUnix は subject.txt のスレキー（9〜11 桁の正整数）を Unix 秒として返す。
func SubjectKeyCreatedUnix(key string) (int64, bool) {
	k := strings.TrimSpace(key)
	if !isAllDigits(k) || len(k) < 9 || len(k) > 11 {
		return 0, false
	}
	sec, err := strconv.ParseInt(k, 10, 64)
	if err != nil || sec <= 0 {
		return 0, false
	}
	return sec, true
}

// NextThreadCreatedUnix は 5ch 系・したらばのスレ URL からスレ立て時刻（Unix 秒）を返す。
func NextThreadCreatedUnix(threadURL string) (int64, bool) {
	trimmed := strings.TrimSpace(threadURL)
	if sloc, ok := ParseShitarabaURL(trimmed); ok {
		return SubjectKeyCreatedUnix(sloc.Key)
	}
	if loc, ok := ParseThreadURL(trimmed); ok {
		return SubjectKeyCreatedUnix(loc.Key)
	}
	return 0, false
}

type nextTitleInfo struct {
	norm           string
	stem           string
	hasSerial      bool
	explicitMarker bool
	serial         int64
	hasDate        bool
	hasYear        bool
	dateMonth      int
	dateDays       int64
	dateStem       string
	dateStemClean  string
}

func nonSpaceRuneCount(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

func normalizeStemText(s string) string {
	s = multiSpaceRe.ReplaceAllString(s, " ")
	return strings.Trim(s, trimEdgeSepRunes)
}

func isValidCalendarDate(year, month, day int) bool {
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return false
	}
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	return t.Year() == year && int(t.Month()) == month && t.Day() == day
}

func utcEpochDay(year, month, day int) int64 {
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC).Unix() / 86400
}

type dateMatch struct {
	start   int
	end     int
	hasYear bool
	month   int
	days    int64
}

func extractRightmostDate(norm string, refUnix int64) (dateMatch, bool) {
	var best dateMatch
	found := false

	for _, m := range fullDatePatternRe.FindAllStringSubmatchIndex(norm, -1) {
		if m[1] < len(norm) {
			next, _ := utf8.DecodeRuneInString(norm[m[1]:])
			if next >= '0' && next <= '9' {
				continue
			}
		}
		y, err1 := strconv.Atoi(norm[m[2]:m[3]])
		mo, err2 := strconv.Atoi(norm[m[4]:m[5]])
		d, err3 := strconv.Atoi(norm[m[6]:m[7]])
		if err1 != nil || err2 != nil || err3 != nil || !isValidCalendarDate(y, mo, d) {
			continue
		}
		if !found || m[0] >= best.start {
			best = dateMatch{
				start:   m[0],
				end:     m[1],
				hasYear: true,
				month:   mo,
				days:    utcEpochDay(y, mo, d),
			}
			found = true
		}
	}

	for _, m := range mdDatePatternRe.FindAllStringSubmatchIndex(norm, -1) {
		// YYYY/M/D の一部や数値連結トークン（例: 1/100, 1/2/3）への部分一致を避ける。
		if m[0] > 0 {
			prev, _ := utf8.DecodeLastRuneInString(norm[:m[0]])
			if (prev >= '0' && prev <= '9') || prev == '/' || prev == '-' || prev == '年' {
				continue
			}
		}
		if m[1] < len(norm) {
			next, _ := utf8.DecodeRuneInString(norm[m[1]:])
			if (next >= '0' && next <= '9') || next == '/' {
				continue
			}
		}
		mo, err1 := strconv.Atoi(norm[m[2]:m[3]])
		d, err2 := strconv.Atoi(norm[m[4]:m[5]])
		if err1 != nil || err2 != nil || mo < 1 || mo > 12 || d < 1 || d > 31 {
			continue
		}
		year := 2024
		if mo != 2 || d != 29 {
			year = 2026
		}
		hasYear := false
		if refUnix > 0 {
			ref := time.Unix(refUnix, 0).In(time.Local)
			baseYear := ref.Year()
			var bestDiff int64 = -1
			for _, candY := range []int{baseYear - 1, baseYear, baseYear + 1} {
				if !isValidCalendarDate(candY, mo, d) {
					continue
				}
				ct := time.Date(candY, time.Month(mo), d, 0, 0, 0, 0, time.Local)
				diff := ct.Unix() - refUnix
				if diff < 0 {
					diff = -diff
				}
				if bestDiff < 0 || diff < bestDiff {
					bestDiff = diff
					year = candY
					hasYear = true
				}
			}
		}
		if !isValidCalendarDate(year, mo, d) {
			continue
		}
		// fullDate の範囲内なら fullDate を優先する。
		if found && best.hasYear && m[0] >= best.start && m[1] <= best.end {
			continue
		}
		if !found || m[0] > best.start {
			best = dateMatch{
				start:   m[0],
				end:     m[1],
				hasYear: hasYear,
				month:   mo,
				days:    utcEpochDay(year, mo, d),
			}
			found = true
		}
	}

	return best, found
}

type serialMatch struct {
	removeStart int
	removeEnd   int
	tokenStart  int
	num         int64
	explicit    bool
}

func overlapsSpan(aStart, aEnd, bStart, bEnd int) bool {
	return aStart < bEnd && bStart < aEnd
}

func extractRightmostSerial(norm string, hasDate bool, dateStart, dateEnd int) (serialMatch, bool) {
	var best serialMatch
	found := false
	consider := func(cand serialMatch) {
		if hasDate && overlapsSpan(cand.removeStart, cand.removeEnd, dateStart, dateEnd) {
			return
		}
		if !found || cand.tokenStart > best.tokenStart || (cand.tokenStart == best.tokenStart && cand.removeEnd > best.removeEnd) {
			best = cand
			found = true
		}
	}

	for _, m := range serialPrefixRe.FindAllStringSubmatchIndex(norm, -1) {
		// 英単語の途中（例: apart 2, server 1, piano 2, revol 1）の誤認識を防ぐ。
		if m[0] > 0 {
			first, _ := utf8.DecodeRuneInString(norm[m[0]:])
			if first >= 'a' && first <= 'z' {
				prev, _ := utf8.DecodeLastRuneInString(norm[:m[0]])
				if prev >= 'a' && prev <= 'z' {
					continue
				}
			}
		}
		if m[1] < len(norm) {
			next, _ := utf8.DecodeRuneInString(norm[m[1]:])
			if next == '年' || next == '代' {
				continue
			}
		}
		n, err := strconv.ParseInt(norm[m[2]:m[3]], 10, 64)
		if err != nil || n < 1 {
			continue
		}
		consider(serialMatch{removeStart: m[0], removeEnd: m[1], tokenStart: m[0], num: n, explicit: true})
	}
	for _, m := range serialDaiRe.FindAllStringSubmatchIndex(norm, -1) {
		n, err := strconv.ParseInt(norm[m[2]:m[3]], 10, 64)
		if err != nil || n < 1 {
			continue
		}
		consider(serialMatch{removeStart: m[0], removeEnd: m[1], tokenStart: m[0], num: n, explicit: true})
	}
	for _, m := range serialSureRe.FindAllStringSubmatchIndex(norm, -1) {
		// stem に「スレ」を残し、後ろの空白＋数字だけを取り除く。
		// 4桁西暦年（例: ○○スレ 2026年ニュース）や年齢層（例: ○○スレ 50代）は除外する。
		numStart := m[0] + len("スレ")
		numStr := norm[m[2]:m[3]]
		n, err := strconv.ParseInt(numStr, 10, 64)
		if err != nil || n < 1 {
			continue
		}
		if len(numStr) == 4 && n >= 1990 && n <= 2099 {
			continue
		}
		if m[1] < len(norm) {
			next, _ := utf8.DecodeRuneInString(norm[m[1]:])
			if next == '年' || next == '代' {
				continue
			}
		}
		consider(serialMatch{removeStart: numStart, removeEnd: m[1], tokenStart: m[2], num: n, explicit: true})
	}
	for _, m := range serialSuffixRe.FindAllStringSubmatchIndex(norm, -1) {
		n, err := strconv.ParseInt(norm[m[2]:m[3]], 10, 64)
		if err != nil || n < 1 {
			continue
		}
		consider(serialMatch{removeStart: m[0], removeEnd: m[1], tokenStart: m[0], num: n, explicit: true})
	}
	if m := serialBracketEnd.FindStringSubmatchIndex(norm); m != nil {
		numStr := ""
		if m[2] >= 0 {
			numStr = norm[m[2]:m[3]]
		} else if m[4] >= 0 {
			numStr = norm[m[4]:m[5]]
		}
		if n, err := strconv.ParseInt(numStr, 10, 64); err == nil && n >= 1 {
			consider(serialMatch{removeStart: m[0], removeEnd: m[1], tokenStart: m[0], num: n, explicit: true})
		}
	}

	if found {
		return best, true
	}

	// 末尾裸数字の厳格ガード: 日付の一部・区切り記号直後・英字ブランド直後・4桁西暦を弾く。
	if m := serialBareEndRe.FindStringSubmatchIndex(norm); m != nil {
		numStart, numEnd := m[2], m[3]
		if hasDate && overlapsSpan(numStart, numEnd, dateStart, dateEnd) {
			return serialMatch{}, false
		}
		numStr := norm[numStart:numEnd]
		n, err := strconv.ParseInt(numStr, 10, 64)
		if err != nil || n < 1 {
			return serialMatch{}, false
		}
		if len(numStr) == 4 && n >= 1990 && n <= 2099 {
			return serialMatch{}, false
		}
		prefix := norm[:numStart]
		if prefix != "" {
			lastRaw, _ := utf8.DecodeLastRuneInString(prefix)
			if lastRaw == '/' || lastRaw == '-' || lastRaw == '.' || lastRaw == ':' || lastRaw == '年' || lastRaw == '月' {
				return serialMatch{}, false
			}
			trimmedPrefix := strings.TrimSpace(prefix)
			if trimmedPrefix != "" {
				lastNonSpace, _ := utf8.DecodeLastRuneInString(trimmedPrefix)
				if lastNonSpace >= 'a' && lastNonSpace <= 'z' {
					return serialMatch{}, false
				}
			}
		}
		return serialMatch{removeStart: numStart, removeEnd: m[1], tokenStart: numStart, num: n, explicit: false}, true
	}
	return serialMatch{}, false
}

func parseNextTitleStructure(raw string, refUnix int64) nextTitleInfo {
	norm := NormalizeTitleForNextMatch(raw)
	info := nextTitleInfo{norm: norm, stem: norm}
	if norm == "" {
		return info
	}

	dm, hasDate := extractRightmostDate(norm, refUnix)
	if hasDate {
		info.hasDate = true
		info.hasYear = dm.hasYear
		info.dateMonth = dm.month
		info.dateDays = dm.days
	}

	sm, hasSerial := extractRightmostSerial(norm, hasDate, dm.start, dm.end)
	if hasSerial {
		info.hasSerial = true
		info.explicitMarker = sm.explicit
		info.serial = sm.num
		info.stem = normalizeStemText(norm[:sm.removeStart] + " " + norm[sm.removeEnd:])
	}

	if hasDate {
		if hasSerial {
			if sm.removeEnd <= dm.start {
				replaced := norm[:sm.removeStart] + " " + norm[sm.removeEnd:dm.start] + " " + nextThreadDatePlaceholder + " " + norm[dm.end:]
				info.dateStem = normalizeStemText(replaced)
				info.dateStemClean = normalizeStemText(norm[:sm.removeStart] + " " + norm[sm.removeEnd:dm.start] + " " + norm[dm.end:])
			} else {
				replaced := norm[:dm.start] + " " + nextThreadDatePlaceholder + " " + norm[dm.end:sm.removeStart] + " " + norm[sm.removeEnd:]
				info.dateStem = normalizeStemText(replaced)
				info.dateStemClean = normalizeStemText(norm[:dm.start] + " " + norm[dm.end:sm.removeStart] + " " + norm[sm.removeEnd:])
			}
		} else {
			info.dateStem = normalizeStemText(norm[:dm.start] + " " + nextThreadDatePlaceholder + " " + norm[dm.end:])
			info.dateStemClean = normalizeStemText(norm[:dm.start] + " " + norm[dm.end:])
		}
	}
	return info
}

func matchNextTitleTier(src nextTitleInfo, srcHasUnix bool, cand nextTitleInfo, candHasUnix bool, createdAfter bool) int {
	// タイムスタンプが存在する場合は作成時刻順（cand > src）を必須とする。
	if srcHasUnix && candHasUnix && !createdAfter {
		return 0
	}
	hasOrder := srcHasUnix && candHasUnix && createdAfter

	// Tier 1: 明示連番の +1 遷移、または無印 6 文字以上からの明示マーカー付き 2 遷移。
	// 日付入りスレで連番がリセットされるケース（12/31 ★3 -> 1/1 ★1）は Tier 2 へ通す。
	if src.hasSerial && src.serial >= 1 {
		if cand.hasSerial && cand.serial == src.serial+1 && cand.stem == src.stem && nonSpaceRuneCount(src.stem) >= minSerialStemRunes {
			return 1
		}
		if !src.hasDate || !cand.hasDate {
			return 0
		}
	}
	if !src.hasSerial && !src.hasDate && cand.hasSerial && cand.explicitMarker && cand.serial == 2 && cand.stem == src.stem && nonSpaceRuneCount(src.stem) >= minUnnumberedTo2Runes {
		if hasOrder {
			return 1
		}
	}

	// タイムスタンプが無い特殊 URL は明示連番 N -> N+1 以外を許可しない。
	if !hasOrder {
		return 0
	}

	// Tier 2: 日付入りスレの日付進行遷移（1〜14 日後、DateStem 完全一致、6 文字以上）。
	if src.hasDate && cand.hasDate && src.dateStem == cand.dateStem && nonSpaceRuneCount(src.dateStemClean) >= minDateStemRunes {
		if !cand.hasSerial || cand.serial == 1 {
			delta := cand.dateDays - src.dateDays
			if !src.hasYear && !cand.hasYear && src.dateMonth == 12 && cand.dateMonth == 1 && delta < 0 {
				delta += 365
			}
			if delta >= 1 && delta <= maxNextDateDeltaDays {
				return 2
			}
		}
	}

	// Tier 3: 連番も日付も持たない完全同名スレ（8 文字以上、作成時刻順）。
	if !src.hasSerial && !src.hasDate && !cand.hasSerial && !cand.hasDate && src.norm == cand.norm && nonSpaceRuneCount(src.norm) >= minExactSameTitleRunes {
		return 3
	}

	return 0
}

// FindNextThread は同一板の subject.txt 一覧から元スレに最も適合する次スレ候補を 1 件返す。
// excludeIdents は自己・探索済み・循環防止用の CanonicalThreadIdentity 集合。
func FindNextThread(
	sourceURL string,
	sourceTitle string,
	subjects []SubjectThread,
	buildURL func(key string) (string, bool),
	excludeIdents map[string]bool,
) (NextThreadCandidate, bool) {
	if buildURL == nil || len(subjects) == 0 {
		return NextThreadCandidate{}, false
	}
	srcIdent := CanonicalThreadIdentity(sourceURL)
	srcUnix, srcHasUnix := NextThreadCreatedUnix(sourceURL)
	srcInfo := parseNextTitleStructure(sourceTitle, srcUnix)
	if srcInfo.norm == "" {
		return NextThreadCandidate{}, false
	}

	bestTier := 0
	var matched []NextThreadCandidate
	for _, sub := range subjects {
		candURL, ok := buildURL(sub.Key)
		if !ok {
			continue
		}
		candIdent := CanonicalThreadIdentity(candURL)
		if candIdent == srcIdent || excludeIdents[candIdent] {
			continue
		}
		candUnix, candHasUnix := SubjectKeyCreatedUnix(sub.Key)
		candInfo := parseNextTitleStructure(sub.Title, candUnix)
		if candInfo.norm == "" {
			continue
		}
		tier := matchNextTitleTier(srcInfo, srcHasUnix, candInfo, candHasUnix, candUnix > srcUnix)
		if tier == 0 {
			continue
		}
		if bestTier == 0 || tier < bestTier {
			bestTier = tier
			matched = matched[:0]
		}
		if tier == bestTier {
			matched = append(matched, NextThreadCandidate{
				Key:         sub.Key,
				URL:         candURL,
				Title:       sub.Title,
				Count:       sub.Count,
				CreatedUnix: candUnix,
				Tier:        tier,
			})
		}
	}

	if len(matched) == 0 {
		return NextThreadCandidate{}, false
	}
	if len(matched) == 1 {
		return matched[0], true
	}

	// Tier 3（完全同名）で最古の候補が既に 1000 到達している場合は世代順の連鎖を優先する。
	if bestTier == 3 {
		earliest := matched[0]
		for _, c := range matched[1:] {
			if c.CreatedUnix < earliest.CreatedUnix || (c.CreatedUnix == earliest.CreatedUnix && c.Key < earliest.Key) {
				earliest = c
			}
		}
		if earliest.Count >= 1000 {
			return earliest, true
		}
	}

	// 同一ティアに複数候補がある場合: 1000未満の現行候補を優先しつつ、
	// 住民定着（最大レス数 >= 20 かつ 2位の 2倍以上）なら最多レス、僅差なら先立てを 1 件選ぶ。
	var live []NextThreadCandidate
	for _, c := range matched {
		if c.Count < 1000 {
			live = append(live, c)
		}
	}
	pool := matched
	if len(live) > 0 {
		pool = live
	}
	if len(pool) == 1 {
		return pool[0], true
	}

	topIdx := 0
	for i := 1; i < len(pool); i++ {
		if pool[i].Count > pool[topIdx].Count ||
			(pool[i].Count == pool[topIdx].Count && pool[i].CreatedUnix < pool[topIdx].CreatedUnix) {
			topIdx = i
		}
	}
	secondCount := int64(-1)
	for i := range pool {
		if i == topIdx {
			continue
		}
		if pool[i].Count > secondCount {
			secondCount = pool[i].Count
		}
	}
	if pool[topIdx].Count >= minResidentCount && (secondCount <= 0 || pool[topIdx].Count >= secondCount*residentLeadRatio) {
		return pool[topIdx], true
	}

	earliest := pool[0]
	for _, c := range pool[1:] {
		if c.CreatedUnix < earliest.CreatedUnix ||
			(c.CreatedUnix == earliest.CreatedUnix && c.Count > earliest.Count) ||
			(c.CreatedUnix == earliest.CreatedUnix && c.Count == earliest.Count && c.Key < earliest.Key) {
			earliest = c
		}
	}
	return earliest, true
}
