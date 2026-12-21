package dat

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// openBusyTestCache は busy_timeout を指定して Cache を作るんや。
// BUSY を強制するテスト用や：既定の 10s だと 1 回の Exec が最大 10s
// 待ってまうから、busy_timeout=0 にして即 BUSY を返させるで。
func openBusyTestCache(t *testing.T, busyTimeoutMs int) *Cache {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test_cache.db")
	db, err := sql.Open("sqlite", fmt.Sprintf("%s?_pragma=busy_timeout(%d)", path, busyTimeoutMs))
	if err != nil {
		t.Fatalf("open test cache db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(context.Background(), `
		CREATE TABLE IF NOT EXISTS dat_cache (
			url TEXT PRIMARY KEY,
			body BLOB NOT NULL,
			last_modified TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'dat',
			updated_at TEXT NOT NULL
		);
	`); err != nil {
		t.Fatalf("migrate test cache: %v", err)
	}
	return &Cache{db: db}
}

// holdExclusiveLock は別コネクションで書き込みロックを掴んだままにするんや。
// 返す関数を呼ぶまでロックは離れへんで。
func holdExclusiveLock(t *testing.T, path string) func() {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("open lock holder db: %v", err)
	}
	if _, err := db.ExecContext(context.Background(), "BEGIN EXCLUSIVE"); err != nil {
		_ = db.Close()
		t.Fatalf("begin exclusive: %v", err)
	}
	// ロックを掴むには 1 回書く必要があるんや。
	if _, err := db.ExecContext(context.Background(), `
		INSERT OR IGNORE INTO dat_cache (url, body, last_modified, source, updated_at)
		VALUES ('__lock__', x'', '', 'dat', '')
	`); err != nil {
		_ = db.Close()
		t.Fatalf("lock holder write: %v", err)
	}
	return func() {
		_, _ = db.ExecContext(context.Background(), "ROLLBACK")
		_ = db.Close()
	}
}

func cacheTestPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "test_cache.db")
}

// TestCachePutRetriesOnLocked は、書き込みロックを掴んだまま Put すると
// リトライが走ることのテストや。busy_timeout=0 やから BUSY は即返るで、
// リトライ 3 回 × 500ms 分の時間は必ずかかるんや。
func TestCachePutRetriesOnLocked(t *testing.T) {
	path := cacheTestPath(t)
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("open test cache db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(context.Background(), `
		CREATE TABLE IF NOT EXISTS dat_cache (
			url TEXT PRIMARY KEY,
			body BLOB NOT NULL,
			last_modified TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'dat',
			updated_at TEXT NOT NULL
		);
	`); err != nil {
		t.Fatalf("migrate test cache: %v", err)
	}
	cache := &Cache{db: db}
	release := holdExclusiveLock(t, path)
	defer release()

	start := time.Now()
	err = cache.Put(context.Background(), "https://example.com/test/read.cgi/board/1/", []byte("body"), "", SourceDat)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Put should fail while the write lock is held")
	}
	if !strings.Contains(err.Error(), "database is locked") && !strings.Contains(err.Error(), "SQLITE_BUSY") {
		t.Fatalf("Put error = %v, want a locked error", err)
	}
	// リトライ 3 回 × 500ms = 1.5s 分はかかるはずや。かかってへんかったら
	// リトライしてへんことになるで。
	if elapsed < 1400*time.Millisecond {
		t.Fatalf("Put returned after %v, want at least ~1.5s of retries", elapsed)
	}
}

// TestCachePutRecoversAfterLockReleased は、ロックが途中で離れたら
// リトライで Put が成功することのテストや。
func TestCachePutRecoversAfterLockReleased(t *testing.T) {
	path := cacheTestPath(t)
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("open test cache db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(context.Background(), `
		CREATE TABLE IF NOT EXISTS dat_cache (
			url TEXT PRIMARY KEY,
			body BLOB NOT NULL,
			last_modified TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'dat',
			updated_at TEXT NOT NULL
		);
	`); err != nil {
		t.Fatalf("migrate test cache: %v", err)
	}
	cache := &Cache{db: db}
	release := holdExclusiveLock(t, path)
	go func() {
		time.Sleep(700 * time.Millisecond)
		release()
	}()

	url := "https://example.com/test/read.cgi/board/2/"
	if err := cache.Put(context.Background(), url, []byte("hello"), "", SourceDat); err != nil {
		t.Fatalf("Put should succeed after the lock is released: %v", err)
	}
	entry, ok, err := cache.Get(context.Background(), url)
	if err != nil || !ok {
		t.Fatalf("Get after Put: ok=%v err=%v", ok, err)
	}
	if string(entry.Body) != "hello" {
		t.Fatalf("cached body = %q, want %q", entry.Body, "hello")
	}
}

// TestCachePutNoRetryOnOtherError は、ロック以外のエラーでは
// リトライせえへんことのテストや。閉じたキャッシュへの Put は
// すぐ返ってこなあかん。
func TestCachePutNoRetryOnOtherError(t *testing.T) {
	cache := openBusyTestCache(t, 0)
	if err := cache.Close(); err != nil {
		t.Fatalf("close cache: %v", err)
	}
	start := time.Now()
	err := cache.Put(context.Background(), "https://example.com/test/read.cgi/board/3/", []byte("x"), "", SourceDat)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Put on a closed cache should fail")
	}
	if strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("closed-cache error should not be a locked error: %v", err)
	}
	if elapsed >= 400*time.Millisecond {
		t.Fatalf("Put on a closed cache took %v, want a fast failure without retries", elapsed)
	}
}

// TestCachePutConcurrent は、並行 Put が全部成功することのテストや。
// 既定の busy_timeout(10s) の素のキャッシュでやるで。
func TestCachePutConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent_cache.db")
	cache, err := OpenCache(path)
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	var wg sync.WaitGroup
	errs := make(chan error, 80)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				url := fmt.Sprintf("https://example.com/test/read.cgi/board/%d/%d/", g, i)
				if err := cache.Put(context.Background(), url, []byte("body"), "", SourceDat); err != nil {
					errs <- err
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Put failed: %v", err)
	}
}
