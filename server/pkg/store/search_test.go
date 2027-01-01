package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListKnownSearchThreadsPriorityDedupeAndIsolation(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	t.Cleanup(func() { _ = st.Close() })

	origNow := nowFunc
	t.Cleanup(func() { nowFunc = origNow })

	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	favOld := "https://eagle.5ch.io/test/read.cgi/livejupiter/1000000001/"
	favNew := "https://eagle.5ch.io/test/read.cgi/livejupiter/1000000002/"
	trashOnly := "https://eagle.5ch.io/test/read.cgi/livejupiter/1000000003/"
	trashAndHist := "https://eagle.5ch.io/test/read.cgi/livejupiter/1000000004/"
	histOnly := "https://eagle.5ch.io/test/read.cgi/livejupiter/1000000005/"
	otherUserFav := "https://eagle.5ch.io/test/read.cgi/livejupiter/2000000001/"
	otherUserHist := "https://eagle.5ch.io/test/read.cgi/livejupiter/2000000002/"

	// alice のデータ。
	nowFunc = func() time.Time { return base.Add(1 * time.Minute) }
	if _, err := st.AddThread(ctx, "alice", favOld, "Fav Old", "★", 10); err != nil {
		t.Fatalf("AddThread favOld: %v", err)
	}
	if err := st.RecordRead(ctx, "alice", favOld, "Fav Old"); err != nil {
		t.Fatalf("RecordRead favOld: %v", err)
	}

	nowFunc = func() time.Time { return base.Add(2 * time.Minute) }
	if _, err := st.AddThread(ctx, "alice", favNew, "Fav New", "★", 1000); err != nil {
		t.Fatalf("AddThread favNew: %v", err)
	}

	nowFunc = func() time.Time { return base.Add(3 * time.Minute) }
	if _, err := st.AddThread(ctx, "alice", trashOnly, "Trash Only", "★", 50); err != nil {
		t.Fatalf("AddThread trashOnly: %v", err)
	}
	if _, err := st.DeleteThread(ctx, "alice", trashOnly); err != nil {
		t.Fatalf("DeleteThread trashOnly: %v", err)
	}

	nowFunc = func() time.Time { return base.Add(4 * time.Minute) }
	if _, err := st.AddThread(ctx, "alice", trashAndHist, "Trash+Hist", "★", 20); err != nil {
		t.Fatalf("AddThread trashAndHist: %v", err)
	}
	if _, err := st.DeleteThread(ctx, "alice", trashAndHist); err != nil {
		t.Fatalf("DeleteThread trashAndHist: %v", err)
	}

	nowFunc = func() time.Time { return base.Add(5 * time.Minute) }
	if err := st.RecordRead(ctx, "alice", histOnly, "Hist Only"); err != nil {
		t.Fatalf("RecordRead histOnly: %v", err)
	}

	// trashAndHist の履歴時刻を最新にしてゴミ箱バッジ維持＋時刻採用を確認。
	nowFunc = func() time.Time { return base.Add(6 * time.Minute) }
	if err := st.RecordRead(ctx, "alice", trashAndHist, "Trash+Hist Newer"); err != nil {
		t.Fatalf("RecordRead trashAndHist: %v", err)
	}

	// bob のデータ（alice に混入してはならない）。
	if _, err := st.AddThread(ctx, "bob", otherUserFav, "Bob Fav", "★", 5); err != nil {
		t.Fatalf("AddThread bob: %v", err)
	}
	if err := st.RecordRead(ctx, "bob", otherUserHist, "Bob Hist"); err != nil {
		t.Fatalf("RecordRead bob: %v", err)
	}

	got, err := st.ListKnownSearchThreads(ctx, "alice")
	if err != nil {
		t.Fatalf("ListKnownSearchThreads alice: %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("len(got) = %d, want 5: %+v", len(got), got)
	}

	wantOrder := []struct {
		url    string
		origin KnownThreadOrigin
		fav    bool
		dead   bool
	}{
		{favNew, KnownThreadFavorite, true, true},
		{favOld, KnownThreadFavorite, true, false},
		{trashAndHist, KnownThreadTrash, false, false},
		{histOnly, KnownThreadHistory, false, false},
		{trashOnly, KnownThreadTrash, false, false},
	}
	for i, w := range wantOrder {
		if got[i].URL != w.url || got[i].Origin != w.origin || got[i].IsFavorite != w.fav || got[i].IsDead != w.dead {
			t.Fatalf("got[%d] = %+v, want %+v", i, got[i], w)
		}
	}

	bobGot, err := st.ListKnownSearchThreads(ctx, "bob")
	if err != nil {
		t.Fatalf("ListKnownSearchThreads bob: %v", err)
	}
	if len(bobGot) != 2 {
		t.Fatalf("len(bobGot) = %d, want 2: %+v", len(bobGot), bobGot)
	}
}

func TestListKnownSearchThreadsDoesNotCreateDailyReadDB(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "monasync.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if _, err := st.AddThread(ctx, "carol", "https://eagle.5ch.io/test/read.cgi/livejupiter/1000000099/", "Carol Thread", "★", 1); err != nil {
		t.Fatalf("AddThread: %v", err)
	}

	got, err := st.ListKnownSearchThreads(ctx, "carol")
	if err != nil {
		t.Fatalf("ListKnownSearchThreads: %v", err)
	}
	if len(got) != 1 || got[0].Origin != KnownThreadFavorite {
		t.Fatalf("got = %+v", got)
	}

	readDir := filepath.Join(dir, "monasync_read")
	entries, err := os.ReadDir(readDir)
	if err == nil && len(entries) > 0 {
		t.Fatalf("expected no daily read DB files created, got %v", entries)
	}
}
