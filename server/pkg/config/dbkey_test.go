package config

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDBKeyConfig(t *testing.T) {
	wantKey := make([]byte, 32)
	for i := range wantKey {
		wantKey[i] = byte(i + 1)
	}
	hexKey := hex.EncodeToString(wantKey)
	b64Key := base64.StdEncoding.EncodeToString(wantKey)
	rawB64Key := base64.RawStdEncoding.EncodeToString(wantKey)

	setBaseEnv := func(t *testing.T) {
		t.Helper()
		t.Setenv("MONASYNC_USER", "super")
		t.Setenv("MONASYNC_PASSWORD", "pass")
		t.Setenv("MONASYNC_DB_KEY", "")
		t.Setenv("MONASYNC_DB_KEY_FILE", "")
	}

	t.Run("unset keeps plaintext mode", func(t *testing.T) {
		setBaseEnv(t)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.DBEncryptionEnabled() || cfg.DBMasterKey != nil {
			t.Fatalf("expected encryption disabled when unset, got len=%d", len(cfg.DBMasterKey))
		}
	})

	t.Run("hex key from env", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("MONASYNC_DB_KEY", "  "+hexKey+"\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !cfg.DBEncryptionEnabled() || !bytes.Equal(cfg.DBMasterKey, wantKey) {
			t.Fatalf("unexpected key: enabled=%v match=%v", cfg.DBEncryptionEnabled(), bytes.Equal(cfg.DBMasterKey, wantKey))
		}
	})

	t.Run("base64 key from env", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			val  string
		}{
			{"std", b64Key},
			{"raw", rawB64Key},
		} {
			t.Run(tc.name, func(t *testing.T) {
				setBaseEnv(t)
				t.Setenv("MONASYNC_DB_KEY", tc.val)
				cfg, err := Load()
				if err != nil {
					t.Fatalf("Load: %v", err)
				}
				if !bytes.Equal(cfg.DBMasterKey, wantKey) {
					t.Fatalf("decoded key mismatch")
				}
			})
		}
	})

	t.Run("key from file trims trailing newline", func(t *testing.T) {
		setBaseEnv(t)
		keyPath := filepath.Join(t.TempDir(), "db.key")
		if err := os.WriteFile(keyPath, []byte(hexKey+"\r\n"), 0o600); err != nil {
			t.Fatalf("write key file: %v", err)
		}
		t.Setenv("MONASYNC_DB_KEY_FILE", keyPath)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !bytes.Equal(cfg.DBMasterKey, wantKey) {
			t.Fatalf("key from file mismatch")
		}
	})

	t.Run("both env and file returns error", func(t *testing.T) {
		setBaseEnv(t)
		keyPath := filepath.Join(t.TempDir(), "db.key")
		_ = os.WriteFile(keyPath, []byte(hexKey), 0o600)
		t.Setenv("MONASYNC_DB_KEY", hexKey)
		t.Setenv("MONASYNC_DB_KEY_FILE", keyPath)
		if _, err := Load(); err == nil {
			t.Fatal("expected error when both MONASYNC_DB_KEY and MONASYNC_DB_KEY_FILE are set")
		}
	})

	t.Run("invalid key error does not leak key material", func(t *testing.T) {
		setBaseEnv(t)
		badSecret := "super-secret-too-short-value"
		t.Setenv("MONASYNC_DB_KEY", badSecret)
		_, err := Load()
		if err == nil {
			t.Fatal("expected error for invalid key")
		}
		if strings.Contains(err.Error(), badSecret) {
			t.Fatalf("error leaked key material: %v", err)
		}
	})

	t.Run("missing key file returns error", func(t *testing.T) {
		setBaseEnv(t)
		t.Setenv("MONASYNC_DB_KEY_FILE", filepath.Join(t.TempDir(), "missing.key"))
		if _, err := Load(); err == nil {
			t.Fatal("expected error for missing key file")
		}
	})

	t.Run("empty key file returns error", func(t *testing.T) {
		setBaseEnv(t)
		keyPath := filepath.Join(t.TempDir(), "empty.key")
		_ = os.WriteFile(keyPath, []byte("   \n"), 0o600)
		t.Setenv("MONASYNC_DB_KEY_FILE", keyPath)
		if _, err := Load(); err == nil {
			t.Fatal("expected error for empty key file")
		}
	})

	t.Run("LoadDBConfig works without user and password", func(t *testing.T) {
		t.Setenv("MONASYNC_USER", "")
		t.Setenv("MONASYNC_PASSWORD", "")
		t.Setenv("MONASYNC_DB_PATH", "/tmp/custom.db")
		t.Setenv("MONASYNC_DB_KEY", hexKey)
		t.Setenv("MONASYNC_DB_KEY_FILE", "")
		dbCfg, err := LoadDBConfig()
		if err != nil {
			t.Fatalf("LoadDBConfig: %v", err)
		}
		if dbCfg.DBPath != "/tmp/custom.db" || !bytes.Equal(dbCfg.DBMasterKey, wantKey) {
			t.Fatalf("unexpected DBConfig: path=%q keyMatch=%v", dbCfg.DBPath, bytes.Equal(dbCfg.DBMasterKey, wantKey))
		}
	})
}
