package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/romtenma/monasync/pkg/config"
	"github.com/romtenma/monasync/pkg/dat"
	"github.com/romtenma/monasync/pkg/syncxml"
)

// delayedMapFetcher は fetch 1 回ごとに少し待つんや。書き込みフェーズが
// 時間方向に広がるから、同期の書き込みと重なる窓ができるで。
type delayedMapFetcher struct {
	results map[string]*dat.Result
	delay   time.Duration
}

func (d delayedMapFetcher) Fetch(_ context.Context, threadURL string) (*dat.Result, error) {
	if d.delay > 0 {
		time.Sleep(d.delay)
	}
	if result, ok := d.results[threadURL]; ok {
		return result, nil
	}
	return nil, fmt.Errorf("unexpected fetch: %s", threadURL)
}

func (d delayedMapFetcher) FetchCached(_ context.Context, _ string) (*dat.Result, bool, error) {
	return nil, false, nil
}

// seedFreshThreadsN は n 件のスレをシードするんや。どのスレも Read/Now=1、
// Count=2 で、fetch は 5 レス返すから新着ありになるで。
func seedFreshThreadsN(t *testing.T, srv *Server, n int) ([]string, syncxml.Request) {
	t.Helper()
	threads := make([]syncxml.RequestThread, 0, n)
	urls := make([]string, 0, n)
	ids := ""
	for i := 0; i < n; i++ {
		url := fmt.Sprintf("https://example.com/test/read.cgi/board/%d/", 300+i)
		urls = append(urls, url)
		id := fmt.Sprintf("%d", 100+i)
		threads = append(threads, syncxml.RequestThread{
			ID: id, URL: url, Title: fmt.Sprintf("thread %d", i),
			Read: 1, Now: 1, Count: 2,
		})
		if i > 0 {
			ids += ","
		}
		ids += id
	}
	req := syncxml.Request{
		SyncNumber:  0,
		Entities:    syncxml.RequestItems{Threads: threads},
		ThreadGroup: syncxml.RequestGroup{Dirs: []syncxml.RequestDir{{Name: "★", IDList: ids}}},
	}
	if _, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, 99); err != nil {
		t.Fatalf("seed ReplaceSnapshot: %v", err)
	}
	return urls, req
}

// TestFreshCheckConcurrencySync は C1 の競合再現テストや：新着チェックが
// 走っとる最中に ChMate 同期（ReplaceSnapshot）を繰り返しかけても、
// 同期が SQLITE_BUSY で失敗したり、新着チェックがスレを「見れんかった」
// 扱いで落としたりしたらあかんのや。同期は runFreshCheck が返るまで
// ループで繰り返し呼ぶで。fetch をブロックしたままやと書き込みフェーズに
// 入らへんから、再現窓がほぼ無くなるんや。
func TestFreshCheckConcurrencySync(t *testing.T) {
	cases := []struct {
		name  string
		n     int
		delay time.Duration
	}{
		{name: "five", n: 5, delay: 100 * time.Millisecond},
		{name: "twenty", n: 20, delay: 30 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := openAppTestStore(t)
			t.Cleanup(func() { _ = st.Close() })

			srv := New(config.Config{User: "user", Password: "pass", DailyLimit: 99}, st)
			urls, req := seedFreshThreadsN(t, srv, tc.n)
			results := make(map[string]*dat.Result, len(urls))
			for _, url := range urls {
				results[url] = datResultWithPosts(5)
			}
			srv.dat = delayedMapFetcher{results: results, delay: tc.delay}

			// startFreshCheck 経由で走らせるんや。runFreshCheck を
			// 直呼びすると Running が立たへん（Running を立てるのは
			// startFreshCheck 側や）から、重なりの観察ができへん。
			if !srv.startFreshCheck("user") {
				t.Fatal("startFreshCheck should start the job")
			}

			// 新着チェックが返るまで同期を繰り返すで。dailyLimit は
			// -1（無制限）にしとるから、回数制限ではねられへん。
			syncAttempts := 0
			syncErrors := 0
			var firstErr error
			for srv.freshStatusSnapshot("user").Running {
				_, _, err := srv.store.ReplaceSnapshot(context.Background(), "user", req, -1)
				syncAttempts++
				if err != nil {
					syncErrors++
					if firstErr == nil {
						firstErr = err
					}
				}
			}
			// ジョブが終わるまで待つんや（runFreshCheck の defer が
			// Running を落とすのと、ポーリングの隙間を埋めるため）。
			deadline := time.Now().Add(5 * time.Second)
			for srv.freshStatusSnapshot("user").Running {
				if time.Now().After(deadline) {
					t.Fatal("fresh check did not finish")
				}
				time.Sleep(time.Millisecond)
			}

			if syncAttempts < 10 {
				t.Fatalf("sync attempts = %d, want at least 10", syncAttempts)
			}
			if syncErrors != 0 {
				t.Fatalf("sync errors = %d/%d, want 0 (first: %v)", syncErrors, syncAttempts, firstErr)
			}

			status := srv.freshStatusSnapshot("user")
			if status.Running {
				t.Fatal("job should be finished after runFreshCheck returns")
			}
			if status.Total != tc.n || status.Checked != tc.n {
				t.Fatalf("total/checked = %d/%d, want %d/%d", status.Total, status.Checked, tc.n, tc.n)
			}
			if status.WithNew != tc.n {
				t.Fatalf("with_new = %d, want %d", status.WithNew, tc.n)
			}
			if status.Failed != 0 {
				t.Fatalf("failed = %d, want 0 (no fetch error, no DB error)", status.Failed)
			}

			ctx := context.Background()
			for _, url := range urls {
				record, found, err := srv.store.GetThread(ctx, "user", url)
				if err != nil || !found {
					t.Fatalf("GetThread %s: found=%v err=%v", url, found, err)
				}
				if record.Read != 1 || record.Now != 1 || record.Count != 5 {
					t.Fatalf("%s counters = %d/%d/%d, want 1/1/5", url, record.Read, record.Now, record.Count)
				}
			}
		})
	}
}
