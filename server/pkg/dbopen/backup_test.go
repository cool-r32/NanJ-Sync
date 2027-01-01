package dbopen

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupPlainAndEncryptedOnline(t *testing.T) {
	ctx := context.Background()

	t.Run("plaintext WAL DB online backup", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "monasync.db")
		dst := filepath.Join(dir, "out", "snapshot.db")

		liveDB, err := Open(src, Options{})
		if err != nil {
			t.Fatalf("Open live plain: %v", err)
		}
		defer liveDB.Close()

		if _, err := liveDB.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, val TEXT)`); err != nil {
			t.Fatalf("create table: %v", err)
		}
		if _, err := liveDB.Exec(`INSERT INTO items (val) VALUES ('live_plain_row_1')`); err != nil {
			t.Fatalf("insert 1: %v", err)
		}
		if _, err := liveDB.Exec(`INSERT INTO items (val) VALUES ('live_plain_row_2')`); err != nil {
			t.Fatalf("insert 2: %v", err)
		}

		// liveDB を開いたまま（WAL 稼働中）バックアップを取得する。
		if err := Backup(ctx, src, dst, nil); err != nil {
			t.Fatalf("Backup plain: %v", err)
		}

		snapDB, err := Open(dst, Options{DisableWAL: true, ReadOnly: true})
		if err != nil {
			t.Fatalf("Open snapshot: %v", err)
		}
		defer snapDB.Close()
		var cnt int
		if err := snapDB.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&cnt); err != nil || cnt != 2 {
			t.Fatalf("snapshot count = (%d, %v), want (2, nil)", cnt, err)
		}
	})

	t.Run("encrypted WAL DB online backup", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "monasync.db")
		dst := filepath.Join(dir, "out", "snapshot_enc.db")

		key, err := DeriveKey(testMasterKey(42), InfoMainDB)
		if err != nil {
			t.Fatalf("DeriveKey: %v", err)
		}
		wrongKey, _ := DeriveKey(testMasterKey(88), InfoMainDB)

		liveDB, err := Open(src, Options{Key: key})
		if err != nil {
			t.Fatalf("Open live enc: %v", err)
		}
		defer liveDB.Close()

		secret := "BACKUP_SECRET_THREAD_99999"
		if _, err := liveDB.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, val TEXT)`); err != nil {
			t.Fatalf("create table: %v", err)
		}
		if _, err := liveDB.Exec(`INSERT INTO items (val) VALUES (?)`, secret); err != nil {
			t.Fatalf("insert: %v", err)
		}

		// 稼働中の暗号化 WAL DB をバックアップする。
		if err := Backup(ctx, src, dst, key); err != nil {
			t.Fatalf("Backup encrypted: %v", err)
		}

		// スナップショットは暗号化されており平文を含まないこと。
		isPlain, err := IsPlainSQLiteFile(dst)
		if err != nil || isPlain {
			t.Fatalf("snapshot IsPlainSQLiteFile = (%v, %v), want (false, nil)", isPlain, err)
		}
		raw, err := os.ReadFile(dst)
		if err != nil {
			t.Fatalf("ReadFile snapshot: %v", err)
		}
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("encrypted snapshot contains plaintext secret")
		}

		// 同じ鍵で開けて内容が一致すること。
		snapDB, err := Open(dst, Options{Key: key, DisableWAL: true, ReadOnly: true})
		if err != nil {
			t.Fatalf("Open encrypted snapshot: %v", err)
		}
		defer snapDB.Close()
		var got string
		if err := snapDB.QueryRow(`SELECT val FROM items WHERE id = 1`).Scan(&got); err != nil || got != secret {
			t.Fatalf("snapshot val = (%q, %v), want (%q, nil)", got, err, secret)
		}

		// 鍵未設定・誤鍵ではバックアップが失敗し、出力先ファイルが残らないこと。
		dstFail1 := filepath.Join(dir, "fail_nokey.db")
		if err := Backup(ctx, src, dstFail1, nil); !errors.Is(err, ErrEncryptedDBWithoutKey) {
			t.Fatalf("Backup without key err = %v, want ErrEncryptedDBWithoutKey", err)
		}
		if _, err := os.Stat(dstFail1); !os.IsNotExist(err) {
			t.Fatalf("failed backup left file behind: %s", dstFail1)
		}

		dstFail2 := filepath.Join(dir, "fail_wrongkey.db")
		if err := Backup(ctx, src, dstFail2, wrongKey); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("Backup with wrong key err = %v, want ErrInvalidKey", err)
		}
		if _, err := os.Stat(dstFail2); !os.IsNotExist(err) {
			t.Fatalf("failed backup left file behind: %s", dstFail2)
		}
	})

	t.Run("error cases: existing dst, same path, missing src", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src.db")
		db, err := Open(src, Options{})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		_, _ = db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY)`)
		_ = db.Close()

		if err := Backup(ctx, src, src, nil); err == nil {
			t.Fatal("expected error when src == dst")
		}
		existing := filepath.Join(dir, "exists.db")
		_ = os.WriteFile(existing, []byte("already here"), 0o600)
		if err := Backup(ctx, src, existing, nil); err == nil {
			t.Fatal("expected error when dst already exists")
		}
		if err := Backup(ctx, filepath.Join(dir, "missing.db"), filepath.Join(dir, "out.db"), nil); err == nil {
			t.Fatal("expected error when src does not exist")
		}
	})
}
