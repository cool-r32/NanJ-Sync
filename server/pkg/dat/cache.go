package dat

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Cache は生の DAT ファイルを専用の SQLite データベースファイルに
// 保存するやつや。同期データベースとは別ファイルやで。同期 DB には
// ユーザーのお気に入りと既読位置が入っとる — 毎日バックアップできるよう
// 小さく保たなあかんデータや — 一方で DAT 本文はでかくて取り直しも
// できるから、別に住まわせとるんや（2026-12-03 の決定や：dat_cache は
// 別ファイルや）。
type Cache struct {
	db       *sql.DB
	MaxBytes int64 // 0 のときは DefaultMaxCacheBytes を使うで
	hasLRU   bool  // OpenCache で size/last_used_at 列を整備済みかどうか
}

const (
	// DefaultMaxCacheBytes は dat_cache の総容量上限や (256 MiB)。
	DefaultMaxCacheBytes = 256 << 20
	// datCacheTimeFormat は LRU ソートが正確に時系列順になる固定幅 UTC 形式や。
	datCacheTimeFormat = "2006-01-02T15:04:05.000000000Z"
)

// Entry はキャッシュされた DAT ファイル1件分や：生の Shift_JIS
// バイト列に、条件付きで取り直すためのバリデータが付いとるやつやで。
type Entry struct {
	URL          string
	Body         []byte
	LastModified string // Last-Modified ヘッダの値そのままや；無かったら "" や
	Source       string // SourceDat か SourceOyster のどっちかや
	UpdatedAt    string
}

const (
	SourceDat    = "dat"
	SourceOyster = "oyster"
	// SourceRawmode は したらば の rawmode.cgi から取ってきた
	// コンテンツに付ける印や（shitaraba.go を見てや）。
	SourceRawmode = "rawmode"
)

func OpenCache(path string) (*Cache, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create dat cache dir: %w", err)
	}

	dsn := path
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	if !strings.Contains(dsn, "busy_timeout") {
		dsn += sep + "_pragma=busy_timeout(10000)"
		sep = "&"
	}
	if !strings.Contains(dsn, "journal_mode") {
		dsn += sep + "_pragma=journal_mode(WAL)"
		sep = "&"
	}
	if !strings.Contains(dsn, "synchronous") {
		dsn += sep + "_pragma=synchronous(NORMAL)"
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open dat cache: %w", err)
	}
	db.SetMaxOpenConns(1)

	cache := &Cache{db: db, MaxBytes: DefaultMaxCacheBytes, hasLRU: true}
	if _, err := db.ExecContext(context.Background(), `
		CREATE TABLE IF NOT EXISTS dat_cache (
			url TEXT PRIMARY KEY,
			body BLOB NOT NULL,
			last_modified TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'dat',
			updated_at TEXT NOT NULL,
			size INTEGER NOT NULL DEFAULT 0,
			last_used_at TEXT NOT NULL DEFAULT ''
		);
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate dat cache: %w", err)
	}
	if err := ensureDatCacheColumn(context.Background(), db, "size", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureDatCacheColumn(context.Background(), db, "last_used_at", "TEXT NOT NULL DEFAULT ''"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(context.Background(), `
		CREATE INDEX IF NOT EXISTS dat_cache_last_used ON dat_cache (last_used_at);
		UPDATE dat_cache SET size = LENGTH(body) WHERE size = 0 AND LENGTH(body) > 0;
		UPDATE dat_cache SET last_used_at = updated_at WHERE last_used_at = '';
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate dat cache index: %w", err)
	}
	return cache, nil
}

func ensureDatCacheColumn(ctx context.Context, db *sql.DB, column, def string) error {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(dat_cache)`)
	if err != nil {
		return fmt.Errorf("inspect dat_cache: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, colType string
		var dflt any
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return fmt.Errorf("scan dat_cache info: %w", err)
		}
		if strings.EqualFold(name, column) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate dat_cache info: %w", err)
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE dat_cache ADD COLUMN %s %s`, column, def)); err != nil {
		return fmt.Errorf("add dat_cache.%s: %w", column, err)
	}
	return nil
}

func (c *Cache) Close() error {
	return c.db.Close()
}

// Get はスレッド URL のキャッシュエントリを返すやつや。無かったら ok=false やで。
func (c *Cache) Get(ctx context.Context, threadURL string) (Entry, bool, error) {
	var entry Entry
	var err error
	for attempt := 0; attempt <= datCachePutRetries; attempt++ {
		err = c.db.QueryRowContext(ctx, `
			SELECT url, body, last_modified, source, updated_at
			FROM dat_cache
			WHERE url = ?
		`, threadURL).Scan(&entry.URL, &entry.Body, &entry.LastModified, &entry.Source, &entry.UpdatedAt)
		if err == nil {
			if c.hasLRU {
				_, _ = c.db.ExecContext(ctx, `
					UPDATE dat_cache SET last_used_at = ? WHERE url = ?
				`, time.Now().UTC().Format(datCacheTimeFormat), threadURL)
			}
			return entry, true, nil
		}
		if err == sql.ErrNoRows {
			return Entry{}, false, nil
		}
		if !isDatCacheLockedError(err) || attempt == datCachePutRetries {
			break
		}
		select {
		case <-time.After(datCachePutRetryInterval):
		case <-ctx.Done():
			return Entry{}, false, fmt.Errorf("get dat cache: %w", ctx.Err())
		}
	}
	return Entry{}, false, fmt.Errorf("get dat cache: %w", err)
}

// isDatCacheLockedError は DB ロック失敗かどうかや。store 層の
// isDatabaseLockedError と同じ判定文字列や（dat→store の依存を
// 避けるため直書きしとるで。変えるときは両方いっしょに変えるんや）。
func isDatCacheLockedError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "SQLITE_BUSY")
}

// datCachePutRetries は Put のリトライ回数や。DSN の busy_timeout(10s)
// では拾えへん競合（昇格デッドロック等）だけを拾う設計やで。
const datCachePutRetries = 3
const datCachePutRetryInterval = 500 * time.Millisecond

// Put はスレッド URL の DAT をキャッシュに保存（または差し替え）するやつや。
// DB ロック失敗のときだけ最大 3 回・500ms 間隔でリトライするで。
// リトライしたときは必ずログを出すんや（呼び出し側は失敗を黙って捨てる
// から、ここで出さへんと効果を検証できへん）。
func (c *Cache) maxBytes() int64 {
	if c.MaxBytes > 0 {
		return c.MaxBytes
	}
	return DefaultMaxCacheBytes
}

func (c *Cache) Put(ctx context.Context, threadURL string, body []byte, lastModified, source string) error {
	var err error
	for attempt := 0; attempt <= datCachePutRetries; attempt++ {
		err = c.putTx(ctx, threadURL, body, lastModified, source)
		if err == nil {
			return nil
		}
		if !isDatCacheLockedError(err) || attempt == datCachePutRetries {
			break
		}
		log.Printf("dat キャッシュ: %s 書き込みが競合しとるで、リトライするわ (%d/%d): %v", threadURL, attempt+1, datCachePutRetries, err)
		select {
		case <-time.After(datCachePutRetryInterval):
		case <-ctx.Done():
			return fmt.Errorf("put dat cache: %w", ctx.Err())
		}
	}
	return fmt.Errorf("put dat cache: %w", err)
}

func (c *Cache) putTx(ctx context.Context, threadURL string, body []byte, lastModified, source string) error {
	now := time.Now().UTC().Format(datCacheTimeFormat)
	if !c.hasLRU {
		_, err := c.db.ExecContext(ctx, `
			INSERT INTO dat_cache (url, body, last_modified, source, updated_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(url) DO UPDATE SET
				body = excluded.body,
				last_modified = excluded.last_modified,
				source = excluded.source,
				updated_at = excluded.updated_at
		`, threadURL, body, lastModified, source, now)
		return err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO dat_cache (url, body, last_modified, source, updated_at, size, last_used_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET
			body = excluded.body,
			last_modified = excluded.last_modified,
			source = excluded.source,
			updated_at = excluded.updated_at,
			size = excluded.size,
			last_used_at = excluded.last_used_at
	`, threadURL, body, lastModified, source, now, len(body), now); err != nil {
		return err
	}
	limit := c.maxBytes()
	var total int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0) FROM dat_cache`).Scan(&total); err != nil {
		return err
	}
	for total > limit {
		var victimURL string
		var victimSize int64
		err := tx.QueryRowContext(ctx, `
			SELECT url, size FROM dat_cache
			WHERE url != ?
			ORDER BY last_used_at ASC
			LIMIT 1
		`, threadURL).Scan(&victimURL, &victimSize)
		if err == sql.ErrNoRows {
			break
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM dat_cache WHERE url = ?`, victimURL); err != nil {
			return err
		}
		total -= victimSize
	}
	return tx.Commit()
}
