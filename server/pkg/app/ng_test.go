package app

import (
	"testing"

	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/store"
)

func ngPost(number int, name, date, body string) dat.Post {
	return dat.Post{Number: number, Name: name, Mail: "sage", Date: date, Body: body}
}

func TestPostMatchesNG(t *testing.T) {
	date := "2026/12/03(木) 20:15:30 ID:abcdefgh"
	wordRule := []store.NGRule{{Kind: store.NGRuleKindWord, Value: "荒らし"}}

	// ワードは本文に部分一致する。
	if !postMatchesNG(ngPost(1, "名無し", date, "このスレ荒らしが来た"), wordRule) {
		t.Fatal("word in body should match")
	}
	// ワードは名前を見へん — 名前にワードがあっても本文になければ
	// マッチせえへん (ワードとネームは別々に管理する)。
	if postMatchesNG(ngPost(1, "荒らし", date, "普通のレス"), wordRule) {
		t.Fatal("word in name must not match (word is body-only)")
	}
	// <br> で分断されたワードはマッチせえへん (タグ除去で改行になる)。
	if postMatchesNG(ngPost(1, "名無し", date, "荒ら<br>しが来た"), wordRule) {
		t.Fatal("word split by <br> must not match")
	}
	// リンクの中の文字は残るから、そこにあるワードはマッチする。
	if !postMatchesNG(ngPost(1, "名無し", date, `<a href="http://example.com">荒らし</a>見た`), wordRule) {
		t.Fatal("word inside a link text should match")
	}

	// ID は完全一致や。部分一致はあかん。
	idRule := []store.NGRule{{Kind: store.NGRuleKindID, Value: "abcdefgh"}}
	if !postMatchesNG(ngPost(1, "名無し", date, "普通のレス"), idRule) {
		t.Fatal("exact ID should match")
	}
	if postMatchesNG(ngPost(1, "名無し", date, "普通のレス"), []store.NGRule{{Kind: store.NGRuleKindID, Value: "abc"}}) {
		t.Fatal("ID substring must not match")
	}
	// ID が無いレスは ID ルールにマッチせえへん。
	if postMatchesNG(ngPost(1, "名無し", "2026/12/03(木) 20:15:30", "普通のレス"), idRule) {
		t.Fatal("post without ID must not match an ID rule")
	}

	// ネームはトリップを除いた名前と完全一致や。
	nameRule := []store.NGRule{{Kind: store.NGRuleKindName, Value: "荒らし"}}
	if !postMatchesNG(ngPost(1, "荒らし◆abcdef", date, "普通のレス"), nameRule) {
		t.Fatal("name with trip should match the name rule")
	}
	if postMatchesNG(ngPost(1, "荒らし太郎", date, "普通のレス"), nameRule) {
		t.Fatal("name substring must not match")
	}

	// ルールが無ければ何もマッチせえへん。
	if postMatchesNG(ngPost(1, "名無し", date, "荒らしが来た"), nil) {
		t.Fatal("no rules must not match")
	}
}

func ngChainPosts() []dat.Post {
	date := "2026/12/03(木) 20:15:30 ID:abcdefgh"
	return []dat.Post{
		ngPost(1, "名無し", date, "スレ立てです"),
		ngPost(2, "名無し", date, ">>1 荒らしが来た"),
		ngPost(3, "名無し", date, ">>2 ほんまそれ"),
		ngPost(4, "名無し", date, ">>3 さらに"),
		ngPost(5, "名無し", date, "普通のレス"),
		ngPost(6, "名無し", date, ">>5 同意"),
		ngPost(7, "名無し", date, ">>99 ない番号への返信"),
		ngPost(8, "名無し", date, ">>9 後ろ向きアンカー"),
		ngPost(9, "名無し", date, ">>3 の続き"),
	}
}

func TestComputeAboonSet(t *testing.T) {
	rules := []store.NGRule{{Kind: store.NGRuleKindWord, Value: "荒らし"}}
	posts := ngChainPosts()

	// 連鎖 OFF: 直接当たったレスだけや。子は残る。
	hidden := computeAboonSet(posts, rules, false)
	if len(hidden) != 1 || !hidden[2] {
		t.Fatalf("chain OFF: hidden = %v, want only {2}", hidden)
	}

	// 連鎖 ON: 子も孫も、隠れたレスへの返信の返信も隠れる。
	hidden = computeAboonSet(posts, rules, true)
	want := map[int]bool{2: true, 3: true, 4: true, 9: true}
	if len(hidden) != len(want) {
		t.Fatalf("chain ON: hidden = %v, want %v", hidden, want)
	}
	for n := range want {
		if !hidden[n] {
			t.Fatalf("chain ON: res %d should be hidden, got %v", n, hidden)
		}
	}
	// 見えるはずのレス (ネガティブコントロール): 普通のレスとその返信、
	// 存在せえへん番号への返信、後ろ向きアンカーのレス。
	for _, n := range []int{1, 5, 6, 7, 8} {
		if hidden[n] {
			t.Fatalf("chain ON: res %d must stay visible, got %v", n, hidden)
		}
	}
}

func TestApplyAboon(t *testing.T) {
	posts := []viewerPost{
		{Number: 1, BodyHTML: "one"},
		{Number: 2, BodyHTML: "two", Depth: 1, IsNew: true},
		{Number: 3, BodyHTML: "three"},
	}
	out, count := applyAboon(posts, map[int]bool{2: true})
	if count != 1 {
		t.Fatalf("count = %d, want 1", count)
	}
	if !out[1].Aboon || out[1].Number != 2 || out[1].Depth != 1 || !out[1].IsNew {
		t.Fatalf("aboon placeholder = %+v, want Aboon with Number 2 Depth 1 IsNew", out[1])
	}
	// タップ表示のため内容は残す (テンプレート側で hidden の div に入る)。
	if out[1].BodyHTML != "two" {
		t.Fatalf("aboon placeholder must keep the body for tap-to-reveal, got %q", out[1].BodyHTML)
	}
	if out[0].BodyHTML != "one" || out[2].BodyHTML != "three" {
		t.Fatal("non-hidden posts must be untouched")
	}
}
