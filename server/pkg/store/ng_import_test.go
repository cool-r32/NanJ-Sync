package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestImportNGRulesPrefixesCommentsAndNormalization(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	// BOM、CRLF、空行、コメント行、各種プレフィックス、全角コロン、日本語別名、
	// URL/時刻/#タグのワード維持、5ch 実表示の ID / ワッチョイ抽出をまとめて検証。
	raw := strings.Join([]string{
		"\uFEFF# コメント行は無視される",
		"   ",
		"#",
		"#\tタブ後コメント",
		"#\u3000全角空白後コメント",
		"#ハッシュタグ",
		"普通のワード",
		"word:スパム",
		"ワード：宣伝",
		"word:# 見出しそのまま",
		"word:id:foo",
		"https://spam.example/path",
		"12:34",
		"ID:abcd1234",
		"id：EFGH5678",
		"name:荒らし太郎",
		"ネーム：固定マン",
		"名前:別名マン",
		"watchoi:1234-abcd",
		"ワッチョイ：(ﾜｯﾁｮｲW 5678-efgh)",
		"ﾜｯﾁｮｲ: (90ab-cdef)",
		"(ﾜｯﾁｮｲW 1122-aabb)",
		"ワッチョイ 3344-ccdd",
	}, "\r\n") + "\r\n"

	res, err := st.ImportNGRules(ctx, "alice", NGRuleKindWord, raw)
	if err != nil {
		t.Fatalf("ImportNGRules: %v", err)
	}
	if len(res.InvalidLines) != 0 || res.OverLimitCount != 0 {
		t.Fatalf("unexpected invalid/overlimit: invalid=%+v over=%d", res.InvalidLines, res.OverLimitCount)
	}
	if res.IgnoredCount != 5 {
		t.Fatalf("IgnoredCount = %d, want 5", res.IgnoredCount)
	}
	if res.AddedCount != 18 || res.TotalRules != 18 {
		t.Fatalf("AddedCount=%d TotalRules=%d, want 18", res.AddedCount, res.TotalRules)
	}

	rules, err := st.ListNGRules(ctx, "alice")
	if err != nil {
		t.Fatalf("ListNGRules: %v", err)
	}
	got := make(map[ngRuleKey]bool, len(rules))
	for _, r := range rules {
		got[ngRuleKey{kind: r.Kind, value: r.Value}] = true
	}
	for _, want := range []ngRuleKey{
		{NGRuleKindWord, "#ハッシュタグ"},
		{NGRuleKindWord, "普通のワード"},
		{NGRuleKindWord, "スパム"},
		{NGRuleKindWord, "宣伝"},
		{NGRuleKindWord, "# 見出しそのまま"},
		{NGRuleKindWord, "id:foo"},
		{NGRuleKindWord, "https://spam.example/path"},
		{NGRuleKindWord, "12:34"},
		{NGRuleKindID, "abcd1234"},
		{NGRuleKindID, "EFGH5678"},
		{NGRuleKindName, "荒らし太郎"},
		{NGRuleKindName, "固定マン"},
		{NGRuleKindName, "別名マン"},
		{NGRuleKindWatchoi, "1234-abcd"},
		{NGRuleKindWatchoi, "5678-efgh"},
		{NGRuleKindWatchoi, "90ab-cdef"},
		{NGRuleKindWatchoi, "1122-aabb"},
		{NGRuleKindWatchoi, "3344-ccdd"},
	} {
		if !got[want] {
			t.Errorf("missing imported rule %+v", want)
		}
	}

	// エクスポート → 別ユーザーへインポートで完全往復一致。
	exported := FormatNGRulesText(rules)
	roundRes, err := st.ImportNGRules(ctx, "bob", NGRuleKindID, exported)
	if err != nil {
		t.Fatalf("round-trip ImportNGRules: %v", err)
	}
	if roundRes.AddedCount != len(rules) || len(roundRes.InvalidLines) != 0 {
		t.Fatalf("round-trip result = %+v, want %d added and 0 invalid", roundRes, len(rules))
	}
	bobRules, err := st.ListNGRules(ctx, "bob")
	if err != nil {
		t.Fatalf("bob ListNGRules: %v", err)
	}
	if FormatNGRulesText(bobRules) != exported {
		t.Fatalf("round-trip mismatch:\ngot:\n%s\nwant:\n%s", FormatNGRulesText(bobRules), exported)
	}
}

func TestImportNGRulesDefaultKindSelection(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	res, err := st.ImportNGRules(ctx, "alice", NGRuleKindID, "abcd1234\nID:efgh5678\nword:明示ワード\n")
	if err != nil {
		t.Fatalf("ImportNGRules default id: %v", err)
	}
	if res.AddedCount != 3 || len(res.InvalidLines) != 0 {
		t.Fatalf("res = %+v, want 3 added", res)
	}
	rules, _ := st.ListNGRules(ctx, "alice")
	if len(rules) != 3 ||
		rules[0].Kind != NGRuleKindID || rules[0].Value != "abcd1234" ||
		rules[1].Kind != NGRuleKindID || rules[1].Value != "efgh5678" ||
		rules[2].Kind != NGRuleKindWord || rules[2].Value != "明示ワード" {
		t.Fatalf("unexpected rules: %+v", rules)
	}

	// defaultKind=watchoi でも生ワッチョイ・括弧付きコードを正規化。
	res2, err := st.ImportNGRules(ctx, "bob", NGRuleKindWatchoi, "1234-abcd\n(ﾜｯﾁｮｲW 5678-efgh)\n(90ab-cdef)\n")
	if err != nil {
		t.Fatalf("ImportNGRules default watchoi: %v", err)
	}
	if res2.AddedCount != 3 || len(res2.InvalidLines) != 0 {
		t.Fatalf("res2 = %+v, want 3 added", res2)
	}
}

func TestImportNGRulesInvalidLinesAndLineLimits(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	tooLong := strings.Repeat("あ", MaxNGRuleValueRunes+1)
	raw := strings.Join([]string{
		"有効ワード",
		"word:   ",
		"regex:foo.*",
		"re:bar",
		"正規表現:baz",
		"trip:◆abc",
		"トリップ:◆xyz",
		"board:livejupiter",
		"title:スレタイ",
		"id:ab cd",
		"watchoi:あいうえお",
		"watchoi:()",
		"name:名無しさん◆trip123",
		tooLong,
		"制御\x01文字",
		"縦タブ\v入り",
		"DEL\x7f入り",
		"ヌル\x00入り",
		"改ページ\f入り",
		"watchoi:(ﾜｯﾁｮｲW 1234-abcd",
	}, "\n")

	res, err := st.ImportNGRules(ctx, "alice", NGRuleKindWord, raw)
	if err != nil {
		t.Fatalf("ImportNGRules: %v", err)
	}
	if res.AddedCount != 1 {
		t.Fatalf("AddedCount = %d, want 1", res.AddedCount)
	}
	if len(res.InvalidLines) != 19 {
		t.Fatalf("InvalidLines = %d (%+v), want 19", len(res.InvalidLines), res.InvalidLines)
	}
	if len(res.UnaddedLines) != 19 {
		t.Fatalf("UnaddedLines = %d, want 19", len(res.UnaddedLines))
	}
	// ちょうど 200 rune と単独 CR 区切りは許容される。
	exact200 := strings.Repeat("あ", MaxNGRuleValueRunes)
	if r, err := st.ImportNGRules(ctx, "carol", NGRuleKindWord, exact200+"\rcr-second"); err != nil {
		t.Fatalf("exact 200 runes + CR split: %v", err)
	} else if r.AddedCount != 2 || len(r.InvalidLines) != 0 {
		t.Fatalf("exact 200 runes + CR result = %+v", r)
	}
	// 行番号・抜粋の制御文字置換・長さ切り詰め。
	if res.InvalidLines[0].LineNo != 2 || res.InvalidLines[0].Reason != "値が空やで" {
		t.Errorf("line 2 invalid = %+v", res.InvalidLines[0])
	}
	if strings.ContainsRune(res.InvalidLines[13].Excerpt, '\x01') {
		t.Errorf("excerpt should sanitize control chars: %q", res.InvalidLines[13].Excerpt)
	}
	if !strings.HasSuffix(res.InvalidLines[12].Excerpt, "…") {
		t.Errorf("long excerpt should be truncated with ellipsis: %q", res.InvalidLines[12].Excerpt)
	}

	// 1,000 行ちょうどは許容、1,001 行は ErrNGImportTooManyLines で DB 変更なし。
	exact1000 := strings.Repeat("# comment\n", MaxNGImportLines)
	if _, err := st.ImportNGRules(ctx, "bob", NGRuleKindWord, exact1000); err != nil {
		t.Fatalf("1000 lines with trailing LF should pass: %v", err)
	}
	over1000 := strings.Repeat("valid\n", MaxNGImportLines) + "line-1001"
	if _, err := st.ImportNGRules(ctx, "bob", NGRuleKindWord, over1000); !errors.Is(err, ErrNGImportTooManyLines) {
		t.Fatalf("1001 lines err = %v, want ErrNGImportTooManyLines", err)
	}
	bobRules, _ := st.ListNGRules(ctx, "bob")
	if len(bobRules) != 0 {
		t.Fatalf("bob rules after 1001-line abort = %d, want 0", len(bobRules))
	}
}

func TestImportNGRulesDuplicatesAndCapTruncation(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	// 198 件を事前登録。
	for i := 0; i < MaxNGRules-2; i++ {
		if err := st.AddNGRule(ctx, "alice", NGRuleKindWord, fmt.Sprintf("pre-%03d", i)); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}

	// 既存重複 + 入力内重複は枠を消費せず、先頭の新規 2 件だけ入って 200 件で打ち切り。
	raw := strings.Join([]string{
		"pre-000",
		"new-1",
		"new-1",
		"pre-001",
		"new-2",
		"new-3",
		"new-4",
	}, "\n")
	res, err := st.ImportNGRules(ctx, "alice", NGRuleKindWord, raw)
	if err != nil {
		t.Fatalf("ImportNGRules cap: %v", err)
	}
	if res.AddedCount != 2 || res.DuplicateCount != 3 || res.OverLimitCount != 2 || res.TotalRules != MaxNGRules {
		t.Fatalf("unexpected cap result: %+v", res)
	}
	if len(res.UnaddedLines) != 2 || res.UnaddedLines[0] != "new-3" || res.UnaddedLines[1] != "new-4" {
		t.Fatalf("UnaddedLines = %+v, want [new-3 new-4]", res.UnaddedLines)
	}

	// 200 件到達後でも既存ルールの重複インポートと単発 AddNGRule は成功扱い。
	dupRes, err := st.ImportNGRules(ctx, "alice", NGRuleKindWord, "pre-000\nnew-1\n")
	if err != nil {
		t.Fatalf("ImportNGRules dup at cap: %v", err)
	}
	if dupRes.AddedCount != 0 || dupRes.DuplicateCount != 2 || dupRes.OverLimitCount != 0 {
		t.Fatalf("dup at cap result = %+v", dupRes)
	}
	if err := st.AddNGRule(ctx, "alice", NGRuleKindWord, "pre-000"); err != nil {
		t.Fatalf("AddNGRule duplicate at cap should be idempotent: %v", err)
	}
	if err := st.AddNGRule(ctx, "alice", NGRuleKindWord, "one-over-cap"); err == nil {
		t.Fatal("AddNGRule new rule at cap should fail")
	}

	// AddNGRule の文字数上限・制御文字チェック。
	if err := st.AddNGRule(ctx, "bob", NGRuleKindWord, strings.Repeat("x", MaxNGRuleValueRunes+1)); err == nil {
		t.Fatal("AddNGRule >200 runes should fail")
	}
	if err := st.AddNGRule(ctx, "bob", NGRuleKindWord, "bad\nline"); err == nil {
		t.Fatal("AddNGRule with newline should fail")
	}
	if err := st.AddNGRule(ctx, "bob", NGRuleKindWord, "bad\vtab"); err == nil {
		t.Fatal("AddNGRule with vertical tab should fail")
	}
}
