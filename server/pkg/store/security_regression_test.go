package store

import (
	"context"
	"encoding/xml"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/syncxml"
)

func TestDeleteUserCleansHistoryAndNGRules(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.CreateUser(ctx, "admin", "pw", true); err != nil {
		t.Fatalf("CreateUser admin: %v", err)
	}
	if err := st.CreateUser(ctx, "alice", "pw", false); err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}
	if err := st.RecordRead(ctx, "alice", "https://egg.5ch.io/test/read.cgi/software/1/", "スレ1"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}
	if err := st.RecordPost(ctx, "alice", "https://egg.5ch.io/test/read.cgi/software/1/", "スレ1", "秘密の本文"); err != nil {
		t.Fatalf("RecordPost: %v", err)
	}
	if err := st.AddNGRule(ctx, "alice", NGRuleKindWord, "secretng"); err != nil {
		t.Fatalf("AddNGRule: %v", err)
	}

	if err := st.DeleteUser(ctx, "alice"); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if err := st.CreateUser(ctx, "alice", "newpw", false); err != nil {
		t.Fatalf("CreateUser recreated alice: %v", err)
	}

	if rh, err := st.ListReadHistory(ctx, "alice", 10, 0); err != nil || len(rh) != 0 {
		t.Fatalf("recreated user inherited read_history: %+v err=%v", rh, err)
	}
	if ph, err := st.ListPostHistory(ctx, "alice", 10, 0); err != nil || len(ph) != 0 {
		t.Fatalf("recreated user inherited post_history: %+v err=%v", ph, err)
	}
	if ng, err := st.ListNGRules(ctx, "alice"); err != nil || len(ng) != 0 {
		t.Fatalf("recreated user inherited ng_rules: %+v err=%v", ng, err)
	}
}

func TestDeletionSyncDoesNotDeleteNewerThreadFromAnotherDevice(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.SetDeletionSyncEnabled(ctx, "u", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}
	// 初期状態: 端末 A・B ともに Thread 1 を保持 (sync=1)
	_, st1, err := st.ReplaceSnapshot(ctx, "u", syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://egg.5ch.io/test/read.cgi/b/1/", Title: "T1", Read: 10, Now: 10, Count: 10},
		}},
	}, -1)
	if err != nil {
		t.Fatalf("sync 1: %v", err)
	}

	// 端末 A が Thread 2 を追加して同期 (sync_number = st1.SyncNumber -> st2.SyncNumber)
	_, _, err = st.ReplaceSnapshot(ctx, "u", syncxml.Request{
		SyncNumber: st1.SyncNumber,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://egg.5ch.io/test/read.cgi/b/1/", Title: "T1", Read: 10, Now: 10, Count: 10},
			{ID: "2", URL: "https://egg.5ch.io/test/read.cgi/b/2/", Title: "T2", Read: 1, Now: 1, Count: 5},
		}},
	}, -1)
	if err != nil {
		t.Fatalf("sync 2 (Phone A): %v", err)
	}

	// 端末 B (まだ st1.SyncNumber しか知らない) が Thread 1 のみで同期:
	// Thread 2 の modified_sync > st1.SyncNumber なのでゴミ箱行きにしてはいけない。
	recs, _, err := st.ReplaceSnapshot(ctx, "u", syncxml.Request{
		SyncNumber: st1.SyncNumber,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://egg.5ch.io/test/read.cgi/b/1/", Title: "T1", Read: 10, Now: 10, Count: 10},
		}},
	}, -1)
	if err != nil {
		t.Fatalf("sync 3 (Tablet B): %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("got %d threads after stale device sync, want 2 (Thread 2 must survive)", len(recs))
	}
	trashed, err := st.ListTrashedThreads(ctx, "u")
	if err != nil || len(trashed) != 0 {
		t.Fatalf("trashed = %+v err=%v, want empty", trashed, err)
	}
}

func TestSyncNumberValidationAndTrashMetadataPreservation(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// 負値・MaxInt64 は拒否
	for _, bad := range []int64{-1, math.MaxInt64} {
		if _, _, err := st.ReplaceSnapshot(ctx, "u", syncxml.Request{SyncNumber: bad}, -1); !errors.Is(err, ErrInvalidSyncNumber) {
			t.Fatalf("SyncNumber=%d err=%v, want ErrInvalidSyncNumber", bad, err)
		}
	}

	// folder/archived と updated_at が削除→同期→復元で保全されること
	u1 := "https://egg.5ch.io/test/read.cgi/b/10/"
	u2 := "https://egg.5ch.io/test/read.cgi/b/20/"
	_, _ = st.AddThread(ctx, "u", u1, "T10", "★", 50)
	_, _ = st.AddThread(ctx, "u", u2, "T20", "★", 60)
	_, _ = st.MoveThreadToFolder(ctx, "u", u1, "技術")
	_ = st.SetThreadArchived(ctx, "u", u1, true)

	origNow := nowFunc
	defer func() { nowFunc = origNow }()
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

	nowFunc = func() time.Time { return t1 }
	if _, err := st.DeleteThread(ctx, "u", u1); err != nil {
		t.Fatalf("DeleteThread u1: %v", err)
	}
	nowFunc = func() time.Time { return t2 }
	if _, err := st.DeleteThread(ctx, "u", u2); err != nil {
		t.Fatalf("DeleteThread u2: %v", err)
	}
	// 後続の同期が deleted_threads.updated_at を上書きしないこと
	nowFunc = func() time.Time { return t3 }
	if _, _, err := st.ReplaceSnapshot(ctx, "u", syncxml.Request{SyncNumber: 0}, -1); err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	trashed, err := st.ListTrashedThreads(ctx, "u")
	if err != nil || len(trashed) != 2 {
		t.Fatalf("ListTrashedThreads = %+v err=%v", trashed, err)
	}
	if trashed[0].URL != u2 || trashed[1].URL != u1 {
		t.Fatalf("trash order lost after sync: got %q then %q", trashed[0].URL, trashed[1].URL)
	}

	// 復元で folder と archived が戻ること
	restored, err := st.RestoreThread(ctx, "u", u1)
	if err != nil || !restored {
		t.Fatalf("RestoreThread = %v, %v", restored, err)
	}
	rec, ok, err := st.GetThread(ctx, "u", u1)
	if err != nil || !ok {
		t.Fatalf("GetThread = %v, %v", ok, err)
	}
	if rec.Folder != "技術" || !rec.Archived {
		t.Fatalf("restored thread lost metadata: Folder=%q Archived=%v", rec.Folder, rec.Archived)
	}
}

func TestSyncXMLNonFavoriteGroupNotAdoptedAndDuplicateURLMerged(t *testing.T) {
	raw := `<sync2ch_request sync_number="0"><thread_group category="label"><thread url="https://egg.5ch.io/test/read.cgi/b/9/" title="LabelOnly"/></thread_group></sync2ch_request>`
	var req syncxml.Request
	if err := xml.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(req.Entities.Threads) != 0 {
		t.Fatalf("non-favorite group was adopted as favorites: %+v", req.Entities.Threads)
	}

	// 同一リクエスト内の重複 URL は進捗の最大値を保持すること
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "dup.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	recs, _, err := st.ReplaceSnapshot(ctx, "u", syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://egg.5ch.io/test/read.cgi/b/1/", Title: "Dup", Read: 100, Now: 100, Count: 120},
			{ID: "2", URL: "https://egg.5ch.io/test/read.cgi/b/1/", Title: "Dup", Read: 50, Now: 50, Count: 60},
		}},
	}, -1)
	if err != nil {
		t.Fatalf("ReplaceSnapshot dup: %v", err)
	}
	if len(recs) != 1 || recs[0].Read != 100 || recs[0].Count != 120 {
		t.Fatalf("duplicate URL overwrote progress: %+v", recs)
	}
}

func TestBootstrapLegacyAdminPreservesExistingUserData(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// マルチユーザー導入前の既存データ (users 行はまだ無い状態) を再現
	const adminUser = "legacyadmin"
	threadURL := "https://egg.5ch.io/test/read.cgi/b/12345/"
	if _, err := st.AddThread(ctx, adminUser, threadURL, "既存スレ", "★", 10); err != nil {
		t.Fatalf("AddThread: %v", err)
	}
	if err := st.AddNGRule(ctx, adminUser, "word", "スパム"); err != nil {
		t.Fatalf("AddNGRule: %v", err)
	}
	if err := st.RecordRead(ctx, adminUser, threadURL, "既存スレ"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}

	if err := st.BootstrapLegacyAdmin(ctx, adminUser, "secret123"); err != nil {
		t.Fatalf("BootstrapLegacyAdmin: %v", err)
	}

	if _, ok, err := st.GetThread(ctx, adminUser, threadURL); err != nil || !ok {
		t.Fatalf("legacy thread lost after BootstrapLegacyAdmin: ok=%v err=%v", ok, err)
	}
	if rules, err := st.ListNGRules(ctx, adminUser); err != nil || len(rules) != 1 {
		t.Fatalf("legacy NG rules lost: rules=%+v err=%v", rules, err)
	}
	if hist, err := st.ListReadHistory(ctx, adminUser, 10, 0); err != nil || len(hist) != 1 {
		t.Fatalf("legacy read history lost: hist=%+v err=%v", hist, err)
	}
}

func TestVerifyUserPasswordAuthCacheGenerationGuard(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "gen.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.CreateUser(ctx, "bob", "pw1", false); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	gen0 := st.authCacheGen
	if err := st.SetUserPassword(ctx, "bob", "pw2"); err != nil {
		t.Fatalf("SetUserPassword: %v", err)
	}
	if st.authCacheGen <= gen0 {
		t.Fatalf("authCacheGen did not advance on SetUserPassword: before=%d after=%d", gen0, st.authCacheGen)
	}
	gen1 := st.authCacheGen
	if err := st.DeleteUser(ctx, "bob"); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if st.authCacheGen <= gen1 {
		t.Fatalf("authCacheGen did not advance on DeleteUser: before=%d after=%d", gen1, st.authCacheGen)
	}
}

func TestFolderMoveAndArchiveAdvanceModifiedSyncAgainstStaleDevice(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "folder_sync.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.SetDeletionSyncEnabled(ctx, "u", true); err != nil {
		t.Fatalf("SetDeletionSyncEnabled: %v", err)
	}
	u1 := "https://egg.5ch.io/test/read.cgi/b/1/"
	u2 := "https://egg.5ch.io/test/read.cgi/b/2/"
	_, st1, err := st.ReplaceSnapshot(ctx, "u", syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: u1, Title: "T1", Read: 10, Now: 10, Count: 10},
			{ID: "2", URL: u2, Title: "T2", Read: 5, Now: 5, Count: 10},
		}},
	}, -1)
	if err != nil {
		t.Fatalf("seed sync: %v", err)
	}

	// WebUI でフォルダ移動 -> modified_sync が進み、直前の sync_number を持つ古い端末から守られること
	if moved, err := st.MoveThreadToFolder(ctx, "u", u2, "技術"); err != nil || !moved {
		t.Fatalf("MoveThreadToFolder: moved=%v err=%v", moved, err)
	}
	recs, st2, err := st.ReplaceSnapshot(ctx, "u", syncxml.Request{
		SyncNumber: st1.SyncNumber,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: u1, Title: "T1", Read: 10, Now: 10, Count: 10},
		}},
	}, -1)
	if err != nil {
		t.Fatalf("stale sync after folder move: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("folder-moved thread was deleted by stale sync: got %d threads, want 2", len(recs))
	}

	// DAT 落ち印を付ける -> modified_sync が進み、直前の sync_number を持つ古い端末から守られること
	if err := st.SetThreadArchived(ctx, "u", u2, true); err != nil {
		t.Fatalf("SetThreadArchived: %v", err)
	}
	recs, st3, err := st.ReplaceSnapshot(ctx, "u", syncxml.Request{
		SyncNumber: st2.SyncNumber,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: u1, Title: "T1", Read: 10, Now: 10, Count: 10},
		}},
	}, -1)
	if err != nil {
		t.Fatalf("stale sync after SetThreadArchived: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("archived thread was deleted by stale sync: got %d threads, want 2", len(recs))
	}

	// DeleteFolder でも modified_sync が進み、直前の sync_number を持つ古い端末から守られること
	if deleted, err := st.DeleteFolder(ctx, "u", "技術"); err != nil || deleted != 1 {
		t.Fatalf("DeleteFolder: deleted=%d err=%v", deleted, err)
	}
	recs, _, err = st.ReplaceSnapshot(ctx, "u", syncxml.Request{
		SyncNumber: st3.SyncNumber,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: u1, Title: "T1", Read: 10, Now: 10, Count: 10},
		}},
	}, -1)
	if err != nil {
		t.Fatalf("stale sync after DeleteFolder: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("unfiled thread after DeleteFolder was deleted by stale sync: got %d threads, want 2", len(recs))
	}
}
