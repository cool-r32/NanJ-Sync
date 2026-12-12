package dat

import (
	"context"
	"database/sql"
	"fmt"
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
	db *sql.DB
}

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
	if !strings.Contains(dsn, "?") {
		dsn += "?_pragma=busy_timeout(10000)"
	} else if !strings.Contains(dsn, "busy_timeout") {
		dsn += "&_pragma=busy_timeout(10000)"
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open dat cache: %w", err)
	}

	cache := &Cache{db: db}
	if _, err := db.ExecContext(context.Background(), `
		CREATE TABLE IF NOT EXISTS dat_cache (
			url TEXT PRIMARY KEY,
			body BLOB NOT NULL,
			last_modified TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'dat',
			updated_at TEXT NOT NULL
		);
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate dat cache: %w", err)
	}
	return cache, nil
}

func (c *Cache) Close() error {
	return c.db.Close()
}

// Get はスレッド URL のキャッシュエントリを返すやつや。無かったら ok=false やで。
func (c *Cache) Get(ctx context.Context, threadURL string) (Entry, bool, error) {
	var entry Entry
	err := c.db.QueryRowContext(ctx, `
		SELECT url, body, last_modified, source, updated_at
		FROM dat_cache
		WHERE url = ?
	`, threadURL).Scan(&entry.URL, &entry.Body, &entry.LastModified, &entry.Source, &entry.UpdatedAt)
	if err == sql.ErrNoRows {
		return Entry{}, false, nil
	}
	if err != nil {
		return Entry{}, false, fmt.Errorf("get dat cache: %w", err)
	}
	return entry, true, nil
}

// Put はスレッド URL の DAT をキャッシュに保存（または差し替え）するやつや。
func (c *Cache) Put(ctx context.Context, threadURL string, body []byte, lastModified, source string) error {
	_, err := c.db.ExecContext(ctx, `
		INSERT INTO dat_cache (url, body, last_modified, source, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET
			body = excluded.body,
			last_modified = excluded.last_modified,
			source = excluded.source,
			updated_at = excluded.updated_at
	`, threadURL, body, lastModified, source, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("put dat cache: %w", err)
	}
	return nil
}
