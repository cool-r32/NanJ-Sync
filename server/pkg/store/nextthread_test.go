package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/syncxml"
)

func TestAutoNextThreadSettingAndInheritance(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// 既定は ON。
	enabled, err := st.AutoNextThreadEnabled(ctx, "alice")
	if err != nil || !enabled {
		t.Fatalf("default AutoNextThreadEnabled = %v (err=%v), want true", enabled, err)
	}
	if err := st.SetAutoNextThreadEnabled(ctx, "alice", false); err != nil {
		t.Fatalf("SetAutoNextThreadEnabled(false): %v", err)
	}
	if enabled, err := st.AutoNextThreadEnabled(ctx, "alice"); err != nil || enabled {
		t.Fatalf("AutoNextThreadEnabled after false = %v (err=%v), want false", enabled, err)
	}

	// 元スレ（★★★・フォルダ「雑談」）を用意。
	srcURL := "https://egg.5ch.io/test/read.cgi/software/1700000001/"
	nextURL := "https://egg.5ch.io/test/read.cgi/software/1700000002/"
	if _, err := st.AddThread(ctx, "alice", srcURL, "開発スレ Part1", "★★★", 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MoveThreadToFolder(ctx, "alice", srcURL, "雑談"); err != nil {
		t.Fatal(err)
	}

	// 削除同期 ON にしておく。
	if err := st.SetDeletionSyncEnabled(ctx, "alice", true); err != nil {
		t.Fatal(err)
	}
	initReq := makeSyncReq(10, 0, []syncxml.RequestThread{
		{ID: "1", URL: srcURL, Title: "開発スレ Part1", Read: 1000, Now: 1000, Count: 1000},
	}, []syncxml.RequestDir{{Name: "★★★", IDList: "1"}})
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", initReq, 30); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := st.GetClientInfo(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	res, err := st.RegisterAutoNextThread(ctx, "alice", srcURL, nextURL, "開発スレ Part2", 45)
	if err != nil {
		t.Fatalf("RegisterAutoNextThread: %v", err)
	}
	if res.Outcome != AutoNextAdded || res.NextURL != nextURL {
		t.Fatalf("unexpected result: %+v", res)
	}

	// 星・フォルダ・server_added・ShowAutoNextBadge の検証。
	gotNext, found, err := st.GetThread(ctx, "alice", nextURL)
	if err != nil || !found {
		t.Fatalf("GetThread(next): found=%v err=%v", found, err)
	}
	if gotNext.Dir != "★★★" || gotNext.Folder != "雑談" || !gotNext.ServerAdded || gotNext.Count != 45 || gotNext.Read != 0 {
		t.Fatalf("unexpected auto-added thread: %+v", gotNext)
	}
	if !gotNext.ShowAutoNextBadge() {
		t.Fatalf("expected ShowAutoNextBadge=true when Read==0")
	}
	gotSrc, found, err := st.GetThread(ctx, "alice", srcURL)
	if err != nil || !found || gotSrc.NextThreadURL != nextURL {
		t.Fatalf("source NextThreadURL = %q (found=%v err=%v), want %q", gotSrc.NextThreadURL, found, err, nextURL)
	}

	// 次回同期（削除同期 ON・次スレ未含有）でも再削除されず s="a" で端末へ押し戻される。
	// また thread_next_links も同期を跨いで保持される。
	afterReq := makeSyncReq(10, beforeInfo.SyncNumber, []syncxml.RequestThread{
		{ID: "1", URL: srcURL, Title: "開発スレ Part1", Read: 1000, Now: 1000, Count: 1000},
	}, []syncxml.RequestDir{{Name: "★★★", IDList: "1"}})
	records, _, err := st.ReplaceSnapshot(ctx, "alice", afterReq, 30)
	if err != nil {
		t.Fatalf("post-add sync: %v", err)
	}
	var syncedNext ThreadRecord
	for _, r := range records {
		if r.URL == nextURL {
			syncedNext = r
		}
	}
	if syncedNext.URL == "" || syncedNext.State != "a" || !syncedNext.ServerAdded || syncedNext.Dir != "★★★" || syncedNext.Folder != "雑談" {
		t.Fatalf("auto-added thread not pushed properly on sync: %+v", syncedNext)
	}

	// 既読が進む（Read > 0）と自動追加バッジが消える。
	if _, err := st.UpdateThreadProgress(ctx, "alice", nextURL, 10, 10, 45); err != nil {
		t.Fatal(err)
	}
	readNext, _, err := st.GetThread(ctx, "alice", nextURL)
	if err != nil {
		t.Fatal(err)
	}
	if readNext.ShowAutoNextBadge() {
		t.Fatalf("expected ShowAutoNextBadge=false when Read>0")
	}
}

func TestAutoNextThreadRetryWindowAndTrashNonResurrection(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	origNow := nowFunc
	t.Cleanup(func() { nowFunc = origNow })
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return base }

	srcMiss := "https://egg.5ch.io/test/read.cgi/software/1700000010/"
	if err := st.RecordNextThreadMiss(ctx, "alice", srcMiss); err != nil {
		t.Fatal(err)
	}
	links, err := st.ListThreadNextLinks(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !links[srcMiss].ShouldSearch(base.Add(13*24*time.Hour), false) {
		t.Fatalf("should retry within 14 days")
	}
	if links[srcMiss].ShouldSearch(base.Add(15*24*time.Hour), false) {
		t.Fatalf("should stop bulk retry after 14 days")
	}
	if !links[srcMiss].ShouldSearch(base.Add(15*24*time.Hour), true) {
		t.Fatalf("single check forceRetry should allow retry past 14 days")
	}

	// 既にゴミ箱にあるスレ（5ch.net / 5ch.io ドメイン差あり）は絶対に復活させない。
	srcTrash := "https://egg.5ch.io/test/read.cgi/software/1700000020/"
	trashedNetURL := "https://egg.5ch.net/test/read.cgi/software/1700000021/"
	nextIoURL := "https://egg.5ch.io/test/read.cgi/software/1700000021/"
	if _, err := st.AddThread(ctx, "alice", srcTrash, "開発スレ Part1", "★", 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddThread(ctx, "alice", trashedNetURL, "開発スレ Part2", "★", 50); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteThread(ctx, "alice", trashedNetURL); err != nil {
		t.Fatal(err)
	}
	res, err := st.RegisterAutoNextThread(ctx, "alice", srcTrash, nextIoURL, "開発スレ Part2", 50)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != AutoNextAlreadyTrashed {
		t.Fatalf("outcome = %v, want AutoNextAlreadyTrashed", res.Outcome)
	}
	if _, found, err := st.GetThread(ctx, "alice", nextIoURL); err != nil || found {
		t.Fatalf("trashed thread must NOT be resurrected: found=%v err=%v", found, err)
	}
	links, _ = st.ListThreadNextLinks(ctx, "alice")
	if !links[srcTrash].Resolved || links[srcTrash].AutoAdded {
		t.Fatalf("unexpected link state for trashed target: %+v", links[srcTrash])
	}
}

// 必須検証 (1): スナップショット復元で孤立した解決済み thread_next_links 行だけが消え
// （CanonicalThreadIdentity 照合、未解決行と復元後に存在する解決済み行は維持）、
// その後再び次スレが自動追加できること。
func TestSnapshotRestoreCleansOrphanedNextLinks(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	srcOrphan := "https://egg.5ch.io/test/read.cgi/software/1700001001/"
	nextOrphan := "https://egg.5ch.io/test/read.cgi/software/1700001002/"
	srcKeptFav := "https://egg.5ch.io/test/read.cgi/software/1700002001/"
	nextKeptFavIO := "https://egg.5ch.io/test/read.cgi/software/1700002002/"
	nextKeptFavNet := "https://egg.5ch.net/test/read.cgi/software/1700002002/"
	srcKeptTrash := "https://egg.5ch.io/test/read.cgi/software/1700003001/"
	nextKeptTrash := "https://egg.5ch.io/test/read.cgi/software/1700003002/"
	srcUnresolved := "https://egg.5ch.io/test/read.cgi/software/1700004001/"

	// 復元先スナップショットに含める状態:
	// - srcOrphan（nextOrphan はまだ未登録）
	// - srcKeptFav & nextKeptFavNet（.5ch.net 表記で threads に存在）
	// - srcKeptTrash & nextKeptTrash（deleted_threads に存在）
	if _, err := st.AddThread(ctx, "alice", srcOrphan, "孤立元 Part1", "★★", 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddThread(ctx, "alice", srcKeptFav, "維持元 Part1", "★", 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddThread(ctx, "alice", nextKeptFavNet, "維持先 Part2", "★", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddThread(ctx, "alice", srcKeptTrash, "ゴミ箱元 Part1", "★", 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddThread(ctx, "alice", nextKeptTrash, "ゴミ箱先 Part2", "★", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteThread(ctx, "alice", nextKeptTrash); err != nil {
		t.Fatal(err)
	}

	// 同期して自動追加前のスナップショットを作成させる（初回同期は空スキップのため 2 回呼ぶ）。
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", makeSyncReq(1, 0, nil, nil), 30); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "alice", makeSyncReq(1, 1, []syncxml.RequestThread{
		{ID: "1", URL: "https://egg.5ch.io/test/read.cgi/software/1700009999/", Title: "トリガ", Read: 1, Now: 1, Count: 1},
	}, []syncxml.RequestDir{{Name: "★", IDList: "1"}}), 30); err != nil {
		t.Fatal(err)
	}
	snaps, err := st.ListSyncSnapshots(ctx, "alice")
	if err != nil || len(snaps) == 0 {
		t.Fatalf("expected snapshot before auto-add, got %d (err=%v)", len(snaps), err)
	}
	preAutoAddSnapID := snaps[0].ID

	// 自動追加・解決済み・未解決の 4 行を用意。
	if res, err := st.RegisterAutoNextThread(ctx, "alice", srcOrphan, nextOrphan, "孤立先 Part2", 20); err != nil || res.Outcome != AutoNextAdded {
		t.Fatalf("auto-add orphan: res=%+v err=%v", res, err)
	}
	if res, err := st.RegisterAutoNextThread(ctx, "alice", srcKeptFav, nextKeptFavIO, "維持先 Part2", 10); err != nil || res.Outcome != AutoNextAlreadyFavorite {
		t.Fatalf("resolve kept fav: res=%+v err=%v", res, err)
	}
	if res, err := st.RegisterAutoNextThread(ctx, "alice", srcKeptTrash, nextKeptTrash, "ゴミ箱先 Part2", 10); err != nil || res.Outcome != AutoNextAlreadyTrashed {
		t.Fatalf("resolve kept trash: res=%+v err=%v", res, err)
	}
	// nextKeptFavNet に対する resolved 行の next_url を別ホスト表記 (.5ch.io) にして Canonical 照合を確認。
	if _, err := st.db.ExecContext(ctx, `UPDATE thread_next_links SET next_url = ? WHERE username = 'alice' AND source_url = ?`, nextKeptFavIO, srcKeptFav); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordNextThreadMiss(ctx, "alice", srcUnresolved); err != nil {
		t.Fatal(err)
	}

	// 自動追加前スナップショットへ復元。
	if _, err := st.RestoreSyncSnapshot(ctx, "alice", preAutoAddSnapID); err != nil {
		t.Fatalf("RestoreSyncSnapshot: %v", err)
	}

	links, err := st.ListThreadNextLinks(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := links[srcOrphan]; exists {
		t.Fatalf("orphaned resolved row must be deleted after snapshot restore: %+v", links[srcOrphan])
	}
	if l, exists := links[srcKeptFav]; !exists || !l.Resolved {
		t.Fatalf("resolved row present in restored threads (canonical host diff) must be kept: %+v", l)
	}
	if l, exists := links[srcKeptTrash]; !exists || !l.Resolved {
		t.Fatalf("resolved row present in restored deleted_threads must be kept: %+v", l)
	}
	if l, exists := links[srcUnresolved]; !exists || l.Resolved {
		t.Fatalf("unresolved row must be kept: %+v", l)
	}

	// 復元後、孤立元から次スレが再び自動追加できること。
	res2, err := st.RegisterAutoNextThread(ctx, "alice", srcOrphan, nextOrphan, "孤立先 Part2", 25)
	if err != nil || res2.Outcome != AutoNextAdded {
		t.Fatalf("re-auto-add after restore failed: res=%+v err=%v", res2, err)
	}
}

// 必須検証 (2): ゴミ箱から完全削除した次スレは、スナップショット復元を経由しない限り
// resolved=1 が維持され再追加されないこと。
func TestPurgedNextThreadIsNotReAdded(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	srcURL := "https://egg.5ch.io/test/read.cgi/software/1700005001/"
	nextURL := "https://egg.5ch.io/test/read.cgi/software/1700005002/"
	if _, err := st.AddThread(ctx, "alice", srcURL, "完全削除検証 Part1", "★", 1000); err != nil {
		t.Fatal(err)
	}
	res, err := st.RegisterAutoNextThread(ctx, "alice", srcURL, nextURL, "完全削除検証 Part2", 30)
	if err != nil || res.Outcome != AutoNextAdded {
		t.Fatalf("auto-add: res=%+v err=%v", res, err)
	}
	if _, err := st.DeleteThread(ctx, "alice", nextURL); err != nil {
		t.Fatal(err)
	}
	purged, err := st.PurgeTrashedThread(ctx, "alice", nextURL)
	if err != nil || !purged {
		t.Fatalf("PurgeTrashedThread: purged=%v err=%v", purged, err)
	}

	links, err := st.ListThreadNextLinks(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if l, ok := links[srcURL]; !ok || !l.Resolved {
		t.Fatalf("thread_next_links must stay resolved=1 after PurgeTrashedThread: %+v", l)
	}
	if links[srcURL].ShouldSearch(nowFunc(), true) {
		t.Fatalf("ShouldSearch must remain false after PurgeTrashedThread")
	}
	res2, err := st.RegisterAutoNextThread(ctx, "alice", srcURL, nextURL, "完全削除検証 Part2", 35)
	if err != nil || res2.Outcome != AutoNextSkipped {
		t.Fatalf("must not re-add purged next thread: res=%+v err=%v", res2, err)
	}
	if _, found, err := st.GetThread(ctx, "alice", nextURL); err != nil || found {
		t.Fatalf("purged next thread must remain absent: found=%v err=%v", found, err)
	}
}
