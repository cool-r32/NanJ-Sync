package post

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/romtenma/monasync/pkg/dbopen"
)

func testJarKey(t *testing.T, seed byte, normUser string) []byte {
	t.Helper()
	master := make([]byte, dbopen.KeySize)
	for i := range master {
		master[i] = seed + byte(i)
	}
	key, err := dbopen.DeriveKey(master, dbopen.JarInfo(normUser))
	if err != nil {
		t.Fatalf("DeriveKey: %v", err)
	}
	return key
}

func TestJarEncryptedSaveLoadAndAuth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "post_cookies_alice.json")
	keyAlice := testJarKey(t, 1, "ALICE")
	keyWrong := testJarKey(t, 9, "ALICE")
	u, _ := url.Parse("https://example.5ch.io/test/bbs.cgi")

	jar, err := NewJarWithCrypto(path, keyAlice, "ALICE")
	if err != nil {
		t.Fatalf("NewJarWithCrypto: %v", err)
	}
	jar.SetCookies(u, []*http.Cookie{{Name: "MonaTicket", Value: "SECRET_MONA_TICKET_12345", Path: "/"}})

	raw1, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.HasPrefix(raw1, jarCryptoMagic) {
		t.Fatalf("encrypted jar missing magic header: %x", raw1[:min(len(raw1), 16)])
	}
	if raw1[len(jarCryptoMagic)] != jarCryptoVersion {
		t.Fatalf("version = %d, want %d", raw1[len(jarCryptoMagic)], jarCryptoVersion)
	}
	if bytes.Contains(raw1, []byte("SECRET_MONA_TICKET_12345")) || bytes.Contains(raw1, []byte("MonaTicket")) {
		t.Fatal("encrypted jar contains plaintext cookie data")
	}

	// 再保存すると新しいランダム nonce で暗号文が変わること。
	jar.SetCookies(u, []*http.Cookie{{Name: "MonaTicket", Value: "SECRET_MONA_TICKET_12345", Path: "/"}})
	raw2, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile 2: %v", err)
	}
	if bytes.Equal(raw1, raw2) {
		t.Fatal("expected different ciphertext due to fresh random nonce")
	}

	// 同じ鍵・同じユーザー名で復号できること。
	jar2, err := NewJarWithCrypto(path, keyAlice, "ALICE")
	if err != nil {
		t.Fatalf("reload encrypted jar: %v", err)
	}
	cookies := jar2.Cookies(u)
	if len(cookies) != 1 || cookies[0].Name != "MonaTicket" || cookies[0].Value != "SECRET_MONA_TICKET_12345" {
		t.Fatalf("reloaded cookies = %+v, want MonaTicket=SECRET_MONA_TICKET_12345", cookies)
	}

	// 鍵違いは ErrJarDecryptFailed。
	if _, err := NewJarWithCrypto(path, keyWrong, "ALICE"); !errors.Is(err, ErrJarDecryptFailed) {
		t.Fatalf("wrong key err = %v, want ErrJarDecryptFailed", err)
	}

	// AAD（正規化ユーザー名）違いは ErrJarDecryptFailed。
	if _, err := NewJarWithCrypto(path, keyAlice, "BOB"); !errors.Is(err, ErrJarDecryptFailed) {
		t.Fatalf("wrong AAD username err = %v, want ErrJarDecryptFailed", err)
	}

	// 1 バイト改ざんは ErrJarDecryptFailed。
	tampered := append([]byte(nil), raw2...)
	tampered[len(tampered)-1] ^= 0xff
	tamperedPath := filepath.Join(t.TempDir(), "tampered.json")
	_ = os.WriteFile(tamperedPath, tampered, 0o600)
	if _, err := NewJarWithCrypto(tamperedPath, keyAlice, "ALICE"); !errors.Is(err, ErrJarDecryptFailed) {
		t.Fatalf("tampered jar err = %v, want ErrJarDecryptFailed", err)
	}
}

func TestJarPlaintextAutoUpgradeOnNextSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "post_cookies_alice.json")
	u, _ := url.Parse("https://example.5ch.io/test/bbs.cgi")

	// 1. 鍵未設定で平文 JSON jar を作成する。
	plainJar, err := NewJar(path)
	if err != nil {
		t.Fatalf("NewJar plain: %v", err)
	}
	plainJar.SetCookies(u, []*http.Cookie{{Name: "acorn", Value: "PLAIN_ACORN_001", Path: "/"}})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile plain: %v", err)
	}
	if bytes.HasPrefix(before, jarCryptoMagic) || !bytes.Contains(before, []byte("PLAIN_ACORN_001")) {
		t.Fatalf("expected plaintext JSON jar")
	}

	// 2. 鍵有効で読み込むと平文 cookie を読める（読み込み時点ではまだ平文のまま）。
	key := testJarKey(t, 2, "ALICE")
	encJar, err := NewJarWithCrypto(path, key, "ALICE")
	if err != nil {
		t.Fatalf("NewJarWithCrypto on plain: %v", err)
	}
	got := encJar.Cookies(u)
	if len(got) != 1 || got[0].Value != "PLAIN_ACORN_001" {
		t.Fatalf("loaded cookies = %+v, want PLAIN_ACORN_001", got)
	}
	afterRead, _ := os.ReadFile(path)
	if !bytes.Equal(before, afterRead) {
		t.Fatalf("jar file should not change until next save")
	}

	// 3. 次回保存で暗号化形式へ自動昇格すること。
	encJar.SetCookies(u, []*http.Cookie{{Name: "MonaTicket", Value: "UPGRADED_TICKET_002", Path: "/"}})
	upgraded, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile upgraded: %v", err)
	}
	if !bytes.HasPrefix(upgraded, jarCryptoMagic) {
		t.Fatalf("expected upgraded jar to have encrypted magic")
	}
	if bytes.Contains(upgraded, []byte("PLAIN_ACORN_001")) || bytes.Contains(upgraded, []byte("UPGRADED_TICKET_002")) {
		t.Fatalf("upgraded jar still contains plaintext")
	}

	// 4. 再ロードで既存＋新規の両方が読めること。
	reloaded, err := NewJarWithCrypto(path, key, "ALICE")
	if err != nil {
		t.Fatalf("reload upgraded jar: %v", err)
	}
	got2 := reloaded.Cookies(u)
	if len(got2) != 2 {
		t.Fatalf("reloaded cookie count = %d, want 2 (%+v)", len(got2), got2)
	}
}

func TestJarEncryptedWithoutKeyFailsWithoutOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "post_cookies_alice.json")
	u, _ := url.Parse("https://example.5ch.io/test/bbs.cgi")
	key := testJarKey(t, 3, "ALICE")

	encJar, err := NewJarWithCrypto(path, key, "ALICE")
	if err != nil {
		t.Fatalf("NewJarWithCrypto: %v", err)
	}
	encJar.SetCookies(u, []*http.Cookie{{Name: "acorn", Value: "ENC_ONLY_VALUE", Path: "/"}})
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	if _, err := NewJar(path); !errors.Is(err, ErrEncryptedJarWithoutKey) {
		t.Fatalf("NewJar on encrypted err = %v, want ErrEncryptedJarWithoutKey", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile after: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("encrypted jar file was modified when opened without key")
	}
}
