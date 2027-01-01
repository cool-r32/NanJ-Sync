package thumb

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/romtenma/monasync/pkg/dbopen"
)

func TestOpenWithKeyResetsPlaintextThumbCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "thumb_cache.db")
	ctx := context.Background()

	plain, err := Open(path)
	if err != nil {
		t.Fatalf("Open plain: %v", err)
	}
	if err := plain.cachePut(ctx, "alice", "https://example.invalid/old.png", Image{Body: []byte("OLD_PLAIN_THUMB_DATA"), ContentType: "image/png"}, 0); err != nil {
		plain.Close()
		t.Fatalf("plain cachePut: %v", err)
	}
	_ = plain.Close()

	master := make([]byte, dbopen.KeySize)
	for i := range master {
		master[i] = byte(i + 9)
	}
	key, err := dbopen.DeriveKey(master, dbopen.InfoThumbCacheDB)
	if err != nil {
		t.Fatalf("DeriveKey: %v", err)
	}

	enc, err := OpenWithKey(path, key)
	if err != nil {
		t.Fatalf("OpenWithKey: %v", err)
	}
	if _, found, err := enc.cacheGet(ctx, "alice", "https://example.invalid/old.png"); err != nil || found {
		enc.Close()
		t.Fatalf("expected old plaintext thumb cache cleared, got found=%v err=%v", found, err)
	}
	if err := enc.cachePut(ctx, "alice", "https://example.invalid/new.png", Image{Body: []byte("ENCRYPTED_THUMB_PAYLOAD"), ContentType: "image/png"}, 0); err != nil {
		enc.Close()
		t.Fatalf("enc cachePut: %v", err)
	}
	_ = enc.Close()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if bytes.Contains(raw, []byte("OLD_PLAIN_THUMB_DATA")) || bytes.Contains(raw, []byte("ENCRYPTED_THUMB_PAYLOAD")) {
		t.Fatal("encrypted thumb cache contains plaintext bytes")
	}

	enc2, err := OpenWithKey(path, key)
	if err != nil {
		t.Fatalf("Reopen OpenWithKey: %v", err)
	}
	defer enc2.Close()
	img, found, err := enc2.cacheGet(ctx, "alice", "https://example.invalid/new.png")
	if err != nil || !found || string(img.Body) != "ENCRYPTED_THUMB_PAYLOAD" {
		t.Fatalf("Reopen cacheGet = (%q, %v, %v), want ENCRYPTED_THUMB_PAYLOAD", string(img.Body), found, err)
	}
}
