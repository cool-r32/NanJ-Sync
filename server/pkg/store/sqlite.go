package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
	// writeMu は DB への書き込みを直列化する mutex や (C1)。
	// 書き込みメソッドは choke point の 1 箇所だけでこれを取るで。
	// ラッパー側・内部ヘルパーでは絶対に取らへん（二重ロックは
	// デッドロックになるからな）。読み取りは対象外や。
	// retryOnLocked は残しとる — 直列化の保険や。
	writeMu sync.Mutex

	// authCache は検証済み DB ユーザー資格の短命キャッシュや。
	// 同一ユーザーが /thumb 等を並列読み込みしたときに毎回 19MiB の
	// Argon2id を走らせんようにするで。パスワード変更・権限変更・
	// ユーザー削除/作成時に即時無効化するんや。
	authCacheMu  sync.Mutex
	authCache    map[string]authCacheEntry
	authCacheGen uint64
}

var nowFunc = time.Now

func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}

	dsn := dbPath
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
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// 単一接続＋WAL でプロセス内の同時書き込み SQLITE_BUSY を根絶するで。
	db.SetMaxOpenConns(1)

	store := &Store{db: db}
	if err := store.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}

	return store, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) HealthCheck(ctx context.Context) error {
	return retryOnLockedErr(ctx, func() error {
		return s.db.PingContext(ctx)
	})
}

func isDatabaseLockedError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "SQLITE_BUSY")
}

func retryOnLocked[T any](ctx context.Context, op func() (T, error)) (T, error) {
	for i := 0; i < 15; i++ {
		res, err := op()
		if err == nil || !isDatabaseLockedError(err) {
			return res, err
		}
		select {
		case <-ctx.Done():
			var zero T
			return zero, fmt.Errorf("context canceled during retry: %w", ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
	return op()
}

func retryOnLockedErr(ctx context.Context, op func() error) error {
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, op()
	})
	return err
}

// withWriteTx は writeMu（最外周の単一ロック）+ retryOnLocked + BeginTx/Rollback を統一するんや。
// トランザクションの Commit は fn 側で明示的に呼ぶで (早期リターンやロールバック後の参照に対応)。
func (s *Store) withWriteTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return retryOnLockedErr(ctx, func() error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin tx: %w", err)
		}
		defer tx.Rollback()
		return fn(tx)
	})
}

// withWriteTxResult は戻り値付きの withWriteTx や。
func withWriteTxResult[T any](s *Store, ctx context.Context, fn func(tx *sql.Tx) (T, error)) (T, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return retryOnLocked(ctx, func() (T, error) {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			var zero T
			return zero, fmt.Errorf("begin tx: %w", err)
		}
		defer tx.Rollback()
		return fn(tx)
	})
}

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func loadClientSync(ctx context.Context, tx *sql.Tx, username string) (sql.NullInt64, error) {
	var currentSync sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT sync_number FROM clients WHERE username = ?`, username).Scan(&currentSync); err != nil && err != sql.ErrNoRows {
		return sql.NullInt64{}, fmt.Errorf("load client sync: %w", err)
	}
	return currentSync, nil
}

// bumpClientSync はクライアントの sync_number を進めるんや。
// lastSyncAt が空でないときだけ last_sync_at も更新するで
// (archived / フォルダ移動・削除は従来どおり sync_number のみ更新)。
func bumpClientSync(ctx context.Context, tx *sql.Tx, username string, current sql.NullInt64, next int64, lastSyncAt string) error {
	if !current.Valid {
		return nil
	}
	if lastSyncAt != "" {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clients
			SET sync_number = ?, last_sync_at = ?
			WHERE username = ?
		`, next, lastSyncAt, username); err != nil {
			return fmt.Errorf("update client sync: %w", err)
		}
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE clients
		SET sync_number = ?
		WHERE username = ?
	`, next, username); err != nil {
		return fmt.Errorf("update client sync: %w", err)
	}
	return nil
}
