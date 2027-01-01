package dbopen

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func testMasterKey(seed byte) []byte {
	k := make([]byte, KeySize)
	for i := range k {
		k[i] = seed + byte(i)
	}
	return k
}

func TestDeriveKeyDomainSeparation(t *testing.T) {
	master := testMasterKey(1)
	kMain, err := DeriveKey(master, InfoMainDB)
	if err != nil {
		t.Fatalf("DeriveKey main: %v", err)
	}
	kDat, err := DeriveKey(master, InfoDatCacheDB)
	if err != nil {
		t.Fatalf("DeriveKey dat: %v", err)
	}
	kThumb, err := DeriveKey(master, InfoThumbCacheDB)
	if err != nil {
		t.Fatalf("DeriveKey thumb: %v", err)
	}
	kJarA, err := DeriveKey(master, JarInfo("ALICE"))
	if err != nil {
		t.Fatalf("DeriveKey jar alice: %v", err)
	}
	kJarB, err := DeriveKey(master, JarInfo("BOB"))
	if err != nil {
		t.Fatalf("DeriveKey jar bob: %v", err)
	}
	kRead1, err := DeriveKey(master, ReadDBInfo("2026-12-29"))
	if err != nil {
		t.Fatalf("DeriveKey read day1: %v", err)
	}
	kRead2, err := DeriveKey(master, ReadDBInfo("2026-12-30"))
	if err != nil {
		t.Fatalf("DeriveKey read day2: %v", err)
	}
	kPost1, err := DeriveKey(master, PostDBInfo("2026-12-29"))
	if err != nil {
		t.Fatalf("DeriveKey post day1: %v", err)
	}
	kPost2, err := DeriveKey(master, PostDBInfo("2026-12-30"))
	if err != nil {
		t.Fatalf("DeriveKey post day2: %v", err)
	}

	keys := [][]byte{kMain, kDat, kThumb, kJarA, kJarB, kRead1, kRead2, kPost1, kPost2}
	for i := range keys {
		if len(keys[i]) != KeySize {
			t.Fatalf("derived key[%d] len = %d, want %d", i, len(keys[i]), KeySize)
		}
		for j := i + 1; j < len(keys); j++ {
			if bytes.Equal(keys[i], keys[j]) {
				t.Fatalf("derived keys[%d] and [%d] collided", i, j)
			}
		}
	}

	// 決定的であること（同じ入力から同じ鍵）。
	kMain2, err := DeriveKey(master, InfoMainDB)
	if err != nil || !bytes.Equal(kMain, kMain2) {
		t.Fatalf("DeriveKey not deterministic: err=%v", err)
	}

	if _, err := DeriveKey([]byte("short"), InfoMainDB); err == nil {
		t.Fatal("expected error for short master key")
	}
	if _, err := DeriveKey(master, ""); err == nil {
		t.Fatal("expected error for empty info")
	}
}

func TestRegisterKeyVFSDeduplicatesByKey(t *testing.T) {
	master := testMasterKey(21)
	k1, err := DeriveKey(master, ReadDBInfo("2026-12-28"))
	if err != nil {
		t.Fatalf("DeriveKey k1: %v", err)
	}
	k2, err := DeriveKey(master, ReadDBInfo("2026-12-29"))
	if err != nil {
		t.Fatalf("DeriveKey k2: %v", err)
	}
	k1Copy := append([]byte(nil), k1...)

	name1, err := RegisterKeyVFS(k1)
	if err != nil {
		t.Fatalf("RegisterKeyVFS k1: %v", err)
	}
	name1Again, err := RegisterKeyVFS(k1Copy)
	if err != nil {
		t.Fatalf("RegisterKeyVFS k1Copy: %v", err)
	}
	name2, err := RegisterKeyVFS(k2)
	if err != nil {
		t.Fatalf("RegisterKeyVFS k2: %v", err)
	}
	if name1 != name1Again {
		t.Fatalf("expected same VFS name for identical derived key: got %q and %q", name1, name1Again)
	}
	if name1 == name2 {
		t.Fatalf("expected distinct VFS names for different derived keys: both %q", name1)
	}
}

func TestOpenEncryptedStateMatrix(t *testing.T) {
	master := testMasterKey(10)
	key1, err := DeriveKey(master, InfoMainDB)
	if err != nil {
		t.Fatalf("DeriveKey: %v", err)
	}
	key2, err := DeriveKey(testMasterKey(99), InfoMainDB)
	if err != nil {
		t.Fatalf("DeriveKey wrong: %v", err)
	}

	t.Run("new encrypted DB writes ciphertext and reopens with same key", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "enc.db")
		db, err := Open(path, Options{Key: key1})
		if err != nil {
			t.Fatalf("Open new encrypted: %v", err)
		}
		secret := "TOP_SECRET_THREAD_TITLE_XYZ"
		if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, val TEXT)`); err != nil {
			db.Close()
			t.Fatalf("create table: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO t (val) VALUES (?)`, secret); err != nil {
			db.Close()
			t.Fatalf("seed encrypted db: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		// ファイル先頭が平文 SQLite マジックでなく、平文も含まれないこと。
		isPlain, err := IsPlainSQLiteFile(path)
		if err != nil || isPlain {
			t.Fatalf("IsPlainSQLiteFile = (%v, %v), want (false, nil)", isPlain, err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("encrypted DB file contains plaintext secret")
		}

		// 同じ鍵で再オープンして読み戻せること。
		db2, err := Open(path, Options{Key: key1})
		if err != nil {
			t.Fatalf("Reopen with same key: %v", err)
		}
		defer db2.Close()
		var got string
		if err := db2.QueryRow(`SELECT val FROM t WHERE id = 1`).Scan(&got); err != nil {
			t.Fatalf("query reopened db: %v", err)
		}
		if got != secret {
			t.Fatalf("got %q, want %q", got, secret)
		}
	})

	t.Run("encrypted DB without key fails and does not overwrite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "enc_nokey.db")
		db, err := Open(path, Options{Key: key1})
		if err != nil {
			t.Fatalf("Open encrypted: %v", err)
		}
		_, _ = db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY)`)
		_ = db.Close()

		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile before: %v", err)
		}
		_, err = Open(path, Options{})
		if !errors.Is(err, ErrEncryptedDBWithoutKey) {
			t.Fatalf("Open without key err = %v, want ErrEncryptedDBWithoutKey", err)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile after: %v", err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("encrypted DB file was modified when opened without key")
		}
	})

	t.Run("encrypted DB with wrong key fails immediately", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "enc_wrong.db")
		db, err := Open(path, Options{Key: key1})
		if err != nil {
			t.Fatalf("Open encrypted: %v", err)
		}
		_, _ = db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY)`)
		_ = db.Close()

		_, err = Open(path, Options{Key: key2})
		if !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("Open with wrong key err = %v, want ErrInvalidKey", err)
		}
	})

	t.Run("plain main DB with key refuses without migration", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "plain_main.db")
		db, err := Open(path, Options{})
		if err != nil {
			t.Fatalf("Open plain: %v", err)
		}
		_, _ = db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY); INSERT INTO t VALUES (1);`)
		_ = db.Close()

		before, _ := os.ReadFile(path)
		_, err = Open(path, Options{Key: key1})
		if !errors.Is(err, ErrPlainDBWithKey) {
			t.Fatalf("Open plain main DB with key err = %v, want ErrPlainDBWithKey", err)
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(before, after) {
			t.Fatalf("plain main DB was modified")
		}
	})

	t.Run("plain cache DB with key is deleted and recreated encrypted", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "plain_cache.db")
		db, err := Open(path, Options{CacheMode: true})
		if err != nil {
			t.Fatalf("Open plain cache: %v", err)
		}
		_, _ = db.Exec(`CREATE TABLE c (k TEXT PRIMARY KEY); INSERT INTO c VALUES ('OLD_PLAIN_CACHE_DATA');`)
		_ = db.Close()

		isPlainBefore, _ := IsPlainSQLiteFile(path)
		if !isPlainBefore {
			t.Fatalf("expected plain cache DB before key activation")
		}

		encDB, err := Open(path, Options{Key: key1, CacheMode: true})
		if err != nil {
			t.Fatalf("Open cache DB with key: %v", err)
		}
		if _, err := encDB.Exec(`CREATE TABLE c (k TEXT PRIMARY KEY); INSERT INTO c VALUES ('NEW_ENCRYPTED_CACHE');`); err != nil {
			encDB.Close()
			t.Fatalf("write new encrypted cache: %v", err)
		}
		_ = encDB.Close()

		isPlainAfter, _ := IsPlainSQLiteFile(path)
		if isPlainAfter {
			t.Fatalf("cache DB is still plaintext after recreation")
		}
		raw, _ := os.ReadFile(path)
		if bytes.Contains(raw, []byte("OLD_PLAIN_CACHE_DATA")) || bytes.Contains(raw, []byte("NEW_ENCRYPTED_CACHE")) {
			t.Fatalf("encrypted cache DB contains plaintext")
		}
	})
}
