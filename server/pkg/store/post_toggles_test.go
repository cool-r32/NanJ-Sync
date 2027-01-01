package store

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/romtenma/monasync/pkg/syncxml"
)

func TestPostUseTogglesDefaultsAndIsolation(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	// 未設定時の既定は両方 OFF（users テーブルに行のない .env アカウント相当でも読める）。
	if got, err := st.PostUseUplift(ctx, "envadmin"); err != nil || got {
		t.Fatalf("PostUseUplift(unset) = %v, %v; want false, nil", got, err)
	}
	if got, err := st.PostUseDonguri(ctx, "envadmin"); err != nil || got {
		t.Fatalf("PostUseDonguri(unset) = %v, %v; want false, nil", got, err)
	}

	// UPLIFT のみ ON に保存してもどんぐりと他ユーザーには影響しない。
	if err := st.SetPostUseUplift(ctx, "envadmin", true); err != nil {
		t.Fatalf("SetPostUseUplift(true): %v", err)
	}
	if got, err := st.PostUseUplift(ctx, "envadmin"); err != nil || !got {
		t.Fatalf("PostUseUplift(envadmin) = %v, %v; want true, nil", got, err)
	}
	if got, err := st.PostUseDonguri(ctx, "envadmin"); err != nil || got {
		t.Fatalf("PostUseDonguri(envadmin) = %v, %v; want false, nil", got, err)
	}
	if got, err := st.PostUseUplift(ctx, "envadmin2"); err != nil || got {
		t.Fatalf("PostUseUplift(envadmin2) = %v, %v; want false, nil", got, err)
	}

	// 保存値は "1" / "0" のみ。
	if raw, found, err := st.GetSetting(ctx, "envadmin", SettingPostUseUplift); err != nil || !found || raw != "1" {
		t.Fatalf("raw uplift = %q found=%v err=%v, want \"1\" true nil", raw, found, err)
	}
	if err := st.SetPostUseDonguri(ctx, "envadmin", true); err != nil {
		t.Fatalf("SetPostUseDonguri(true): %v", err)
	}
	if err := st.SetPostUseUplift(ctx, "envadmin", false); err != nil {
		t.Fatalf("SetPostUseUplift(false): %v", err)
	}
	if raw, found, err := st.GetSetting(ctx, "envadmin", SettingPostUseUplift); err != nil || !found || raw != "0" {
		t.Fatalf("raw uplift after false = %q found=%v err=%v, want \"0\" true nil", raw, found, err)
	}
	if got, err := st.PostUseUplift(ctx, "envadmin"); err != nil || got {
		t.Fatalf("PostUseUplift after false = %v, %v; want false, nil", got, err)
	}
	if got, err := st.PostUseDonguri(ctx, "envadmin"); err != nil || !got {
		t.Fatalf("PostUseDonguri should remain true, got %v, %v", got, err)
	}

	// 不正値は安全側（false）に倒す。
	for _, bad := range []string{"yes", "", "2", "true"} {
		if err := st.SetSetting(ctx, "envadmin", SettingPostUseUplift, bad); err != nil {
			t.Fatalf("SetSetting(%q): %v", bad, err)
		}
		if got, err := st.PostUseUplift(ctx, "envadmin"); err != nil || got {
			t.Fatalf("PostUseUplift(%q) = %v, %v; want false, nil", bad, got, err)
		}
		if err := st.SetSetting(ctx, "envadmin", SettingPostUseDonguri, bad); err != nil {
			t.Fatalf("SetSetting(%q): %v", bad, err)
		}
		if got, err := st.PostUseDonguri(ctx, "envadmin"); err != nil || got {
			t.Fatalf("PostUseDonguri(%q) = %v, %v; want false, nil", bad, got, err)
		}
	}
}

func TestPostUseTogglesEncryptedStorePersistence(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "monasync.db")
	key := bytes.Repeat([]byte{0x5a}, 32)

	st, err := OpenWithKey(dbPath, key)
	if err != nil {
		t.Fatalf("OpenWithKey: %v", err)
	}
	if err := st.SetPostUseUplift(ctx, "envadmin", true); err != nil {
		_ = st.Close()
		t.Fatalf("SetPostUseUplift: %v", err)
	}
	if err := st.SetPostUseDonguri(ctx, "envadmin", false); err != nil {
		_ = st.Close()
		t.Fatalf("SetPostUseDonguri: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	st2, err := OpenWithKey(dbPath, key)
	if err != nil {
		t.Fatalf("reopen OpenWithKey: %v", err)
	}
	t.Cleanup(func() { _ = st2.Close() })

	if got, err := st2.PostUseUplift(ctx, "envadmin"); err != nil || !got {
		t.Fatalf("reopened PostUseUplift = %v, %v; want true, nil", got, err)
	}
	if got, err := st2.PostUseDonguri(ctx, "envadmin"); err != nil || got {
		t.Fatalf("reopened PostUseDonguri = %v, %v; want false, nil", got, err)
	}
}

func TestPostUseTogglesSnapshotRestoreAndUserCleanup(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	// スナップショット復元は settings を巻き戻さない。
	req1 := syncxml.Request{
		SyncNumber: 1,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000001/", Title: "t1", Read: 1, Now: 1, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "envadmin", req1, 99); err != nil {
		t.Fatalf("ReplaceSnapshot 1: %v", err)
	}
	req2 := syncxml.Request{
		SyncNumber: 2,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://eagle.5ch.io/test/read.cgi/livejupiter/1700000001/", Title: "t1", Read: 3, Now: 3, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "envadmin", req2, 99); err != nil {
		t.Fatalf("ReplaceSnapshot 2: %v", err)
	}
	snaps, err := st.ListSyncSnapshots(ctx, "envadmin")
	if err != nil || len(snaps) == 0 {
		t.Fatalf("ListSyncSnapshots: len=%d err=%v", len(snaps), err)
	}
	if err := st.SetPostUseUplift(ctx, "envadmin", true); err != nil {
		t.Fatalf("SetPostUseUplift: %v", err)
	}
	if err := st.SetPostUseDonguri(ctx, "envadmin", true); err != nil {
		t.Fatalf("SetPostUseDonguri: %v", err)
	}
	if _, err := st.RestoreSyncSnapshot(ctx, "envadmin", snaps[0].ID); err != nil {
		t.Fatalf("RestoreSyncSnapshot: %v", err)
	}
	if got, err := st.PostUseUplift(ctx, "envadmin"); err != nil || !got {
		t.Fatalf("after snapshot restore PostUseUplift = %v, %v; want true, nil", got, err)
	}
	if got, err := st.PostUseDonguri(ctx, "envadmin"); err != nil || !got {
		t.Fatalf("after snapshot restore PostUseDonguri = %v, %v; want true, nil", got, err)
	}

	// DeleteUser / WithdrawUser で settings 行が掃除される。
	if err := st.CreateUser(ctx, "alice", "PassWord!1234", false); err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}
	if err := st.SetPostUseUplift(ctx, "alice", true); err != nil {
		t.Fatalf("SetPostUseUplift alice: %v", err)
	}
	if err := st.DeleteUser(ctx, "alice"); err != nil {
		t.Fatalf("DeleteUser alice: %v", err)
	}
	if _, found, err := st.GetSetting(ctx, "alice", SettingPostUseUplift); err != nil || found {
		t.Fatalf("alice setting should be deleted, found=%v err=%v", found, err)
	}

	if err := st.CreateUserWithEmail(ctx, "bob", "PassWord!1234", "bob@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail bob: %v", err)
	}
	if err := st.SetPostUseDonguri(ctx, "bob", true); err != nil {
		t.Fatalf("SetPostUseDonguri bob: %v", err)
	}
	_, tokenID, err := st.IssueWithdrawToken(ctx, "bob", "bob@example.com")
	if err != nil {
		t.Fatalf("IssueWithdrawToken bob: %v", err)
	}
	if err := st.WithdrawUser(ctx, tokenID, "bob"); err != nil {
		t.Fatalf("WithdrawUser bob: %v", err)
	}
	if _, found, err := st.GetSetting(ctx, "bob", SettingPostUseDonguri); err != nil || found {
		t.Fatalf("bob setting should be deleted on withdraw, found=%v err=%v", found, err)
	}
}
