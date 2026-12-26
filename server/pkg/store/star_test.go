package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/syncxml"
)

func TestSetThreadStar(t *testing.T) {
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	prevNow := nowFunc
	defer func() { nowFunc = prevNow }()
	setNow := func(v time.Time) {
		nowFunc = func() time.Time { return v }
	}

	ctx := context.Background()
	const (
		urlA = "https://example.com/test/read.cgi/board/101/"
		urlB = "https://example.com/test/read.cgi/board/102/"
	)

	t1 := time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)
	setNow(t1)
	seedReq := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: urlA, Title: "thread A", Read: 1, Now: 1, Count: 10},
			{ID: "2", URL: urlB, Title: "thread B", Read: 2, Now: 2, Count: 10},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{
			{Name: "★", IDList: "1"},
			{Name: "メモ", IDList: "2"},
		}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "user", seedReq, 30); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	initClient, err := st.GetClientInfo(ctx, "user")
	if err != nil {
		t.Fatalf("GetClientInfo initial: %v", err)
	}
	initUpdatedAt := getThreadUpdatedAt(t, st, "user", urlA)
	initSync := initClient.SyncNumber
	initLastSyncAt := initClient.LastSyncAt

	// 全ランク 0〜5 が期待する星文字列になること、Sync とカウンタが進み
	// updated_at と last_sync_at が変わらないことを確認する。
	wantDirs := []string{"☆", "★", "★★", "★★★", "★★★★", "★★★★★"}
	t2 := time.Date(2026, 4, 4, 13, 0, 0, 0, time.Local)
	setNow(t2)
	prevSync := initSync
	for rank, wantDir := range wantDirs {
		updated, err := st.SetThreadStar(ctx, "user", urlA, rank)
		if err != nil || !updated {
			t.Fatalf("SetThreadStar(rank=%d) = (%v, %v), want (true, nil)", rank, updated, err)
		}
		rec, found, err := st.GetThread(ctx, "user", urlA)
		if err != nil || !found {
			t.Fatalf("GetThread after rank=%d: found=%v err=%v", rank, found, err)
		}
		if rec.Dir != wantDir {
			t.Fatalf("rank=%d dir = %q, want %q", rank, rec.Dir, wantDir)
		}
		if rec.UpdatedAt != initUpdatedAt {
			t.Fatalf("rank=%d updated_at = %q, want unchanged %q", rank, rec.UpdatedAt, initUpdatedAt)
		}
		client, err := st.GetClientInfo(ctx, "user")
		if err != nil {
			t.Fatalf("GetClientInfo after rank=%d: %v", rank, err)
		}
		if rec.Sync != prevSync+1 || client.SyncNumber != prevSync+1 {
			t.Fatalf("rank=%d sync mismatch: thread=%d client=%d, want %d", rank, rec.Sync, client.SyncNumber, prevSync+1)
		}
		prevSync = client.SyncNumber
		if client.LastSyncAt != initLastSyncAt {
			t.Fatalf("rank=%d last_sync_at = %q, want unchanged %q", rank, client.LastSyncAt, initLastSyncAt)
		}
	}

	// 同じランクへの再設定は sync も updated_at も進めない。
	updated, err := st.SetThreadStar(ctx, "user", urlA, 5)
	if err != nil || !updated {
		t.Fatalf("SetThreadStar same rank = (%v, %v), want (true, nil)", updated, err)
	}
	clientAfterSame, _ := st.GetClientInfo(ctx, "user")
	if clientAfterSame.SyncNumber != prevSync {
		t.Fatalf("same rank bumped client sync: %d -> %d", prevSync, clientAfterSame.SyncNumber)
	}
	if got := getThreadUpdatedAt(t, st, "user", urlA); got != initUpdatedAt {
		t.Fatalf("same rank changed updated_at = %q, want %q", got, initUpdatedAt)
	}

	// カスタム Dir から星ランクへ変更できること。
	updated, err = st.SetThreadStar(ctx, "user", urlB, 2)
	if err != nil || !updated {
		t.Fatalf("SetThreadStar custom dir = (%v, %v), want (true, nil)", updated, err)
	}
	recB, _, _ := st.GetThread(ctx, "user", urlB)
	if recB.Dir != "★★" {
		t.Fatalf("custom dir after change = %q, want ★★", recB.Dir)
	}
	prevSync = recB.Sync

	// 範囲外ランクは ErrInvalidStarRank で拒否され DB は変わらない。
	for _, badRank := range []int{-1, 6, 99} {
		updated, err := st.SetThreadStar(ctx, "user", urlA, badRank)
		if !errors.Is(err, ErrInvalidStarRank) || updated {
			t.Fatalf("SetThreadStar(rank=%d) = (%v, %v), want (false, ErrInvalidStarRank)", badRank, updated, err)
		}
	}
	recA, _, _ := st.GetThread(ctx, "user", urlA)
	if recA.Dir != "★★★★★" {
		t.Fatalf("after invalid rank: dir = %q, want unchanged ★★★★★", recA.Dir)
	}

	// 対象なし・空 URL は変更なし (false, nil) を返す。
	for _, missingURL := range []string{"", "   ", "https://example.com/test/read.cgi/board/999/"} {
		updated, err := st.SetThreadStar(ctx, "user", missingURL, 3)
		if err != nil || updated {
			t.Fatalf("SetThreadStar(%q) = (%v, %v), want (false, nil)", missingURL, updated, err)
		}
	}
	clientAfterMissing, _ := st.GetClientInfo(ctx, "user")
	if clientAfterMissing.SyncNumber != prevSync {
		t.Fatalf("missing URL bumped client sync: %d -> %d", prevSync, clientAfterMissing.SyncNumber)
	}

	// ユーザー分離: bob からは user のスレを変更できない。
	updated, err = st.SetThreadStar(ctx, "bob", urlA, 0)
	if err != nil || updated {
		t.Fatalf("SetThreadStar(bob) = (%v, %v), want (false, nil)", updated, err)
	}
	recA, _, _ = st.GetThread(ctx, "user", urlA)
	if recA.Dir != "★★★★★" {
		t.Fatalf("bob modified user thread dir = %q", recA.Dir)
	}
}

func TestReplaceSnapshotStarSyncScenarios(t *testing.T) {
	prevNow := nowFunc
	defer func() { nowFunc = prevNow }()
	setNow := func(v time.Time) {
		nowFunc = func() time.Time { return v }
	}

	ctx := context.Background()
	const threadURL = "https://example.com/test/read.cgi/board/500/"

	t.Run("scenario_a_server_change_wins_on_stale_sync", func(t *testing.T) {
		st := openTestStore(t)
		t.Cleanup(func() { _ = st.Close() })

		t1 := time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)
		setNow(t1)
		_, state1, err := st.ReplaceSnapshot(ctx, "user", syncxml.Request{
			SyncNumber: 0,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: threadURL, Title: "star test", Read: 1, Now: 1, Count: 5},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
		}, 30)
		if err != nil {
			t.Fatalf("seed ReplaceSnapshot: %v", err)
		}
		updated1 := getThreadUpdatedAt(t, st, "user", threadURL)

		t2 := time.Date(2026, 4, 4, 13, 0, 0, 0, time.Local)
		setNow(t2)
		if updated, err := st.SetThreadStar(ctx, "user", threadURL, 4); err != nil || !updated {
			t.Fatalf("SetThreadStar: updated=%v err=%v", updated, err)
		}
		if got := getThreadUpdatedAt(t, st, "user", threadURL); got != updated1 {
			t.Fatalf("SetThreadStar changed updated_at = %q, want %q", got, updated1)
		}

		// 古い Dir と古い sync_number を送る。
		records, state2, err := st.ReplaceSnapshot(ctx, "user", syncxml.Request{
			SyncNumber: state1.SyncNumber,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: threadURL, Title: "star test", Read: 1, Now: 1, Count: 5},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
		}, 30)
		if err != nil {
			t.Fatalf("stale ReplaceSnapshot: %v", err)
		}
		if len(records) != 1 {
			t.Fatalf("records = %d, want 1", len(records))
		}
		if records[0].Dir != "★★★★" {
			t.Fatalf("response dir = %q, want ★★★★", records[0].Dir)
		}
		if records[0].State != "u" {
			t.Fatalf("response state = %q, want u", records[0].State)
		}
		stored, _, _ := st.GetThread(ctx, "user", threadURL)
		if stored.Dir != "★★★★" {
			t.Fatalf("stored dir = %q, want ★★★★", stored.Dir)
		}
		if stored.UpdatedAt != updated1 {
			t.Fatalf("updated_at changed on star conflict = %q, want %q", stored.UpdatedAt, updated1)
		}

		// 両側で同時変更した場合もサーバー値が勝ち、"u" で押し戻す。
		if updated, err := st.SetThreadStar(ctx, "user", threadURL, 5); err != nil || !updated {
			t.Fatalf("SetThreadStar 5: updated=%v err=%v", updated, err)
		}
		records, state3, err := st.ReplaceSnapshot(ctx, "user", syncxml.Request{
			SyncNumber: state2.SyncNumber,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: threadURL, Title: "star test", Read: 1, Now: 1, Count: 5},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★★", IDList: "1"}}},
		}, 30)
		if err != nil {
			t.Fatalf("concurrent ReplaceSnapshot: %v", err)
		}
		if records[0].Dir != "★★★★★" || records[0].State != "u" {
			t.Fatalf("concurrent conflict = (%q, %q), want (★★★★★, u)", records[0].Dir, records[0].State)
		}

		// 最新 sync_number を受け取った後のクライアント側星変更は勝つ。
		records, _, err = st.ReplaceSnapshot(ctx, "user", syncxml.Request{
			SyncNumber: state3.SyncNumber,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: threadURL, Title: "star test", Read: 1, Now: 1, Count: 5},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★★", IDList: "1"}}},
		}, 30)
		if err != nil {
			t.Fatalf("follow-up ReplaceSnapshot: %v", err)
		}
		if records[0].Dir != "★★" {
			t.Fatalf("follow-up client dir = %q, want ★★", records[0].Dir)
		}
	})

	t.Run("scenario_b_client_change_wins_without_server_change", func(t *testing.T) {
		st := openTestStore(t)
		t.Cleanup(func() { _ = st.Close() })

		t1 := time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)
		setNow(t1)
		_, state1, err := st.ReplaceSnapshot(ctx, "user", syncxml.Request{
			SyncNumber: 0,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: threadURL, Title: "star test", Read: 1, Now: 1, Count: 5},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
		}, 30)
		if err != nil {
			t.Fatalf("seed ReplaceSnapshot: %v", err)
		}
		updated1 := getThreadUpdatedAt(t, st, "user", threadURL)

		t2 := time.Date(2026, 4, 4, 13, 0, 0, 0, time.Local)
		setNow(t2)
		records, _, err := st.ReplaceSnapshot(ctx, "user", syncxml.Request{
			SyncNumber: state1.SyncNumber,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: threadURL, Title: "star test", Read: 1, Now: 1, Count: 5},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★★★", IDList: "1"}}},
		}, 30)
		if err != nil {
			t.Fatalf("client star change ReplaceSnapshot: %v", err)
		}
		if len(records) != 1 || records[0].Dir != "★★★" {
			t.Fatalf("records = %+v, want dir ★★★", records)
		}
		stored, _, _ := st.GetThread(ctx, "user", threadURL)
		if stored.Dir != "★★★" {
			t.Fatalf("stored dir = %q, want ★★★", stored.Dir)
		}
		if stored.UpdatedAt != updated1 {
			t.Fatalf("client star change updated_at = %q, want unchanged %q", stored.UpdatedAt, updated1)
		}
	})

	t.Run("scenario_c_normal_sync_without_star_change", func(t *testing.T) {
		st := openTestStore(t)
		t.Cleanup(func() { _ = st.Close() })

		t1 := time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)
		setNow(t1)
		_, state1, err := st.ReplaceSnapshot(ctx, "user", syncxml.Request{
			SyncNumber: 0,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: threadURL, Title: "star test", Read: 1, Now: 1, Count: 5},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★★", IDList: "1"}}},
		}, 30)
		if err != nil {
			t.Fatalf("seed ReplaceSnapshot: %v", err)
		}

		t2 := time.Date(2026, 4, 4, 13, 0, 0, 0, time.Local)
		setNow(t2)
		records, _, err := st.ReplaceSnapshot(ctx, "user", syncxml.Request{
			SyncNumber: state1.SyncNumber,
			Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
				{ID: "1", URL: threadURL, Title: "star test", Read: 5, Now: 5, Count: 5},
			}},
			ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★★", IDList: "1"}}},
		}, 30)
		if err != nil {
			t.Fatalf("normal ReplaceSnapshot: %v", err)
		}
		if len(records) != 1 || records[0].Dir != "★★" || records[0].Read != 5 || records[0].State != "a" {
			t.Fatalf("normal sync record = %+v, want dir=★★ read=5 state=a", records)
		}
		stored, _, _ := st.GetThread(ctx, "user", threadURL)
		if stored.Dir != "★★" || stored.Read != 5 {
			t.Fatalf("stored = %+v, want dir=★★ read=5", stored)
		}
	})
}
