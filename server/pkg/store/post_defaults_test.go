package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPostDefaultsPriorityEmptyOverrideAndRelocation(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	boardOld := "https://eagle.5ch.net/livejupiter/"
	threadNew := "https://swallow.5ch.io/test/read.cgi/livejupiter/1700000001/"
	pinkThread := "https://mercury.bbspink.com/test/read.cgi/livejupiter/1700000002/"

	// 板別デフォルト設定（5ch.net で保存）。
	if err := st.SetBoardPostDefault(ctx, "alice", boardOld, "", "sage", ""); err != nil {
		t.Fatalf("SetBoardPostDefault: %v", err)
	}

	// 5ch.io へ移転後の URL でも板別デフォルトが効く。
	got, err := st.ResolvePostDefaultForThread(ctx, "alice", threadNew)
	if err != nil {
		t.Fatalf("ResolvePostDefaultForThread board: %v", err)
	}
	if got.AppliedScope != PostDefaultScopeBoard || got.Name != "" || got.Mail != "sage" || !got.HasBoardDefault || got.HasThreadDefault {
		t.Fatalf("unexpected board default: %+v", got)
	}

	// BBSPINK の同名板とは分離されていること。
	gotPink, err := st.ResolvePostDefaultForThread(ctx, "alice", pinkThread)
	if err != nil {
		t.Fatalf("ResolvePostDefaultForThread pink: %v", err)
	}
	if gotPink.AppliedScope != PostDefaultScopeNone || gotPink.HasBoardDefault {
		t.Fatalf("bbspink leaked 5ch default: %+v", gotPink)
	}

	// スレ別デフォルトで意図的な空欄（age 運用）を上書きできる。
	if err := st.SetThreadPostDefault(ctx, "alice", threadNew, "コテハン", "", "野球スレ"); err != nil {
		t.Fatalf("SetThreadPostDefault: %v", err)
	}
	gotThread, err := st.ResolvePostDefaultForThread(ctx, "alice", threadNew)
	if err != nil {
		t.Fatalf("ResolvePostDefaultForThread thread: %v", err)
	}
	if gotThread.AppliedScope != PostDefaultScopeThread || gotThread.Name != "コテハン" || gotThread.Mail != "" || !gotThread.HasBoardDefault || !gotThread.HasThreadDefault {
		t.Fatalf("unexpected thread override: %+v", gotThread)
	}

	// 次スレ（?next=）は元スレのスレ別デフォルトを引き継ぐ。
	gotNext, err := st.ResolvePostDefaultForNewThread(ctx, "alice", "https://swallow.5ch.io/livejupiter/", threadNew)
	if err != nil {
		t.Fatalf("ResolvePostDefaultForNewThread next: %v", err)
	}
	if gotNext.AppliedScope != PostDefaultScopeThread || gotNext.Name != "コテハン" || gotNext.Mail != "" || !gotNext.HasBoardDefault || gotNext.HasThreadDefault {
		t.Fatalf("unexpected next thread default: %+v", gotNext)
	}

	// マルチユーザー分離: bob には見えない。
	gotBob, err := st.ResolvePostDefaultForThread(ctx, "bob", threadNew)
	if err != nil || gotBob.AppliedScope != PostDefaultScopeNone {
		t.Fatalf("bob leaked alice default: %+v err=%v", gotBob, err)
	}

	// スレ別削除後は板別へ復帰する。
	deleted, err := st.DeleteThreadPostDefault(ctx, "alice", threadNew)
	if err != nil || !deleted {
		t.Fatalf("DeleteThreadPostDefault: deleted=%v err=%v", deleted, err)
	}
	gotReverted, err := st.ResolvePostDefaultForThread(ctx, "alice", threadNew)
	if err != nil || gotReverted.AppliedScope != PostDefaultScopeBoard || gotReverted.Mail != "sage" {
		t.Fatalf("expected revert to board default, got %+v err=%v", gotReverted, err)
	}

	// 板別も消すと settings 行自体が掃除される。
	if _, err := st.DeleteBoardPostDefault(ctx, "alice", "5ch:livejupiter"); err != nil {
		t.Fatalf("DeleteBoardPostDefault: %v", err)
	}
	if _, found, err := st.GetSetting(ctx, "alice", SettingPostDefaults); err != nil || found {
		t.Fatalf("expected empty post_defaults row removed: found=%v err=%v", found, err)
	}
}

func TestPostDefaultsSanitizeValidationAndLimits(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	origNow := nowFunc
	t.Cleanup(func() { nowFunc = origNow })
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// 制御文字（C0/DEL）除去・前後空白維持。
	if err := st.SetBoardPostDefault(ctx, "alice", "https://eagle.5ch.io/testboard/", " 名\x01\r\n無\x1fし\x00\x7f ", " sage\n", ""); err != nil {
		t.Fatalf("SetBoardPostDefault sanitize: %v", err)
	}
	got, _ := st.ResolvePostDefaultForThread(ctx, "alice", "https://eagle.5ch.io/test/read.cgi/testboard/1700000001/")
	if got.Name != " 名無し " || got.Mail != " sage" {
		t.Fatalf("unexpected sanitized value: %+v", got)
	}

	// 128 文字超エラー。
	tooLong := strings.Repeat("あ", MaxPostDefaultFieldRunes+1)
	if err := st.SetBoardPostDefault(ctx, "alice", "https://eagle.5ch.io/testboard/", tooLong, "", ""); !errors.Is(err, ErrPostDefaultTooLong) {
		t.Fatalf("expected ErrPostDefaultTooLong, got %v", err)
	}
	if err := st.SetBoardPostDefault(ctx, "alice", "javascript:alert(1)", "a", "b", ""); !errors.Is(err, ErrInvalidPostDefaultTarget) {
		t.Fatalf("expected ErrInvalidPostDefaultTarget, got %v", err)
	}

	// 板別上限 100 件剪定。
	for i := 0; i < MaxBoardPostDefaults+5; i++ {
		nowFunc = func() time.Time { return base.Add(time.Duration(i) * time.Second) }
		u := fmt.Sprintf("https://eagle.5ch.io/b%03d/", i)
		if err := st.SetBoardPostDefault(ctx, "alice", u, fmt.Sprintf("n%d", i), "sage", ""); err != nil {
			t.Fatalf("SetBoardPostDefault %d: %v", i, err)
		}
	}
	boards, _, err := st.ListPostDefaults(ctx, "alice")
	if err != nil {
		t.Fatalf("ListPostDefaults boards: %v", err)
	}
	if len(boards) != MaxBoardPostDefaults {
		t.Fatalf("len(boards) = %d, want %d", len(boards), MaxBoardPostDefaults)
	}

	// スレ別上限 200 件剪定（お気に入りスレは非お気に入りより優先して残る）。
	favURL := "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000000/"
	nowFunc = func() time.Time { return base }
	if _, err := st.AddThread(ctx, "alice", favURL, "Favorite Old", "★", 10); err != nil {
		t.Fatalf("AddThread fav: %v", err)
	}
	if err := st.SetThreadPostDefault(ctx, "alice", favURL, "FavName", "sage", "Favorite Old"); err != nil {
		t.Fatalf("SetThreadPostDefault fav: %v", err)
	}
	for i := 1; i <= MaxThreadPostDefaults+2; i++ {
		nowFunc = func() time.Time { return base.Add(time.Duration(i) * time.Second) }
		u := fmt.Sprintf("https://eagle.5ch.io/test/read.cgi/livejupiter/%d/", 1700000000+i)
		if err := st.SetThreadPostDefault(ctx, "alice", u, fmt.Sprintf("t%d", i), "", ""); err != nil {
			t.Fatalf("SetThreadPostDefault %d: %v", i, err)
		}
	}
	_, threads, err := st.ListPostDefaults(ctx, "alice")
	if err != nil {
		t.Fatalf("ListPostDefaults threads: %v", err)
	}
	if len(threads) != MaxThreadPostDefaults {
		t.Fatalf("len(threads) = %d, want %d", len(threads), MaxThreadPostDefaults)
	}
	favResolved, _ := st.ResolvePostDefaultForThread(ctx, "alice", favURL)
	if !favResolved.HasThreadDefault || favResolved.Name != "FavName" {
		t.Fatalf("expected favorite thread default preserved during pruning, got %+v", favResolved)
	}
}

func TestPostDefaultsTrashKeepRestoreAndPurgeCleanup(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	u := "https://eagle.5ch.io/test/read.cgi/livejupiter/1700005001/"
	if _, err := st.AddThread(ctx, "alice", u, "ライフサイクルスレ", "★", 5); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	if err := st.SetThreadPostDefault(ctx, "alice", u, "固定名", "sage", "ライフサイクルスレ"); err != nil {
		t.Fatalf("SetThreadPostDefault: %v", err)
	}

	// ゴミ箱移動では保持。
	if _, err := st.DeleteThread(ctx, "alice", u); err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}
	afterTrash, _ := st.ResolvePostDefaultForThread(ctx, "alice", u)
	if !afterTrash.HasThreadDefault || afterTrash.Name != "固定名" {
		t.Fatalf("expected thread default kept in trash, got %+v", afterTrash)
	}

	// 復元で再び有効。
	if _, err := st.RestoreThread(ctx, "alice", u); err != nil {
		t.Fatalf("RestoreThread: %v", err)
	}
	afterRestore, _ := st.ResolvePostDefaultForThread(ctx, "alice", u)
	if !afterRestore.HasThreadDefault || afterRestore.Name != "固定名" {
		t.Fatalf("expected thread default kept after restore, got %+v", afterRestore)
	}

	// ゴミ箱移動 → 完全削除で連動消去。
	if _, err := st.DeleteThread(ctx, "alice", u); err != nil {
		t.Fatalf("DeleteThread 2: %v", err)
	}
	if purged, err := st.PurgeTrashedThread(ctx, "alice", u); err != nil || !purged {
		t.Fatalf("PurgeTrashedThread: purged=%v err=%v", purged, err)
	}
	afterPurge, _ := st.ResolvePostDefaultForThread(ctx, "alice", u)
	if afterPurge.HasThreadDefault {
		t.Fatalf("expected thread default purged with trashed thread, got %+v", afterPurge)
	}
}
