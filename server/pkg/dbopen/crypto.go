package dbopen

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/ncruces/go-sqlite3/vfs"
	"github.com/ncruces/go-sqlite3/vfs/adiantum"
	"golang.org/x/crypto/hkdf"
	baseadiantum "lukechampine.com/adiantum"
	"lukechampine.com/adiantum/hbsh"
)

const (
	// KeySize はマスター鍵および派生鍵のバイト長（256-bit）。
	KeySize = 32

	// InfoMainDB は同期 DB（monasync.db）用の HKDF info 文字列。
	InfoMainDB = "nanjsync:v1:db:monasync"
	// InfoDatCacheDB は DAT キャッシュ DB（dat_cache.db）用の HKDF info 文字列。
	InfoDatCacheDB = "nanjsync:v1:db:dat_cache"
	// InfoThumbCacheDB はサムネイルキャッシュ DB（thumb_cache.db）用の HKDF info 文字列。
	InfoThumbCacheDB = "nanjsync:v1:db:thumb_cache"
)

// JarInfo は正規化済みユーザー名に対する cookie jar 用 HKDF info / AAD 文字列を返す。
func JarInfo(normalizedUsername string) string {
	return "nanjsync:v1:jar:" + normalizedUsername
}

// ReadDBInfo は日次読み込み DB（<stem>_read/YYYY-MM-DD.db）用の HKDF info 文字列を返す。
func ReadDBInfo(day string) string {
	return "nanjsync:v1:db:read:" + day
}

// PostDBInfo は日次書き込み DB（<stem>_post/YYYY-MM-DD.db）用の HKDF info 文字列を返す。
func PostDBInfo(day string) string {
	return "nanjsync:v1:db:post:" + day
}

// DeriveKey は 32 バイトのマスター鍵から HKDF-SHA256 で用途別の 32 バイト鍵を派生する。
// Adiantum VFS はブロック位置を tweak とする決定的暗号であるため、
// ファイルごとに必ず異なる info で鍵を派生すること。
func DeriveKey(masterKey []byte, info string) ([]byte, error) {
	if len(masterKey) != KeySize {
		return nil, fmt.Errorf("master key must be %d bytes", KeySize)
	}
	if info == "" {
		return nil, errors.New("hkdf info is required")
	}
	r := hkdf.New(sha256.New, masterKey, nil, []byte(info))
	derived := make([]byte, KeySize)
	if _, err := io.ReadFull(r, derived); err != nil {
		return nil, fmt.Errorf("derive key: %w", err)
	}
	return derived, nil
}

// fixedKeyCreator は方式 B 用の HBSHCreator 実装。
// メモリ上の派生済み 32 バイト鍵を保持し、DSN にも SQL にも鍵文字列を出さずに
// PRAGMA textkey='init'（ダミー文字列）をトリガとして Adiantum VFS を有効化する。
// 一時ファイル（secret == ""）は従来どおりランダム鍵を使う。
type fixedKeyCreator struct {
	key []byte
}

func (f fixedKeyCreator) KDF(secret string) []byte {
	if secret == "" {
		tmpKey := make([]byte, KeySize)
		_, _ = rand.Read(tmpKey)
		return tmpKey
	}
	return f.key
}

func (f fixedKeyCreator) HBSH(key []byte) *hbsh.HBSH {
	if len(key) != KeySize {
		return nil
	}
	return baseadiantum.New(key)
}

var (
	vfsSeq   atomic.Uint64
	vfsMu    sync.Mutex
	vfsByKey = make(map[[sha256.Size]byte]string)
)

// RegisterKeyVFS は派生済み 32 バイト鍵を閉じ込めた Adiantum 暗号化 VFS を
// 登録して名前を返す。同一の派生鍵に対しては既存の登録名を再利用し、
// 日次 DB の開閉でグローバル VFS 登録が増え続けないようにする。
func RegisterKeyVFS(derivedKey []byte) (string, error) {
	if len(derivedKey) != KeySize {
		return "", fmt.Errorf("encryption key must be %d bytes", KeySize)
	}
	digest := sha256.Sum256(derivedKey)

	vfsMu.Lock()
	defer vfsMu.Unlock()
	if existing, ok := vfsByKey[digest]; ok {
		return existing, nil
	}

	keyCopy := make([]byte, KeySize)
	copy(keyCopy, derivedKey)

	name := fmt.Sprintf("nanjsync-adiantum-%d", vfsSeq.Add(1))
	vfs.Register(name, adiantum.Wrap(vfs.Find(""), fixedKeyCreator{key: keyCopy}))
	vfsByKey[digest] = name
	return name, nil
}
