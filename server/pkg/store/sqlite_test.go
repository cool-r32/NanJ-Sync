package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/syncxml"
)

func TestReplaceSnapshotPreservesFieldsAndFallbackTitle(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)))

	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	ctx := context.Background()
	firstReq := syncxml.Request{
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{{
			ID:    "1",
			URL:   "https://example.com/test/read.cgi/board/123/",
			Title: "thread title",
			Read:  10,
			Now:   5,
			Count: 20,
		}}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★★", IDList: "1"}}},
	}

	records, _, err := st.ReplaceSnapshot(ctx, "user", firstReq, 30)
	if err != nil {
		t.Fatalf("first ReplaceSnapshot: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("records length = %d, want 1", len(records))
	}

	secondReq := syncxml.Request{
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{{
			ID:    "1",
			URL:   "https://example.com/test/read.cgi/board/123/",
			Title: "",
			Read:  3,
			Now:   8,
			Count: 15,
		}}},
		ThreadGroup: syncxml.RequestGroup{},
	}

	records, _, err = st.ReplaceSnapshot(ctx, "user", secondReq, 30)
	if err != nil {
		t.Fatalf("second ReplaceSnapshot: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("records length = %d, want 1", len(records))
	}

	record := records[0]
	if record.Title != "thread title" {
		t.Fatalf("title = %q, want fallback title", record.Title)
	}
	if record.State != "u" {
		t.Fatalf("state = %q, want u", record.State)
	}
	if record.Read != 10 {
		t.Fatalf("read = %d, want 10", record.Read)
	}
	if record.Now != 8 {
		t.Fatalf("now = %d, want 8", record.Now)
	}
	if record.Count != 20 {
		t.Fatalf("count = %d, want 20", record.Count)
	}
	if record.Dir != "★★" {
		t.Fatalf("dir = %q, want original dir fallback", record.Dir)
	}
}

func TestReplaceSnapshotDailyLimit(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)))

	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	ctx := context.Background()
	req := syncxml.Request{
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{{
			ID:    "1",
			URL:   "https://example.com/test/read.cgi/board/123/",
			Title: "thread title",
			Read:  1,
			Now:   1,
			Count: 1,
		}}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}

	_, state, err := st.ReplaceSnapshot(ctx, "user", req, 2)
	if err != nil {
		t.Fatalf("first ReplaceSnapshot: %v", err)
	}
	if state.Remain != 1 {
		t.Fatalf("first remain = %d, want 1", state.Remain)
	}

	_, state, err = st.ReplaceSnapshot(ctx, "user", req, 2)
	if err != nil {
		t.Fatalf("second ReplaceSnapshot: %v", err)
	}
	if state.Remain != 0 {
		t.Fatalf("second remain = %d, want 0", state.Remain)
	}

	_, _, err = st.ReplaceSnapshot(ctx, "user", req, 2)
	if err == nil {
		t.Fatal("third ReplaceSnapshot error = nil, want ErrSyncLimitExceeded")
	}
	if err != ErrSyncLimitExceeded {
		t.Fatalf("third ReplaceSnapshot error = %v, want %v", err, ErrSyncLimitExceeded)
	}

	restore := withFixedNow(time.Date(2026, 4, 5, 12, 0, 0, 0, time.Local))
	defer restore()

	_, state, err = st.ReplaceSnapshot(ctx, "user", req, 2)
	if err != nil {
		t.Fatalf("next day ReplaceSnapshot: %v", err)
	}
	if state.Remain != 1 {
		t.Fatalf("next day remain = %d, want 1", state.Remain)
	}
}

func TestReplaceSnapshotBuildsUnionStatuses(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)))

	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	ctx := context.Background()
	initialReq := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://example.com/test/read.cgi/board/100/", Title: "server only", Read: 2, Now: 2, Count: 3},
			{ID: "2", URL: "https://example.com/test/read.cgi/board/200/", Title: "shared", Read: 4, Now: 5, Count: 6},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{
			{Name: "★", IDList: "1"},
			{Name: "★★", IDList: "2"},
		}},
	}

	if _, _, err := st.ReplaceSnapshot(ctx, "user", initialReq, 30); err != nil {
		t.Fatalf("initial ReplaceSnapshot: %v", err)
	}

	nextReq := syncxml.Request{
		SyncNumber: 1,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://example.com/test/read.cgi/board/200/", Title: "shared updated", Read: 3, Now: 7, Count: 5},
			{ID: "2", URL: "https://example.com/test/read.cgi/board/300/", Title: "client only", Read: 1, Now: 1, Count: 1},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{
			{Name: "★★★", IDList: "1"},
			{Name: "★★★★", IDList: "2"},
		}},
	}

	records, _, err := st.ReplaceSnapshot(ctx, "user", nextReq, 30)
	if err != nil {
		t.Fatalf("next ReplaceSnapshot: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("records length = %d, want 3", len(records))
	}

	byURL := map[string]ThreadRecord{}
	for _, record := range records {
		byURL[record.URL] = record
	}

	// フォークの意味論や: リクエストにおらんスレは保持されるんや、消されへん。
	// 返されるレコードは全部 state "a" を運ぶんや (ペイロードなしの "n" は決してあらへん) ほしたら
	// 再構築スタイルのクライアント (ChMate) がそいつらを再構築できるんやで; ReplaceSnapshot を見えや。
	if _, ok := byURL["https://example.com/test/read.cgi/board/100/"]; !ok {
		t.Fatal("server-only thread should be kept when omitted from the request")
	}
	if byURL["https://example.com/test/read.cgi/board/100/"].State != "a" {
		t.Fatalf("server-only state = %q, want a", byURL["https://example.com/test/read.cgi/board/100/"].State)
	}
	if byURL["https://example.com/test/read.cgi/board/200/"].State != "a" {
		t.Fatalf("shared state = %q, want a", byURL["https://example.com/test/read.cgi/board/200/"].State)
	}
	if byURL["https://example.com/test/read.cgi/board/300/"].State != "a" {
		t.Fatalf("client-only state = %q, want a", byURL["https://example.com/test/read.cgi/board/300/"].State)
	}
	if byURL["https://example.com/test/read.cgi/board/200/"].Now != 7 {
		t.Fatalf("shared now = %d, want 7", byURL["https://example.com/test/read.cgi/board/200/"].Now)
	}
	if byURL["https://example.com/test/read.cgi/board/200/"].Read != 4 {
		t.Fatalf("shared read = %d, want 4", byURL["https://example.com/test/read.cgi/board/200/"].Read)
	}
	if byURL["https://example.com/test/read.cgi/board/300/"].Read != 1 {
		t.Fatalf("client-only read = %d, want 1", byURL["https://example.com/test/read.cgi/board/300/"].Read)
	}
}

func TestReplaceSnapshotUsesSyncNumberForRemoteAdd(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)))

	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	ctx := context.Background()
	baseReq := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://example.com/test/read.cgi/board/100/", Title: "keep maybe", Read: 1, Now: 1, Count: 1},
			{ID: "2", URL: "https://example.com/test/read.cgi/board/200/", Title: "shared", Read: 2, Now: 2, Count: 2},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{
			{Name: "★", IDList: "1"},
			{Name: "★★", IDList: "2"},
		}},
	}

	_, state1, err := st.ReplaceSnapshot(ctx, "user", baseReq, 30)
	if err != nil {
		t.Fatalf("base ReplaceSnapshot: %v", err)
	}

	remoteUpdateReq := syncxml.Request{
		SyncNumber: state1.SyncNumber,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://example.com/test/read.cgi/board/100/", Title: "keep maybe", Read: 1, Now: 1, Count: 1},
			{ID: "2", URL: "https://example.com/test/read.cgi/board/300/", Title: "remote add", Read: 5, Now: 5, Count: 5},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{
			{Name: "★", IDList: "1"},
			{Name: "★★★", IDList: "2"},
		}},
	}

	_, state2, err := st.ReplaceSnapshot(ctx, "user", remoteUpdateReq, 30)
	if err != nil {
		t.Fatalf("remote update ReplaceSnapshot: %v", err)
	}

	staleReq := syncxml.Request{
		SyncNumber: state1.SyncNumber,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://example.com/test/read.cgi/board/200/", Title: "shared stale", Read: 2, Now: 2, Count: 2},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★★", IDList: "1"}}},
	}

	records, state3, err := st.ReplaceSnapshot(ctx, "user", staleReq, 30)
	if err != nil {
		t.Fatalf("stale ReplaceSnapshot: %v", err)
	}
	if state2.SyncNumber >= state3.SyncNumber {
		t.Fatalf("sync number did not advance: before=%d after=%d", state2.SyncNumber, state3.SyncNumber)
	}

	byURL := map[string]ThreadRecord{}
	for _, record := range records {
		byURL[record.URL] = record
	}

	// フォークの意味論や: スレは省略で取り除かれることは決してあらへんし、古い
	// クライアントが再送信したスレは他のどのアップサートとも同じようにマージされるんや。
	if _, ok := byURL["https://example.com/test/read.cgi/board/200/"]; !ok {
		t.Fatal("re-sent stale thread should be kept")
	}
	if byURL["https://example.com/test/read.cgi/board/300/"].State != "a" {
		t.Fatalf("remote add state = %q, want a", byURL["https://example.com/test/read.cgi/board/300/"].State)
	}
	if _, ok := byURL["https://example.com/test/read.cgi/board/100/"]; !ok {
		t.Fatal("omitted thread 100 should be kept")
	}
}

func TestListThreadsReturnsSortedRecords(t *testing.T) {
	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	prevNow := nowFunc
	defer func() {
		nowFunc = prevNow
	}()
	setNow := func(v time.Time) {
		nowFunc = func() time.Time { return v }
	}

	ctx := context.Background()
	setNow(time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local))
	req := syncxml.Request{
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "2", URL: "https://example.com/test/read.cgi/board/200/", Title: "thread 200", Read: 2, Now: 2, Count: 2},
			{ID: "1", URL: "https://example.com/test/read.cgi/board/100/", Title: "thread 100", Read: 1, Now: 1, Count: 1},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{
			{Name: "★★", IDList: "2"},
			{Name: "★", IDList: "1"},
		}},
	}

	if _, _, err := st.ReplaceSnapshot(ctx, "user", req, 30); err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}

	setNow(time.Date(2026, 4, 4, 13, 0, 0, 0, time.Local))
	found, err := st.UpdateThread(ctx, "user", "https://example.com/test/read.cgi/board/100/", 3, 1, 1)
	if err != nil {
		t.Fatalf("UpdateThread: %v", err)
	}
	if !found {
		t.Fatal("UpdateThread found = false, want true")
	}

	records, err := st.ListThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records length = %d, want 2", len(records))
	}
	if records[0].URL != "https://example.com/test/read.cgi/board/100/" {
		t.Fatalf("first record = %+v, want URL 100 with latest updated_at", records[0])
	}
	if records[1].URL != "https://example.com/test/read.cgi/board/200/" {
		t.Fatalf("second record = %+v, want URL 200", records[1])
	}
}

func TestDeleteThreadRemovesThreadAndCreatesTombstone(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)))

	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	ctx := context.Background()
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{{
			ID:    "1",
			URL:   "https://example.com/test/read.cgi/board/123/",
			Title: "thread title",
			Read:  1,
			Now:   1,
			Count: 1,
		}}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}

	_, state, err := st.ReplaceSnapshot(ctx, "user", req, 30)
	if err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}

	result, err := st.DeleteThread(ctx, "user", "https://example.com/test/read.cgi/board/123/")
	if err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}
	if !result.Deleted {
		t.Fatal("DeleteThread deleted = false, want true")
	}
	if result.Sync <= state.SyncNumber {
		t.Fatalf("DeleteThread sync = %d, want > %d", result.Sync, state.SyncNumber)
	}

	records, err := st.ListThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListThreads after delete: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("records length after delete = %d, want 0", len(records))
	}

	staleReq := syncxml.Request{
		SyncNumber: state.SyncNumber,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{{
			ID:    "1",
			URL:   "https://example.com/test/read.cgi/board/123/",
			Title: "thread title",
			Read:  1,
			Now:   1,
			Count: 1,
		}}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}

	// フォークの意味論や: 墓石は帳簿付けだけやねん。そのスレを再送信する
	// クライアントは (例: 古い sync_number でバックアップから復元されたやつや)
	// 拒否される代わりにそいつを復活させるんやで。
	records, _, err = st.ReplaceSnapshot(ctx, "user", staleReq, 30)
	if err != nil {
		t.Fatalf("ReplaceSnapshot after admin delete: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("records length after stale re-sync = %d, want 1 (resurrected)", len(records))
	}
	if records[0].URL != "https://example.com/test/read.cgi/board/123/" {
		t.Fatalf("resurrected record URL = %q, want the re-sent thread", records[0].URL)
	}
}

func TestReplaceSnapshotUpdatesThreadUpdatedAtOnlyOnProgressChange(t *testing.T) {
	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	prevNow := nowFunc
	defer func() {
		nowFunc = prevNow
	}()
	setNow := func(v time.Time) {
		nowFunc = func() time.Time { return v }
	}

	ctx := context.Background()
	threadURL := "https://example.com/test/read.cgi/board/123/"

	t1 := time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)
	setNow(t1)
	initialReq := syncxml.Request{
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{{
			ID:    "1",
			URL:   threadURL,
			Title: "title-v1",
			Read:  1,
			Now:   2,
			Count: 3,
		}}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "user", initialReq, 30); err != nil {
		t.Fatalf("initial ReplaceSnapshot: %v", err)
	}
	updated1 := getThreadUpdatedAt(t, st, "user", threadURL)
	if updated1 != t1.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("initial updated_at = %q, want %q", updated1, t1.UTC().Format(time.RFC3339Nano))
	}

	t2 := time.Date(2026, 4, 4, 13, 0, 0, 0, time.Local)
	setNow(t2)
	metaOnlyReq := syncxml.Request{
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{{
			ID:    "1",
			URL:   threadURL,
			Title: "title-v2",
			Read:  1,
			Now:   2,
			Count: 3,
		}}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "user", metaOnlyReq, 30); err != nil {
		t.Fatalf("meta-only ReplaceSnapshot: %v", err)
	}
	updated2 := getThreadUpdatedAt(t, st, "user", threadURL)
	if updated2 != updated1 {
		t.Fatalf("meta-only updated_at = %q, want unchanged %q", updated2, updated1)
	}

	t3 := time.Date(2026, 4, 4, 14, 0, 0, 0, time.Local)
	setNow(t3)
	progressReq := syncxml.Request{
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{{
			ID:    "1",
			URL:   threadURL,
			Title: "title-v2",
			Read:  2,
			Now:   2,
			Count: 3,
		}}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "user", progressReq, 30); err != nil {
		t.Fatalf("progress ReplaceSnapshot: %v", err)
	}
	updated3 := getThreadUpdatedAt(t, st, "user", threadURL)
	if updated3 != t3.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("progress updated_at = %q, want %q", updated3, t3.UTC().Format(time.RFC3339Nano))
	}
}

func TestUpdateThreadUpdatesUpdatedAtOnlyOnProgressChange(t *testing.T) {
	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	prevNow := nowFunc
	defer func() {
		nowFunc = prevNow
	}()
	setNow := func(v time.Time) {
		nowFunc = func() time.Time { return v }
	}

	ctx := context.Background()
	threadURL := "https://example.com/test/read.cgi/board/123/"

	t1 := time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)
	setNow(t1)
	req := syncxml.Request{
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{{
			ID:    "1",
			URL:   threadURL,
			Title: "thread title",
			Read:  1,
			Now:   1,
			Count: 1,
		}}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	if _, _, err := st.ReplaceSnapshot(ctx, "user", req, 30); err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}
	updated1 := getThreadUpdatedAt(t, st, "user", threadURL)

	t2 := time.Date(2026, 4, 4, 13, 0, 0, 0, time.Local)
	setNow(t2)
	found, err := st.UpdateThread(ctx, "user", threadURL, 1, 1, 1)
	if err != nil {
		t.Fatalf("UpdateThread (same values): %v", err)
	}
	if !found {
		t.Fatal("UpdateThread (same values) found = false, want true")
	}
	updated2 := getThreadUpdatedAt(t, st, "user", threadURL)
	if updated2 != updated1 {
		t.Fatalf("updated_at after same values = %q, want unchanged %q", updated2, updated1)
	}

	t3 := time.Date(2026, 4, 4, 14, 0, 0, 0, time.Local)
	setNow(t3)
	found, err = st.UpdateThread(ctx, "user", threadURL, 2, 1, 1)
	if err != nil {
		t.Fatalf("UpdateThread (changed values): %v", err)
	}
	if !found {
		t.Fatal("UpdateThread (changed values) found = false, want true")
	}
	updated3 := getThreadUpdatedAt(t, st, "user", threadURL)
	if updated3 != t3.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("updated_at after progress change = %q, want %q", updated3, t3.UTC().Format(time.RFC3339Nano))
	}
}

// ChMate はデバイスで何も変わってへんとき空のお気に入りグループを送るんや。
// それは保存済みスナップショットにとって no-op でなあかんのや、完全な削除やあらへんで。
func TestReplaceSnapshotEmptyDeltaSyncKeepsAllThreads(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)))

	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	ctx := context.Background()
	fullReq := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: "https://example.com/test/read.cgi/board/100/", Title: "thread 100", Read: 10, Now: 10, Count: 50},
			{ID: "2", URL: "https://example.com/test/read.cgi/board/200/", Title: "thread 200", Read: 20, Now: 20, Count: 60},
			{ID: "3", URL: "https://example.com/test/read.cgi/board/300/", Title: "thread 300", Read: 30, Now: 30, Count: 70},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1,2,3"}}},
	}

	records, state, err := st.ReplaceSnapshot(ctx, "user", fullReq, 30)
	if err != nil {
		t.Fatalf("full ReplaceSnapshot: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("full sync records = %d, want 3", len(records))
	}

	emptyReq := syncxml.Request{
		SyncNumber:  state.SyncNumber,
		Entities:    syncxml.RequestItems{},
		ThreadGroup: syncxml.RequestGroup{Category: "favorite"},
	}

	records, _, err = st.ReplaceSnapshot(ctx, "user", emptyReq, 30)
	if err != nil {
		t.Fatalf("empty ReplaceSnapshot: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("records after empty sync = %d, want 3", len(records))
	}

	stored, err := st.ListThreads(ctx, "user")
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}
	if len(stored) != 3 {
		t.Fatalf("stored threads after empty sync = %d, want 3", len(stored))
	}
}

// バックアップから復元された電話は、管理 UI 経由で消されたスレを再送信するんや、
// バックアップの古い sync_number を使ってな。墓石はそいつを拒否したらあかんのやで。
func TestReplaceSnapshotResurrectsAdminDeletedThread(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)))

	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	ctx := context.Background()
	threadURL := "https://example.com/test/read.cgi/board/123/"
	req := syncxml.Request{
		SyncNumber: 0,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: threadURL, Title: "thread title", Read: 7, Now: 7, Count: 9},
			{ID: "2", URL: "https://example.com/test/read.cgi/board/999/", Title: "other", Read: 1, Now: 1, Count: 1},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1,2"}}},
	}

	_, state, err := st.ReplaceSnapshot(ctx, "user", req, 30)
	if err != nil {
		t.Fatalf("ReplaceSnapshot: %v", err)
	}

	if _, err := st.DeleteThread(ctx, "user", threadURL); err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}

	// 復元された電話は今も削除前の sync_number と完全なお気に入りリストを保持しとるんや。
	restoredReq := syncxml.Request{
		SyncNumber: state.SyncNumber,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: threadURL, Title: "thread title", Read: 7, Now: 7, Count: 9},
			{ID: "2", URL: "https://example.com/test/read.cgi/board/999/", Title: "other", Read: 1, Now: 1, Count: 1},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1,2"}}},
	}

	records, _, err := st.ReplaceSnapshot(ctx, "user", restoredReq, 30)
	if err != nil {
		t.Fatalf("restored ReplaceSnapshot: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records after restored sync = %d, want 2", len(records))
	}
	byURL := map[string]ThreadRecord{}
	for _, record := range records {
		byURL[record.URL] = record
	}
	resurrected, ok := byURL[threadURL]
	if !ok {
		t.Fatal("admin-deleted thread should be resurrected by the re-send")
	}
	if resurrected.Read != 7 || resurrected.Count != 9 {
		t.Fatalf("resurrected record = %+v, want read 7 / count 9", resurrected)
	}
}

// 二台のデバイスが交互に同期するんや、各々触ったスレだけを送ってな。
// 読書位置は最大値でマージせなあかんし、どのスレも消えたらあかんのやで。
func TestReplaceSnapshotTwoClientsMergeByMax(t *testing.T) {
	t.Cleanup(withFixedNow(time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)))

	st := openTestStore(t)
	t.Cleanup(func() {
		_ = st.Close()
	})

	ctx := context.Background()
	urlA := "https://example.com/test/read.cgi/board/100/"
	urlB := "https://example.com/test/read.cgi/board/200/"
	urlC := "https://example.com/test/read.cgi/board/300/"

	// デバイス 1 や: 初回の完全同期やねん。
	device1Req := syncxml.Request{
		SyncNumber: 0,
		ClientID:   111,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: urlA, Title: "thread A", Read: 10, Now: 10, Count: 40},
			{ID: "2", URL: urlB, Title: "thread B", Read: 5, Now: 5, Count: 20},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1,2"}}},
	}
	_, state1, err := st.ReplaceSnapshot(ctx, "user", device1Req, 30)
	if err != nil {
		t.Fatalf("device1 ReplaceSnapshot: %v", err)
	}

	// デバイス 2 や: A をもっと読み進めて、C を見つけて、B には決して触れへんのや。
	device2Req := syncxml.Request{
		SyncNumber: state1.SyncNumber,
		ClientID:   222,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: urlA, Title: "thread A", Read: 25, Now: 25, Count: 44},
			{ID: "2", URL: urlC, Title: "thread C", Read: 3, Now: 3, Count: 12},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1,2"}}},
	}
	records, state2, err := st.ReplaceSnapshot(ctx, "user", device2Req, 30)
	if err != nil {
		t.Fatalf("device2 ReplaceSnapshot: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("records after device2 sync = %d, want 3", len(records))
	}

	// デバイス 1 がまたや: B の進捗だけを報告するんや。
	device1Req2 := syncxml.Request{
		SyncNumber: state2.SyncNumber,
		ClientID:   111,
		Entities: syncxml.RequestItems{Threads: []syncxml.RequestThread{
			{ID: "1", URL: urlB, Title: "thread B", Read: 30, Now: 30, Count: 21},
		}},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: "1"}}},
	}
	records, _, err = st.ReplaceSnapshot(ctx, "user", device1Req2, 30)
	if err != nil {
		t.Fatalf("device1 second ReplaceSnapshot: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("records after device1 second sync = %d, want 3", len(records))
	}

	byURL := map[string]ThreadRecord{}
	for _, record := range records {
		byURL[record.URL] = record
	}
	if byURL[urlA].Read != 25 {
		t.Fatalf("thread A read = %d, want 25 (max merge)", byURL[urlA].Read)
	}
	if byURL[urlB].Read != 30 {
		t.Fatalf("thread B read = %d, want 30 (max merge)", byURL[urlB].Read)
	}
	if byURL[urlC].Read != 3 {
		t.Fatalf("thread C read = %d, want 3", byURL[urlC].Read)
	}
}

func getThreadUpdatedAt(t *testing.T, st *Store, username, threadURL string) string {
	t.Helper()

	var updatedAt string
	if err := st.db.QueryRowContext(context.Background(), `
		SELECT updated_at
		FROM threads
		WHERE username = ? AND url = ?
	`, username, threadURL).Scan(&updatedAt); err != nil {
		t.Fatalf("query updated_at: %v", err)
	}
	return updatedAt
}

func openTestStore(t *testing.T) *Store {
	t.Helper()

	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return st
}

func withFixedNow(fixed time.Time) func() {
	previous := nowFunc
	nowFunc = func() time.Time {
		return fixed
	}
	return func() {
		nowFunc = previous
	}
}
