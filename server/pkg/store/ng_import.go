package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxNGImportLines は一括インポート 1 回で走査する最大行数。
const MaxNGImportLines = 1000

const ngImportExcerptMaxRunes = 40

// ErrNGImportTooManyLines は入力行数が MaxNGImportLines を超えたときのエラー。
var ErrNGImportTooManyLines = errors.New("ng import exceeds maximum line count")

var (
	// 5ch のワッチョイ表記 (例: "(ﾜｯﾁｮｲW 1234-abcd)", "ワッチョイ 1234-abcd") からコード本体を抽出する。
	// 括弧は両端が揃っている場合か両方無い場合だけ受理し、片括弧の不正表記は弾く。
	fullWatchoiTokenRe = regexp.MustCompile(`^(?:\((?:ﾜｯﾁｮｲ|ワッチョイ)[WＷ]?\s+([0-9A-Za-z\-/+]+)\)|(?:ﾜｯﾁｮｲ|ワッチョイ)[WＷ]?\s+([0-9A-Za-z\-/+]+))$`)
	// dat.SplitHeader のワッチョイコード部と同じ許容文字集合。
	watchoiCodeRe = regexp.MustCompile(`^[0-9A-Za-z\-/+]+$`)
)

func extractWatchoiToken(s string) (string, bool) {
	m := fullWatchoiTokenRe.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	if m[1] != "" {
		return m[1], true
	}
	return m[2], true
}

// NGImportInvalidLine は検証エラーでスキップした 1 行の報告情報。
type NGImportInvalidLine struct {
	LineNo  int
	Excerpt string
	Reason  string
	RawLine string
}

// NGImportResult は一括インポートの実行結果内訳。
type NGImportResult struct {
	AddedCount     int
	DuplicateCount int
	IgnoredCount   int
	OverLimitCount int
	TotalRules     int
	InvalidLines   []NGImportInvalidLine
	UnaddedLines   []string
}

type ngRuleKey struct {
	kind  string
	value string
}

type parsedNGLineKind int

const (
	parsedNGIgnore parsedNGLineKind = iota
	parsedNGInvalid
	parsedNGValid
)

type parsedNGLine struct {
	status  parsedNGLineKind
	lineNo  int
	orig    string
	kind    string
	value   string
	excerpt string
	reason  string
}

func makeNGExcerpt(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\t') || r == 0x7F {
			return '?'
		}
		return r
	}, s)
	cleaned = strings.TrimSpace(cleaned)
	runes := []rune(cleaned)
	if len(runes) > ngImportExcerptMaxRunes {
		return string(runes[:ngImportExcerptMaxRunes]) + "…"
	}
	return cleaned
}

// findFirstColon は文字列内で最初に出現する半角コロン (:) または全角コロン (：) の位置とバイト幅を返す。
func findFirstColon(s string) (idx, width int) {
	asciiIdx := strings.IndexByte(s, ':')
	fullIdx := strings.IndexRune(s, '：')
	switch {
	case asciiIdx < 0 && fullIdx < 0:
		return -1, 0
	case asciiIdx < 0:
		return fullIdx, len("：")
	case fullIdx < 0:
		return asciiIdx, 1
	case asciiIdx < fullIdx:
		return asciiIdx, 1
	default:
		return fullIdx, len("：")
	}
}

func parseNGPrefix(head string) (kind string, explicit bool, invalidReason string) {
	switch strings.ToLower(strings.TrimSpace(head)) {
	case "word", "ワード":
		return NGRuleKindWord, true, ""
	case "id":
		return NGRuleKindID, true, ""
	case "name", "ネーム", "名前":
		return NGRuleKindName, true, ""
	case "watchoi", "ワッチョイ", "ﾜｯﾁｮｲ":
		return NGRuleKindWatchoi, true, ""
	case "regex", "re", "reg", "正規表現":
		return "", false, "正規表現 NG には対応しとらへんで（文字列として入れるなら先頭に word: を付けてや）"
	case "trip", "トリップ":
		return "", false, "トリップ単体の NG には対応しとらへんで"
	case "board", "板", "title", "スレタイ", "url", "mail", "メール", "be":
		return "", false, "この種別指定には対応しとらへんで（本文ワードとして入れるなら先頭に word: を付けてや）"
	default:
		return "", false, ""
	}
}

func parseNGImportLine(lineNo int, origLine, defaultKind string) parsedNGLine {
	if hasForbiddenNGControl(origLine) {
		return parsedNGLine{
			status:  parsedNGInvalid,
			lineNo:  lineNo,
			orig:    origLine,
			excerpt: makeNGExcerpt(origLine),
			reason:  "制御文字が含まれとるで",
		}
	}
	trimmed := strings.TrimSpace(origLine)
	if trimmed == "" {
		return parsedNGLine{status: parsedNGIgnore, lineNo: lineNo, orig: origLine}
	}
	if trimmed == "#" || strings.HasPrefix(trimmed, "# ") || strings.HasPrefix(trimmed, "#\t") || strings.HasPrefix(trimmed, "#\u3000") {
		return parsedNGLine{status: parsedNGIgnore, lineNo: lineNo, orig: origLine}
	}

	kind := defaultKind
	rawVal := origLine
	explicit := false

	if colonIdx, colonWidth := findFirstColon(origLine); colonIdx >= 0 {
		head := origLine[:colonIdx]
		tail := origLine[colonIdx+colonWidth:]
		if pKind, isExplicit, badReason := parseNGPrefix(head); badReason != "" {
			return parsedNGLine{
				status:  parsedNGInvalid,
				lineNo:  lineNo,
				orig:    origLine,
				excerpt: makeNGExcerpt(origLine),
				reason:  badReason,
			}
		} else if isExplicit {
			kind = pKind
			rawVal = tail
			explicit = true
		}
	}

	if !explicit && (defaultKind == NGRuleKindWord || defaultKind == NGRuleKindWatchoi) {
		if code, ok := extractWatchoiToken(trimmed); ok {
			kind = NGRuleKindWatchoi
			rawVal = code
		}
	}

	val := strings.TrimSpace(rawVal)
	if val == "" {
		return parsedNGLine{
			status:  parsedNGInvalid,
			lineNo:  lineNo,
			orig:    origLine,
			excerpt: makeNGExcerpt(origLine),
			reason:  "値が空やで",
		}
	}

	switch kind {
	case NGRuleKindID:
		if strings.IndexFunc(val, unicode.IsSpace) >= 0 {
			return parsedNGLine{
				status:  parsedNGInvalid,
				lineNo:  lineNo,
				orig:    origLine,
				excerpt: makeNGExcerpt(origLine),
				reason:  "ID に空白は入れられへんで",
			}
		}
	case NGRuleKindWatchoi:
		if code, ok := extractWatchoiToken(val); ok {
			val = code
		} else if strings.HasPrefix(val, "(") && strings.HasSuffix(val, ")") {
			val = strings.TrimSpace(val[1 : len(val)-1])
		}
		if val == "" {
			return parsedNGLine{
				status:  parsedNGInvalid,
				lineNo:  lineNo,
				orig:    origLine,
				excerpt: makeNGExcerpt(origLine),
				reason:  "値が空やで",
			}
		}
		if !watchoiCodeRe.MatchString(val) {
			return parsedNGLine{
				status:  parsedNGInvalid,
				lineNo:  lineNo,
				orig:    origLine,
				excerpt: makeNGExcerpt(origLine),
				reason:  "ワッチョイの形式がおかしいで（例: 1234-abcd）",
			}
		}
	case NGRuleKindName:
		if strings.Contains(val, "◆") {
			return parsedNGLine{
				status:  parsedNGInvalid,
				lineNo:  lineNo,
				orig:    origLine,
				excerpt: makeNGExcerpt(origLine),
				reason:  "ネーム NG にトリップ（◆以降）は含められへんで（名前部分だけにしてや）",
			}
		}
	}

	if utf8.RuneCountInString(val) > MaxNGRuleValueRunes {
		return parsedNGLine{
			status:  parsedNGInvalid,
			lineNo:  lineNo,
			orig:    origLine,
			excerpt: makeNGExcerpt(origLine),
			reason:  fmt.Sprintf("長すぎるで（%d 文字までにしてや）", MaxNGRuleValueRunes),
		}
	}

	return parsedNGLine{
		status: parsedNGValid,
		lineNo: lineNo,
		orig:   origLine,
		kind:   kind,
		value:  val,
	}
}

// ParseNGImportText は一括インポート用テキストを行単位に解析する。
// 行数が MaxNGImportLines を超えた場合は ErrNGImportTooManyLines を返す。
func ParseNGImportText(rawText, defaultKind string) ([]parsedNGLine, error) {
	if defaultKind == "" {
		defaultKind = NGRuleKindWord
	}
	if !isValidNGRuleKind(defaultKind) {
		return nil, fmt.Errorf("unknown ng rule kind %q", defaultKind)
	}
	norm := strings.TrimPrefix(rawText, "\uFEFF")
	norm = strings.ReplaceAll(norm, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return nil, nil
	}
	lines := strings.Split(norm, "\n")
	if len(lines) > MaxNGImportLines {
		return nil, ErrNGImportTooManyLines
	}
	parsed := make([]parsedNGLine, 0, len(lines))
	for i, line := range lines {
		parsed = append(parsed, parseNGImportLine(i+1, line, defaultKind))
	}
	return parsed, nil
}

// ImportNGRules はテキストから NG ルールを単一トランザクションで追記マージする。
// 既存重複・入力内重複は残り枠を消費しない。合計 MaxNGRules 件で先頭から打ち切る。
func (s *Store) ImportNGRules(ctx context.Context, username, defaultKind, rawText string) (NGImportResult, error) {
	parsed, err := ParseNGImportText(rawText, defaultKind)
	if err != nil {
		return NGImportResult{}, err
	}
	if len(parsed) == 0 {
		return NGImportResult{}, nil
	}

	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (NGImportResult, error) {
		rows, err := tx.QueryContext(ctx, `
			SELECT kind, value FROM ng_rules WHERE username = ?
		`, username)
		if err != nil {
			return NGImportResult{}, fmt.Errorf("import ng rules: load existing: %w", err)
		}
		seen := make(map[ngRuleKey]bool)
		for rows.Next() {
			var k ngRuleKey
			if err := rows.Scan(&k.kind, &k.value); err != nil {
				_ = rows.Close()
				return NGImportResult{}, fmt.Errorf("import ng rules: scan existing: %w", err)
			}
			seen[k] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return NGImportResult{}, fmt.Errorf("import ng rules: existing rows: %w", err)
		}
		_ = rows.Close()

		existingCount := len(seen)
		now := nowFunc().UTC().Format(time.RFC3339Nano)
		var res NGImportResult

		for _, item := range parsed {
			switch item.status {
			case parsedNGIgnore:
				res.IgnoredCount++
			case parsedNGInvalid:
				res.InvalidLines = append(res.InvalidLines, NGImportInvalidLine{
					LineNo:  item.lineNo,
					Excerpt: item.excerpt,
					Reason:  item.reason,
					RawLine: item.orig,
				})
				res.UnaddedLines = append(res.UnaddedLines, item.orig)
			case parsedNGValid:
				key := ngRuleKey{kind: item.kind, value: item.value}
				if seen[key] {
					res.DuplicateCount++
					continue
				}
				seen[key] = true
				if existingCount+res.AddedCount >= MaxNGRules {
					res.OverLimitCount++
					res.UnaddedLines = append(res.UnaddedLines, item.orig)
					continue
				}
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO ng_rules (username, kind, value, created_at)
					VALUES (?, ?, ?, ?)
				`, username, item.kind, item.value, now); err != nil {
					return NGImportResult{}, fmt.Errorf("import ng rules: insert line %d: %w", item.lineNo, err)
				}
				res.AddedCount++
			}
		}

		res.TotalRules = existingCount + res.AddedCount
		if err := tx.Commit(); err != nil {
			return NGImportResult{}, fmt.Errorf("import ng rules: commit: %w", err)
		}
		return res, nil
	})
}

// FormatNGRulesText は NG ルール一覧を完全往復互換の "<kind>:<value>\n" 形式 (UTF-8・LF) で整形する。
func FormatNGRulesText(rules []NGRule) string {
	if len(rules) == 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range rules {
		val := strings.ReplaceAll(r.Value, "\r", "")
		val = strings.ReplaceAll(val, "\n", "")
		b.WriteString(r.Kind)
		b.WriteByte(':')
		b.WriteString(val)
		b.WriteByte('\n')
	}
	return b.String()
}
