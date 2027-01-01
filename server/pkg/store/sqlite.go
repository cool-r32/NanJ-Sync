package store

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/romtenma/monasync/pkg/dbopen"
)

type Store struct {
	db        *sql.DB
	dbPath    string
	masterKey []byte
	readPool  *dailyDBPool
	postPool  *dailyDBPool
	readSeq   atomic.Int64

	// writeMu は DB への書き込みを直列化する mutex (C1)。
	// 書き込みメソッドは choke point の 1 箇所だけでこれを取得する。
	// ラッパー側・内部ヘルパーでは絶対に取得しない（二重ロックは
	// デッドロックになるため）。読み取りは対象外。
	// retryOnLocked は直列化の保険として残している。
	writeMu sync.Mutex

	// authCache は検証済み DB ユーザー資格の短命キャッシュ。
	// 同一ユーザーが /thumb 等を並列読み込みしたときに毎回 19MiB の
	// Argon2id を走らせないようにする。パスワード変更・権限変更・
	// ユーザー削除/作成時に即時無効化する。
	authCacheMu  sync.Mutex
	authCache    map[authCacheKey]authCacheEntry
	authCacheGen uint64
}

var nowFunc = time.Now

func Open(dbPath string) (*Store, error) {
	return OpenWithKey(dbPath, nil)
}

// OpenWithKey は 32 バイトのマスター鍵（nil なら平文）を使ってストアを開く。
// ユーザー DB・日次読み込み DB・日次書き込み DB はそれぞれ HKDF で派生した別鍵で開く。
func OpenWithKey(dbPath string, masterKey []byte) (*Store, error) {
	if len(masterKey) != 0 && len(masterKey) != dbopen.KeySize {
		return nil, fmt.Errorf("master key must be %d bytes", dbopen.KeySize)
	}
	var keyCopy []byte
	var userDBKey []byte
	if len(masterKey) == dbopen.KeySize {
		keyCopy = make([]byte, dbopen.KeySize)
		copy(keyCopy, masterKey)
		var err error
		userDBKey, err = dbopen.DeriveKey(keyCopy, dbopen.InfoMainDB)
		if err != nil {
			return nil, fmt.Errorf("derive user db key: %w", err)
		}
	}

	db, err := dbopen.Open(dbPath, dbopen.Options{Key: userDBKey})
	if err != nil {
		return nil, err
	}

	store := &Store{
		db:        db,
		dbPath:    dbPath,
		masterKey: keyCopy,
		readPool:  newReadDBPool(dbPath, keyCopy),
		postPool:  newPostDBPool(dbPath, keyCopy),
	}
	ctx := context.Background()
	if err := store.readPool.verifyLatest(ctx); err != nil {
		_ = store.Close()
		return nil, err
	}
	if err := store.postPool.verifyLatest(ctx); err != nil {
		_ = store.Close()
		return nil, err
	}
	if err := store.migrate(ctx); err != nil {
		_ = store.Close()
		return nil, err
	}

	return store, nil
}

func (s *Store) Close() error {
	var firstErr error
	if s.readPool != nil {
		if err := s.readPool.closeAll(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.postPool != nil {
		if err := s.postPool.closeAll(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.db != nil {
		if err := s.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Store) HealthCheck(ctx context.Context) error {
	if err := retryOnLockedErr(ctx, func() error {
		return s.db.PingContext(ctx)
	}); err != nil {
		return err
	}
	if s.readPool != nil {
		if err := s.readPool.pingActive(ctx); err != nil {
			return err
		}
	}
	if s.postPool != nil {
		if err := s.postPool.pingActive(ctx); err != nil {
			return err
		}
	}
	return nil
}

func isDatabaseLockedError(err error) bool {
	return dbopen.IsBusy(err)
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

// withWriteTx は writeMu（最外周の単一ロック）+ retryOnLocked + BeginTx/Rollback を統一する。
// トランザクションの Commit は fn 側で明示的に呼ぶ (早期リターンやロールバック後の参照に対応)。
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

// withWriteTxResult は戻り値付きの withWriteTx。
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

// bumpClientSync はクライアントの sync_number を進める。
// lastSyncAt が空でないときだけ last_sync_at も更新する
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
