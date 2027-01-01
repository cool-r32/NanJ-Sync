package dat

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/romtenma/monasync/pkg/dbopen"
)

func TestOpenCacheWithKeyResetsPlaintextCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dat_cache.db")
	ctx := context.Background()

	// 1. まず平文キャッシュを作成してデータを入れる。
	plain, err := OpenCache(path)
	if err != nil {
		t.Fatalf("OpenCache plain: %v", err)
	}
	if err := plain.Put(ctx, "https://example.invalid/test/read.cgi/board/1/", []byte("OLD_PLAIN_DAT_BODY"), "", SourceDat); err != nil {
		plain.Close()
		t.Fatalf("plain Put: %v", err)
	}
	_ = plain.Close()

	// 2. 鍵有効化で開くと平文キャッシュは削除されて暗号化形式で作り直されること。
	master := make([]byte, dbopen.KeySize)
	for i := range master {
		master[i] = byte(i + 5)
	}
	key, err := dbopen.DeriveKey(master, dbopen.InfoDatCacheDB)
	if err != nil {
		t.Fatalf("DeriveKey: %v", err)
	}
	enc, err := OpenCacheWithKey(path, key)
	if err != nil {
		t.Fatalf("OpenCacheWithKey: %v", err)
	}
	// 旧データは消えていること。
	if _, found, err := enc.Get(ctx, "https://example.invalid/test/read.cgi/board/1/"); err != nil || found {
		enc.Close()
		t.Fatalf("expected old plaintext cache cleared, got found=%v err=%v", found, err)
	}
	if err := enc.Put(ctx, "https://example.invalid/test/read.cgi/board/2/", []byte("ENCRYPTED_DAT_BODY_SECRET"), "", SourceDat); err != nil {
		enc.Close()
		t.Fatalf("enc Put: %v", err)
	}
	_ = enc.Close()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if bytes.Contains(raw, []byte("OLD_PLAIN_DAT_BODY")) || bytes.Contains(raw, []byte("ENCRYPTED_DAT_BODY_SECRET")) {
		t.Fatal("encrypted dat cache contains plaintext bytes")
	}

	// 同じ鍵で再オープンすると読めること。
	enc2, err := OpenCacheWithKey(path, key)
	if err != nil {
		t.Fatalf("Reopen OpenCacheWithKey: %v", err)
	}
	defer enc2.Close()
	entry, found, err := enc2.Get(ctx, "https://example.invalid/test/read.cgi/board/2/")
	if err != nil || !found || string(entry.Body) != "ENCRYPTED_DAT_BODY_SECRET" {
		t.Fatalf("Reopen Get = (%q, %v, %v), want ENCRYPTED_DAT_BODY_SECRET", string(entry.Body), found, err)
	}
}
