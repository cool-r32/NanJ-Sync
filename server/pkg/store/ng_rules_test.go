package store

import (
	"context"
	"fmt"
	"testing"
)

// NGルールの CRUD と上限、連鎖あぼーん設定や (WishList 22)。
func TestNGRules(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	rules, err := st.ListNGRules(ctx, "alice")
	if err != nil || len(rules) != 0 {
		t.Fatalf("ListNGRules (empty) = %v, %v; want empty", rules, err)
	}

	if err := st.AddNGRule(ctx, "alice", NGRuleKindWord, "荒らし"); err != nil {
		t.Fatalf("AddNGRule word: %v", err)
	}
	if err := st.AddNGRule(ctx, "alice", NGRuleKindID, "abcdefgh"); err != nil {
		t.Fatalf("AddNGRule id: %v", err)
	}
	if err := st.AddNGRule(ctx, "alice", NGRuleKindName, "荒らし"); err != nil {
		t.Fatalf("AddNGRule name: %v", err)
	}
	if err := st.AddNGRule(ctx, "alice", NGRuleKindWatchoi, "1234-abcd"); err != nil {
		t.Fatalf("AddNGRule watchoi: %v", err)
	}

	// 同じルールをもう1回入れても増えへん (重複は無視)。
	if err := st.AddNGRule(ctx, "alice", NGRuleKindWord, "荒らし"); err != nil {
		t.Fatalf("AddNGRule duplicate: %v", err)
	}
	rules, _ = st.ListNGRules(ctx, "alice")
	if len(rules) != 4 {
		t.Fatalf("after duplicate add: %d rules, want 4", len(rules))
	}
	// 一覧は種類・値の順や。
	if rules[0].Kind != NGRuleKindID || rules[1].Kind != NGRuleKindName || rules[2].Kind != NGRuleKindWatchoi || rules[3].Kind != NGRuleKindWord {
		t.Fatalf("list order = %v, want id, name, watchoi, word", rules)
	}

	// 空の値と知らん種類は断られる。
	if err := st.AddNGRule(ctx, "alice", NGRuleKindWord, "  "); err == nil {
		t.Fatal("empty value should be rejected")
	}
	if err := st.AddNGRule(ctx, "alice", "bogus", "x"); err == nil {
		t.Fatal("unknown kind should be rejected")
	}

	// ユーザー別や：bob には alice のルールは見えへん。
	rules, _ = st.ListNGRules(ctx, "bob")
	if len(rules) != 0 {
		t.Fatalf("bob ListNGRules = %v, want empty", rules)
	}

	// 上限 200件：4件ある状態から 196件足して 200件にして、
	// 201件目は断られる。
	for i := 0; i < MaxNGRules-4; i++ {
		if err := st.AddNGRule(ctx, "alice", NGRuleKindWord, fmt.Sprintf("word-%d", i)); err != nil {
			t.Fatalf("AddNGRule %d: %v", i, err)
		}
	}
	if err := st.AddNGRule(ctx, "alice", NGRuleKindWord, "one-too-many"); err == nil {
		t.Fatal("rule 201 should be rejected by the cap")
	}

	// 削除：消したルールだけ無くなって、無いルールの削除は成功扱い。
	if err := st.DeleteNGRule(ctx, "alice", NGRuleKindWord, "word-0"); err != nil {
		t.Fatalf("DeleteNGRule: %v", err)
	}
	if err := st.DeleteNGRule(ctx, "alice", NGRuleKindWord, "no-such-rule"); err != nil {
		t.Fatalf("DeleteNGRule absent: %v", err)
	}
	rules, _ = st.ListNGRules(ctx, "alice")
	if len(rules) != MaxNGRules-1 {
		t.Fatalf("after delete: %d rules, want %d", len(rules), MaxNGRules-1)
	}
}

func TestNGChainAboon(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	enabled, err := st.NGChainAboon(ctx, "alice")
	if err != nil || enabled {
		t.Fatalf("NGChainAboon (unset) = %v, %v; want false", enabled, err)
	}

	if err := st.SetNGChainAboon(ctx, "alice", true); err != nil {
		t.Fatalf("SetNGChainAboon: %v", err)
	}
	enabled, _ = st.NGChainAboon(ctx, "alice")
	if !enabled {
		t.Fatal("after ON: enabled = false, want true")
	}

	// bob には影響せえへんのや (ユーザー別設定や)。
	enabled, _ = st.NGChainAboon(ctx, "bob")
	if enabled {
		t.Fatal("bob NGChainAboon = true, want default false")
	}

	if err := st.SetNGChainAboon(ctx, "alice", false); err != nil {
		t.Fatalf("SetNGChainAboon false: %v", err)
	}
	enabled, _ = st.NGChainAboon(ctx, "alice")
	if enabled {
		t.Fatal("after OFF: enabled = true, want false")
	}
}
