package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// 履歴 (WishList 18) のストア側の確認や。読み込み履歴はスレごと
// に1行、書き込み履歴は投稿ごとに1行、どっちも 200 件で頭打ちや
func TestReadHistoryDedupesPerThread(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	if err := st.RecordRead(ctx, "user", "https://example.com/thread/1/", "スレ1"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}
	if err := st.RecordRead(ctx, "user", "https://example.com/thread/2/", "スレ2"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}
	// 同じスレをもう一回読んでも行は増えへん (最終閲覧時刻の更新だけや)
	if err := st.RecordRead(ctx, "user", "https://example.com/thread/1/", "スレ1改題"); err != nil {
		t.Fatalf("RecordRead again: %v", err)
	}

	count, err := st.CountReadHistory(ctx, "user")
	if err != nil {
		t.Fatalf("CountReadHistory: %v", err)
	}
	if count != 2 {
		t.Fatalf("read history count = %d, want 2 (deduped per thread)", count)
	}
	entries, err := st.ListReadHistory(ctx, "user", 10, 0)
	if err != nil {
		t.Fatalf("ListReadHistory: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	// 最後に読んだスレ1が先頭や
	if entries[0].URL != "https://example.com/thread/1/" {
		t.Errorf("first entry = %q, want thread 1 (most recently viewed)", entries[0].URL)
	}
	if entries[0].Title != "スレ1改題" {
		t.Errorf("first title = %q, want the updated title", entries[0].Title)
	}
}

func TestPostHistoryAppendsAndKeepsExcerpt(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	if err := st.RecordPost(ctx, "user", "https://example.com/thread/1/", "スレ1", "本文1"); err != nil {
		t.Fatalf("RecordPost: %v", err)
	}
	// 同じスレへの2回目の投稿は別行や (投稿ごとの履歴やからな)
	if err := st.RecordPost(ctx, "user", "https://example.com/thread/1/", "スレ1", "本文2"); err != nil {
		t.Fatalf("RecordPost again: %v", err)
	}

	count, err := st.CountPostHistory(ctx, "user")
	if err != nil {
		t.Fatalf("CountPostHistory: %v", err)
	}
	if count != 2 {
		t.Fatalf("post history count = %d, want 2", count)
	}
	entries, err := st.ListPostHistory(ctx, "user", 10, 0)
	if err != nil {
		t.Fatalf("ListPostHistory: %v", err)
	}
	if entries[0].Excerpt != "本文2" || entries[1].Excerpt != "本文1" {
		t.Errorf("excerpts = %q, %q, want 本文2 then 本文1 (newest first)", entries[0].Excerpt, entries[1].Excerpt)
	}
}

// 保持件数の頭打ちや: 201 件入れたら古い1件が捨てられて 200 件になるで
func TestHistoryRetentionCapsAt200(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	for i := 0; i < HistoryRetention+1; i++ {
		url := fmt.Sprintf("https://example.com/thread/%d/", i)
		if err := st.RecordRead(ctx, "user", url, fmt.Sprintf("スレ%d", i)); err != nil {
			t.Fatalf("RecordRead %d: %v", i, err)
		}
	}
	count, err := st.CountReadHistory(ctx, "user")
	if err != nil {
		t.Fatalf("CountReadHistory: %v", err)
	}
	if count != HistoryRetention {
		t.Fatalf("read history count = %d, want %d", count, HistoryRetention)
	}
	entries, err := st.ListReadHistory(ctx, "user", HistoryRetention, 0)
	if err != nil {
		t.Fatalf("ListReadHistory: %v", err)
	}
	for _, entry := range entries {
		if entry.URL == "https://example.com/thread/0/" {
			t.Errorf("oldest thread 0 survived the retention cap")
		}
	}

	for i := 0; i < HistoryRetention+1; i++ {
		if err := st.RecordPost(ctx, "user", "https://example.com/thread/1/", "スレ1", fmt.Sprintf("本文%d", i)); err != nil {
			t.Fatalf("RecordPost %d: %v", i, err)
		}
	}
	count, err = st.CountPostHistory(ctx, "user")
	if err != nil {
		t.Fatalf("CountPostHistory: %v", err)
	}
	if count != HistoryRetention {
		t.Fatalf("post history count = %d, want %d", count, HistoryRetention)
	}
	postEntries, err := st.ListPostHistory(ctx, "user", HistoryRetention, 0)
	if err != nil {
		t.Fatalf("ListPostHistory: %v", err)
	}
	if postEntries[len(postEntries)-1].Excerpt != "本文1" {
		t.Errorf("oldest surviving post = %q, want 本文1 (本文0 pruned)", postEntries[len(postEntries)-1].Excerpt)
	}
}

// ページングや: 3 件あって 2 件ずつ取ったら、1ページ目が新しい2件、
// 2ページ目が残り1件や
func TestHistoryPagination(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	for i := 1; i <= 3; i++ {
		if err := st.RecordRead(ctx, "user", fmt.Sprintf("https://example.com/thread/%d/", i), fmt.Sprintf("スレ%d", i)); err != nil {
			t.Fatalf("RecordRead %d: %v", i, err)
		}
	}
	first, err := st.ListReadHistory(ctx, "user", 2, 0)
	if err != nil {
		t.Fatalf("ListReadHistory page 1: %v", err)
	}
	second, err := st.ListReadHistory(ctx, "user", 2, 2)
	if err != nil {
		t.Fatalf("ListReadHistory page 2: %v", err)
	}
	if len(first) != 2 || len(second) != 1 {
		t.Fatalf("pages = %d, %d entries, want 2, 1", len(first), len(second))
	}
	if !strings.HasSuffix(first[0].URL, "/3/") || !strings.HasSuffix(second[0].URL, "/1/") {
		t.Errorf("pagination order wrong: first %q, second %q", first[0].URL, second[0].URL)
	}
}

// 履歴はユーザー別や: 別ユーザーの分は見えへん
func TestHistoryIsPerUser(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	if err := st.RecordRead(ctx, "alice", "https://example.com/thread/1/", "スレ1"); err != nil {
		t.Fatalf("RecordRead alice: %v", err)
	}
	count, err := st.CountReadHistory(ctx, "bob")
	if err != nil {
		t.Fatalf("CountReadHistory bob: %v", err)
	}
	if count != 0 {
		t.Errorf("bob read history = %d, want 0", count)
	}
}
