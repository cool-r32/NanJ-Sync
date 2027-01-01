package dbopen

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

const (
	// DefaultBusyTimeoutMs は DB 接続時の既定の busy_timeout（ミリ秒）。
	DefaultBusyTimeoutMs = 10000
)

var (
	// sqlitePlainHeader は平文 SQLite 3 ファイルの先頭 16 バイト固定マジック。
	sqlitePlainHeader = []byte("SQLite format 3\x00")

	// ErrEncryptedDBWithoutKey は鍵未設定の状態で暗号化済み（または非平文 SQLite）DB を
	// 開こうとしたときのエラー。平文として上書きしないために即終了する。
	ErrEncryptedDBWithoutKey = errors.New("dbopen: encrypted database exists but encryption key is not set")
	// ErrPlainDBWithKey は鍵設定済みの状態で平文のメイン DB を開こうとしたときのエラー。
	// 本計画の初期実装では自動移行を行わず、明示的にエラーで停止する。
	ErrPlainDBWithKey = errors.New("dbopen: plaintext database exists while encryption key is set")
	// ErrInvalidKey は暗号化済み DB を開いた直後の検証に失敗した（鍵違いまたは破損）エラー。
	ErrInvalidKey = errors.New("dbopen: failed to decrypt database (wrong key or corrupted file)")
)

// Options は SQLite DB を開く際のオプション。
type Options struct {
	// Key は 32 バイトの派生済み暗号化鍵。nil または空のときは従来どおり平文で開く。
	Key []byte
	// CacheMode が true のときは使い捨てキャッシュ DB として扱う。
	// 鍵設定時に平文のキャッシュ DB が残っていた場合、削除して暗号化形式で作り直す。
	CacheMode bool
	// ReadOnly が true のときは読み取り専用（mode=ro）で開く。
	ReadOnly bool
	// BusyTimeoutMs は PRAGMA busy_timeout の値（ミリ秒）。
	// 0 以下のときは ZeroBusyTimeout が true でない限り DefaultBusyTimeoutMs を使う。
	BusyTimeoutMs int
	// ZeroBusyTimeout が true のときは PRAGMA busy_timeout=0 を明示設定する（テスト用）。
	ZeroBusyTimeout bool
	// DisableWAL が true のときは PRAGMA journal_mode=WAL を設定しない（テスト用）。
	DisableWAL bool
}

type fileState int

const (
	stateMissing fileState = iota
	stateEmpty
	statePlain
	stateEncrypted
)

// IsPlainSQLiteFile は指定ファイルが存在し、先頭 16 バイトが平文 SQLite 3 の
// マジックと一致するかどうかを返す。
func IsPlainSQLiteFile(path string) (bool, error) {
	st, err := inspectDBFile(path)
	if err != nil {
		return false, err
	}
	return st == statePlain, nil
}

func inspectDBFile(path string) (fileState, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return stateMissing, nil
		}
		return stateMissing, fmt.Errorf("stat db file: %w", err)
	}
	if info.Size() == 0 {
		return stateEmpty, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return stateMissing, fmt.Errorf("open db file for header check: %w", err)
	}
	defer f.Close()

	var header [16]byte
	n, err := io.ReadFull(f, header[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return stateMissing, fmt.Errorf("read db header: %w", err)
	}
	if n == len(sqlitePlainHeader) && bytes.Equal(header[:], sqlitePlainHeader) {
		return statePlain, nil
	}
	return stateEncrypted, nil
}

func removeSQLiteFiles(path string) error {
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove sqlite file %s: %w", filepath.Base(p), err)
		}
	}
	return nil
}

// FileURI はファイルパスを SQLite の file: URI（クエリなし）へ変換する。
// パス中の %, ?, # をエスケープして URI クエリと誤認されないようにする。
func FileURI(path string) string {
	slashed := filepath.ToSlash(path)
	escaped := strings.NewReplacer(
		"%", "%25",
		"?", "%3f",
		"#", "%23",
	).Replace(slashed)
	return "file:" + escaped
}

// Open は SQLite DB を開き、init コールバック内で PRAGMA を設定する。
// 鍵が指定されている場合は方式 B（派生鍵を閉じ込めた専用 Adiantum VFS 登録＋
// init コールバック内でのダミー PRAGMA textkey）で開く。
// DSN の _pragma は使わず、単一接続（MaxOpenConns=1）に絞って返す。
func Open(path string, opts Options) (*sql.DB, error) {
	if len(opts.Key) != 0 && len(opts.Key) != KeySize {
		return nil, fmt.Errorf("encryption key must be %d bytes", KeySize)
	}
	if !opts.ReadOnly {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}

	state, err := inspectDBFile(path)
	if err != nil {
		return nil, err
	}

	encrypted := len(opts.Key) == KeySize
	if !encrypted {
		if state == stateEncrypted {
			return nil, ErrEncryptedDBWithoutKey
		}
	} else {
		if state == statePlain {
			if opts.CacheMode && !opts.ReadOnly {
				if err := removeSQLiteFiles(path); err != nil {
					return nil, fmt.Errorf("reset plaintext cache db: %w", err)
				}
				log.Printf("dbopen: 平文キャッシュ (%s) を削除して暗号化形式で作り直すで", filepath.Base(path))
				state = stateMissing
			} else {
				return nil, ErrPlainDBWithKey
			}
		}
	}

	busyMs := opts.BusyTimeoutMs
	if !opts.ZeroBusyTimeout && busyMs <= 0 {
		busyMs = DefaultBusyTimeoutMs
	}

	dsn := FileURI(path)
	var queryParams []string
	if encrypted {
		vfsName, err := RegisterKeyVFS(opts.Key)
		if err != nil {
			return nil, err
		}
		queryParams = append(queryParams, "vfs="+vfsName)
	}
	if opts.ReadOnly {
		queryParams = append(queryParams, "mode=ro")
	}
	if len(queryParams) > 0 {
		dsn += "?" + strings.Join(queryParams, "&")
	}

	db, err := driver.Open(dsn, func(c *sqlite3.Conn) error {
		// PRAGMA の実行順は重要: 鍵 → busy_timeout → journal_mode の順で設定する。
		if encrypted {
			if err := c.Exec("PRAGMA textkey='init'"); err != nil {
				return fmt.Errorf("set encryption key: %w", err)
			}
		}
		if err := c.Exec(fmt.Sprintf("PRAGMA busy_timeout=%d", busyMs)); err != nil {
			return fmt.Errorf("set busy_timeout: %w", err)
		}
		if !opts.DisableWAL && !opts.ReadOnly {
			if err := c.Exec("PRAGMA journal_mode=WAL"); err != nil {
				return fmt.Errorf("set journal_mode: %w", err)
			}
			if err := c.Exec("PRAGMA synchronous=NORMAL"); err != nil {
				return fmt.Errorf("set synchronous: %w", err)
			}
		}
		if err := c.Exec("PRAGMA temp_store=MEMORY"); err != nil {
			return fmt.Errorf("set temp_store: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// 単一接続＋WAL でプロセス内の同時書き込み SQLITE_BUSY を抑止する。
	db.SetMaxOpenConns(1)

	// 既存の暗号化 DB を開いた場合は、鍵の正しさを直後に検証する。
	if encrypted && state == stateEncrypted {
		var count int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master`).Scan(&count); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("%w: %v", ErrInvalidKey, err)
		}
	}

	return db, nil
}

// IsBusy は SQLite のロック競合（SQLITE_BUSY）エラーかどうかを判定する。
// コード判定（errors.Is）を優先しつつ、既存の文字列判定も残す。
func IsBusy(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sqlite3.BUSY) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "SQLITE_BUSY")
}

// IsUniqueConstraint は SQLite の一意制約違反（UNIQUE / PRIMARY KEY 等）かどうかを判定する。
// コード判定（errors.Is）を優先しつつ、既存の文字列判定も残す。
func IsUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sqlite3.CONSTRAINT_UNIQUE) ||
		errors.Is(err, sqlite3.CONSTRAINT_PRIMARYKEY) ||
		errors.Is(err, sqlite3.CONSTRAINT) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "constraint")
}
