package passwordpolicy

import (
	_ "embed"
	"encoding/json"
	"strings"
)

const (
	// MinLength は許可する最小パスワード文字数。
	MinLength = 12
	// MaxLength は許可する最大パスワード文字数。
	MaxLength = 128
	// AllowedSymbols は使用可能な半角記号 32 種（印字可能 ASCII 0x21〜0x7E のうち英数字以外）。
	AllowedSymbols = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"
	// MinStemLength は語幹一致判定の対象とする最小長。
	MinStemLength = 4
)

// Level はパスワード強度メーターの 3 段階。
type Level string

const (
	LevelWeak   Level = "weak"
	LevelMedium Level = "medium"
	LevelStrong Level = "strong"
)

// Reason は強度判定の不足条件または拒否理由。
type Reason string

const (
	ReasonEmpty           Reason = "empty"
	ReasonInvalidChar     Reason = "invalid_char"
	ReasonTooLong         Reason = "too_long"
	ReasonMatchesUsername Reason = "matches_username"
	ReasonMatchesEmail    Reason = "matches_email"
	ReasonBreached        Reason = "breached"
	ReasonTooShort        Reason = "too_short"
	ReasonMissingUpper    Reason = "missing_upper"
	ReasonMissingLower    Reason = "missing_lower"
	ReasonMissingDigit    Reason = "missing_digit"
	ReasonMissingSymbol   Reason = "missing_symbol"
)

// Result はパスワード強度評価の結果。
type Result struct {
	Level      Level
	Reasons    []Reason
	MissingLen int
}

// Allowed は登録・変更で許可する強度（強）かどうかを返す。
func (r Result) Allowed() bool {
	return r.Level == LevelStrong && len(r.Reasons) == 0
}

//go:embed top1000.txt
var rawTop1000 string

//go:embed LICENSE-SecLists.txt
var rawLicenseSecLists string

var (
	breachedSet       map[string]struct{}
	breachedWords     []string
	breachedWordsJSON string
)

func init() {
	lines := strings.Split(rawTop1000, "\n")
	breachedSet = make(map[string]struct{}, len(lines))
	breachedWords = make([]string, 0, len(lines))
	for _, line := range lines {
		w := strings.ToLower(strings.TrimSpace(strings.TrimRight(line, "\r")))
		if w == "" {
			continue
		}
		if _, exists := breachedSet[w]; exists {
			continue
		}
		breachedSet[w] = struct{}{}
		breachedWords = append(breachedWords, w)
	}
	b, err := json.Marshal(breachedWords)
	if err != nil {
		panic("passwordpolicy: marshal breached list: " + err.Error())
	}
	breachedWordsJSON = string(b)
}

// BreachedWordsJSON は小文字化・重複除去済みの漏洩パスワード一覧 JSON 配列を返す。
func BreachedWordsJSON() string {
	return breachedWordsJSON
}

// LicenseText は同梱リストのライセンス文を返す。
func LicenseText() string {
	return rawLicenseSecLists
}

func isASCIIUpper(b byte) bool { return b >= 'A' && b <= 'Z' }
func isASCIILower(b byte) bool { return b >= 'a' && b <= 'z' }
func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }
func isPrintableASCII(b byte) bool {
	return b >= 0x21 && b <= 0x7E
}

func isASCIISymbol(b byte) bool {
	return isPrintableASCII(b) && !isASCIIUpper(b) && !isASCIILower(b) && !isASCIIDigit(b)
}

func stripEdgeNonAlpha(s string) string {
	start := 0
	for start < len(s) && !isASCIILower(s[start]) {
		start++
	}
	end := len(s)
	for end > start && !isASCIILower(s[end-1]) {
		end--
	}
	return s[start:end]
}

func leetReverse(s string) string {
	if !strings.ContainsAny(s, "@0$13") {
		return s
	}
	buf := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '@':
			buf[i] = 'a'
		case '0':
			buf[i] = 'o'
		case '$':
			buf[i] = 's'
		case '1':
			buf[i] = 'i'
		case '3':
			buf[i] = 'e'
		default:
			buf[i] = s[i]
		}
	}
	return string(buf)
}

func inBreachedSet(s string) bool {
	_, ok := breachedSet[s]
	return ok
}

// IsBreached は完全一致と語幹一致（先頭末尾の非英字除去・単純な leet 置換戻し）で
// 漏洩パスワード一覧と照合する。
func IsBreached(password string) bool {
	if password == "" {
		return false
	}
	lower := strings.ToLower(password)
	if inBreachedSet(lower) {
		return true
	}
	edge := stripEdgeNonAlpha(lower)
	if len(edge) >= MinStemLength && inBreachedSet(edge) {
		return true
	}
	edgeLeet := leetReverse(edge)
	if len(edgeLeet) >= MinStemLength && inBreachedSet(edgeLeet) {
		return true
	}
	leetFull := leetReverse(lower)
	if len(leetFull) >= MinStemLength && inBreachedSet(leetFull) {
		return true
	}
	leetEdge := stripEdgeNonAlpha(leetFull)
	if len(leetEdge) >= MinStemLength && inBreachedSet(leetEdge) {
		return true
	}
	return false
}

// Evaluate はパスワードの強度と拒否理由を判定する。
func Evaluate(password, username, email string) Result {
	if password == "" {
		return Result{Level: LevelWeak, Reasons: []Reason{ReasonEmpty}, MissingLen: MinLength}
	}

	var reasons []Reason
	hasBlocker := false

	for i := 0; i < len(password); i++ {
		if !isPrintableASCII(password[i]) {
			reasons = append(reasons, ReasonInvalidChar)
			hasBlocker = true
			break
		}
	}

	if len(password) > MaxLength {
		reasons = append(reasons, ReasonTooLong)
		hasBlocker = true
	}

	lower := strings.ToLower(password)
	if u := strings.TrimSpace(username); u != "" && lower == strings.ToLower(u) {
		reasons = append(reasons, ReasonMatchesUsername)
		hasBlocker = true
	}
	if e := strings.TrimSpace(email); e != "" {
		if at := strings.LastIndexByte(e, '@'); at > 0 && lower == strings.ToLower(e[:at]) {
			reasons = append(reasons, ReasonMatchesEmail)
			hasBlocker = true
		}
	}

	if !hasBlocker && IsBreached(password) {
		reasons = append(reasons, ReasonBreached)
		hasBlocker = true
	}

	var hasUpper, hasLower, hasDigit, hasSymbol bool
	for i := 0; i < len(password); i++ {
		b := password[i]
		switch {
		case isASCIIUpper(b):
			hasUpper = true
		case isASCIILower(b):
			hasLower = true
		case isASCIIDigit(b):
			hasDigit = true
		case isASCIISymbol(b):
			hasSymbol = true
		}
	}

	missingLen := 0
	if len(password) < MinLength {
		missingLen = MinLength - len(password)
		reasons = append(reasons, ReasonTooShort)
	}
	classCount := 0
	if hasUpper {
		classCount++
	} else {
		reasons = append(reasons, ReasonMissingUpper)
	}
	if hasLower {
		classCount++
	} else {
		reasons = append(reasons, ReasonMissingLower)
	}
	if hasDigit {
		classCount++
	} else {
		reasons = append(reasons, ReasonMissingDigit)
	}
	if hasSymbol {
		classCount++
	} else {
		reasons = append(reasons, ReasonMissingSymbol)
	}

	level := LevelWeak
	if !hasBlocker {
		if len(password) >= MinLength && classCount == 4 {
			level = LevelStrong
		} else if (len(password) >= 8 && classCount >= 3) || len(password) >= MinLength {
			level = LevelMedium
		}
	}
	return Result{
		Level:      level,
		Reasons:    reasons,
		MissingLen: missingLen,
	}
}
