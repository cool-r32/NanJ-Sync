package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/romtenma/monasync/pkg/dbopen"
)

const maxCachedDailyDBs = 7

type dailyDBEntry struct {
	day      string
	db       *sql.DB
	walMode  bool
	lastUsed uint64
}

type dailyDBPool struct {
	kind      string
	dir       string
	masterKey []byte
	infoFn    func(day string) string
	migrateFn func(ctx context.Context, db *sql.DB) error

	mu      sync.Mutex
	entries map[string]*dailyDBEntry
	useSeq  uint64
}

func newReadDBPool(dbPath string, masterKey []byte) *dailyDBPool {
	return &dailyDBPool{
		kind:      "read",
		dir:       ReadDBDir(dbPath),
		masterKey: masterKey,
		infoFn:    dbopen.ReadDBInfo,
		migrateFn: migrateReadDB,
		entries:   make(map[string]*dailyDBEntry),
	}
}

func newPostDBPool(dbPath string, masterKey []byte) *dailyDBPool {
	return &dailyDBPool{
		kind:      "post",
		dir:       PostDBDir(dbPath),
		masterKey: masterKey,
		infoFn:    dbopen.PostDBInfo,
		migrateFn: migratePostDB,
		entries:   make(map[string]*dailyDBEntry),
	}
}

func migrateReadDB(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS read_history (
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			title TEXT NOT NULL,
			viewed_at TEXT NOT NULL,
			viewed_ns INTEGER NOT NULL DEFAULT 0,
			seq INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (username, url)
		);
		CREATE INDEX IF NOT EXISTS read_history_user_order
			ON read_history (username, viewed_ns DESC, seq DESC, url ASC);

		CREATE TABLE IF NOT EXISTS sync_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL,
			client_name TEXT NOT NULL,
			client_version TEXT NOT NULL,
			os TEXT NOT NULL,
			sync_number INTEGER NOT NULL,
			created_at TEXT NOT NULL,
			created_ns INTEGER NOT NULL DEFAULT 0,
			legacy_id INTEGER
		);
		CREATE INDEX IF NOT EXISTS sync_logs_user_created
			ON sync_logs (username, created_ns DESC, id DESC);
		CREATE UNIQUE INDEX IF NOT EXISTS sync_logs_legacy_id_unique
			ON sync_logs (legacy_id) WHERE legacy_id IS NOT NULL;
	`)
	if err != nil {
		return fmt.Errorf("migrate read db: %w", err)
	}
	return nil
}

func migratePostDB(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS post_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			title TEXT NOT NULL,
			excerpt TEXT NOT NULL,
			ip TEXT NOT NULL DEFAULT '',
			post_number INTEGER NOT NULL DEFAULT 0,
			posted_at TEXT NOT NULL,
			posted_ns INTEGER NOT NULL DEFAULT 0,
			legacy_id INTEGER
		);
		CREATE INDEX IF NOT EXISTS post_history_user_order
			ON post_history (username, posted_ns DESC, id DESC);
		CREATE UNIQUE INDEX IF NOT EXISTS post_history_legacy_id_unique
			ON post_history (legacy_id) WHERE legacy_id IS NOT NULL;
	`)
	if err != nil {
		return fmt.Errorf("migrate post db: %w", err)
	}
	if err := ensureColumn(ctx, db, "post_history", "ip", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(ctx, db, "post_history", "post_number", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// 既存 DB 移行後に post_number 参照インデックスを作成する。
	if _, err := db.ExecContext(ctx, `
		CREATE INDEX IF NOT EXISTS post_history_user_postnum
			ON post_history (username, url) WHERE post_number > 0;
	`); err != nil {
		return fmt.Errorf("create post_history_user_postnum index: %w", err)
	}
	return nil
}

func (p *dailyDBPool) deriveKey(day string) ([]byte, error) {
	if len(p.masterKey) != dbopen.KeySize {
		return nil, nil
	}
	return dbopen.DeriveKey(p.masterKey, p.infoFn(day))
}

func (p *dailyDBPool) pathForDay(day string) string {
	return filepath.Join(p.dir, day+".db")
}

func (p *dailyDBPool) listDaysDesc() ([]string, error) {
	return listDailyDBDaysDesc(p.dir)
}

func (p *dailyDBPool) evictLocked(keepDay string) {
	for len(p.entries) >= maxCachedDailyDBs {
		var oldestDay string
		var oldestSeq uint64
		for day, entry := range p.entries {
			if day == keepDay {
				continue
			}
			if oldestDay == "" || entry.lastUsed < oldestSeq {
				oldestDay = day
				oldestSeq = entry.lastUsed
			}
		}
		if oldestDay == "" {
			return
		}
		_ = p.entries[oldestDay].db.Close()
		delete(p.entries, oldestDay)
	}
}

func (p *dailyDBPool) closeNonTodayLocked(today string) {
	for day, entry := range p.entries {
		// 過去日の WAL 接続だけを閉じる。日付跨ぎ直後に遅れて届いた前日分書き込みが
		// 当日（より新しい日付）の WAL 接続を誤って閉じないようにするため < で判定する。
		if day < today && entry.walMode {
			_ = entry.db.Close()
			delete(p.entries, day)
		}
	}
}

func (p *dailyDBPool) openLocked(ctx context.Context, day string, create bool, wal bool) (*sql.DB, bool, error) {
	path := p.pathForDay(day)
	if !create {
		if _, err := os.Stat(path); err != nil {
			if os.IsNotExist(err) {
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("stat %s db %s: %w", p.kind, day, err)
		}
	}

	if wal {
		p.closeNonTodayLocked(day)
	}

	if entry, ok := p.entries[day]; ok {
		if !wal || entry.walMode {
			p.useSeq++
			entry.lastUsed = p.useSeq
			return entry.db, true, nil
		}
		_ = entry.db.Close()
		delete(p.entries, day)
	}

	key, err := p.deriveKey(day)
	if err != nil {
		return nil, false, fmt.Errorf("derive %s db key (%s): %w", p.kind, day, err)
	}
	db, err := dbopen.Open(path, dbopen.Options{
		Key:        key,
		DisableWAL: !wal,
	})
	if err != nil {
		return nil, false, fmt.Errorf("open %s db (%s): %w", p.kind, day, err)
	}
	if err := p.migrateFn(ctx, db); err != nil {
		_ = db.Close()
		return nil, false, err
	}

	p.evictLocked(day)
	p.useSeq++
	p.entries[day] = &dailyDBEntry{
		day:      day,
		db:       db,
		walMode:  wal,
		lastUsed: p.useSeq,
	}
	return db, true, nil
}

// withWriteDB は指定日の DB を書き込み用に開いて fn を実行する。
// プール mutex を保持したまま呼び出すことで、evict や closeNonToday との競合を防ぐ。
// 呼び出し側は fn 内から writeMu や別プールの mutex を取得してはならない。
func (p *dailyDBPool) withWriteDB(ctx context.Context, day string, wal bool, fn func(db *sql.DB) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	db, _, err := p.openLocked(ctx, day, true, wal)
	if err != nil {
		return err
	}
	return fn(db)
}

// withExistingReadDB は指定日の DB が存在する場合だけ読み取り用に開いて fn を実行する。
// 存在しなければ (false, nil) を返す。
func (p *dailyDBPool) withExistingReadDB(ctx context.Context, day string, fn func(db *sql.DB) error) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	db, ok, err := p.openLocked(ctx, day, false, false)
	if err != nil || !ok {
		return ok, err
	}
	return true, fn(db)
}

// withExistingReadDBNoEvict は指定日の DB が存在する場合に読み取り用に開く。
// キャッシュ満杯時は一時接続として開いて即座に閉じることで、直近 7 日分のホット接続を追い出さない。
func (p *dailyDBPool) withExistingReadDBNoEvict(ctx context.Context, day string, fn func(db *sql.DB) error) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if entry, ok := p.entries[day]; ok {
		p.useSeq++
		entry.lastUsed = p.useSeq
		return true, fn(entry.db)
	}
	if len(p.entries) < maxCachedDailyDBs {
		db, ok, err := p.openLocked(ctx, day, false, false)
		if err != nil || !ok {
			return ok, err
		}
		return true, fn(db)
	}
	path := p.pathForDay(day)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("stat %s db %s: %w", p.kind, day, err)
	}
	key, err := p.deriveKey(day)
	if err != nil {
		return false, fmt.Errorf("derive %s db key (%s): %w", p.kind, day, err)
	}
	db, err := dbopen.Open(path, dbopen.Options{
		Key:        key,
		DisableWAL: true,
	})
	if err != nil {
		return false, fmt.Errorf("open %s db (%s): %w", p.kind, day, err)
	}
	defer db.Close()
	if err := p.migrateFn(ctx, db); err != nil {
		return false, err
	}
	return true, fn(db)
}

// verifyLatest は起動時に存在する最新日の日次 DB を検証し、
// 鍵未設定・鍵不一致・平文と暗号化の混在を即座に検出する。
// 起動速度を優先し、過去日 DB は参照・掃除時に都度検証する。
// 異常終了直後の未チェックポイント WAL を回復できるよう ReadOnly は指定しない。
func (p *dailyDBPool) verifyLatest(ctx context.Context) error {
	days, err := p.listDaysDesc()
	if err != nil {
		return fmt.Errorf("list %s dbs: %w", p.kind, err)
	}
	if len(days) == 0 {
		return nil
	}
	day := days[0]
	key, err := p.deriveKey(day)
	if err != nil {
		return fmt.Errorf("derive %s db key (%s): %w", p.kind, day, err)
	}
	db, err := dbopen.Open(p.pathForDay(day), dbopen.Options{
		Key:        key,
		DisableWAL: true,
	})
	if err != nil {
		return fmt.Errorf("verify %s db (%s): %w", p.kind, day, err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master`).Scan(&count); err != nil {
		return fmt.Errorf("verify %s db schema (%s): %w", p.kind, day, err)
	}
	return nil
}

// purgeUser は全既存日次 DB から指定ユーザーの行を削除する。
// ロック順序は writeMu -> p.mu の片方向のみとし、p.mu 内から writeMu を取得してはならない。
// キャッシュ外の過去日 DB は一時的に開いて確認・削除後に即座に閉じることで接続キャッシュを汚さない。
func (p *dailyDBPool) purgeUser(ctx context.Context, username string, tables []string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	days, err := p.listDaysDesc()
	if err != nil {
		return fmt.Errorf("list %s dbs for purge: %w", p.kind, err)
	}
	for _, day := range days {
		if entry, ok := p.entries[day]; ok {
			if err := purgeTablesInDB(ctx, p.kind, day, entry.db, username, tables); err != nil {
				return err
			}
			continue
		}
		key, err := p.deriveKey(day)
		if err != nil {
			return fmt.Errorf("derive %s db key (%s): %w", p.kind, day, err)
		}
		db, err := dbopen.Open(p.pathForDay(day), dbopen.Options{
			Key:        key,
			DisableWAL: true,
		})
		if err != nil {
			return fmt.Errorf("open %s db for purge (%s): %w", p.kind, day, err)
		}
		perr := purgeTablesInDB(ctx, p.kind, day, db, username, tables)
		_ = db.Close()
		if perr != nil {
			return perr
		}
	}
	return nil
}

func purgeTablesInDB(ctx context.Context, kind, day string, db *sql.DB, username string, tables []string) error {
	for _, table := range tables {
		var dummy int
		err := retryOnLockedErr(ctx, func() error {
			return db.QueryRowContext(ctx, fmt.Sprintf(`SELECT 1 FROM %s WHERE username = ? LIMIT 1`, table), username).Scan(&dummy)
		})
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return fmt.Errorf("check %s.%s (%s): %w", kind, table, day, err)
		}
		if _, err := retryOnLocked(ctx, func() (sql.Result, error) {
			return db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE username = ?`, table), username)
		}); err != nil {
			return fmt.Errorf("purge %s.%s (%s): %w", kind, table, day, err)
		}
	}
	return nil
}

func (p *dailyDBPool) pingActive(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for day, entry := range p.entries {
		if err := retryOnLockedErr(ctx, func() error {
			return entry.db.PingContext(ctx)
		}); err != nil {
			return fmt.Errorf("ping %s db (%s): %w", p.kind, day, err)
		}
	}
	return nil
}

func (p *dailyDBPool) closeNonToday(today string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closeNonTodayLocked(today)
}

func (p *dailyDBPool) closeAllNonToday(today string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for day, entry := range p.entries {
		if day != today {
			_ = entry.db.Close()
			delete(p.entries, day)
		}
	}
}

func (p *dailyDBPool) closeAll() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	var firstErr error
	for day, entry := range p.entries {
		if err := entry.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		delete(p.entries, day)
	}
	return firstErr
}
