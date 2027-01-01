package dbopen

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Backup は srcPath の SQLite DB を VACUUM INTO で単一ファイル dstPath へ
// スナップショット出力する。WAL モードで稼働中の DB に対しても別プロセスから
// 整合性のあるスナップショットを取得できる。
// key が 32 バイトのときは暗号化 VFS（方式 B）で開き、出力先も同じ鍵で暗号化する。
// key が nil または空のときは平文のまま出力する。
func Backup(ctx context.Context, srcPath, dstPath string, key []byte) error {
	if strings.TrimSpace(srcPath) == "" {
		return fmt.Errorf("backup: source DB path is required")
	}
	if strings.TrimSpace(dstPath) == "" {
		return fmt.Errorf("backup: destination path is required")
	}
	if _, err := os.Stat(srcPath); err != nil {
		return fmt.Errorf("backup: source DB not accessible: %w", err)
	}
	srcAbs, err := filepath.Abs(srcPath)
	if err != nil {
		return fmt.Errorf("backup: resolve source path: %w", err)
	}
	dstAbs, err := filepath.Abs(dstPath)
	if err != nil {
		return fmt.Errorf("backup: resolve destination path: %w", err)
	}
	if srcAbs == dstAbs {
		return fmt.Errorf("backup: destination path must differ from source DB path")
	}
	if _, err := os.Stat(dstAbs); err == nil {
		return fmt.Errorf("backup: destination file already exists: %s", dstPath)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("backup: stat destination: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
		return fmt.Errorf("backup: create destination dir: %w", err)
	}

	// 稼働中の WAL DB へ余計な書き込みロックを取らないよう DisableWAL=true で開く。
	srcDB, err := Open(srcAbs, Options{
		Key:        key,
		DisableWAL: true,
	})
	if err != nil {
		return fmt.Errorf("backup: open source DB: %w", err)
	}
	defer srcDB.Close()

	tmpPath := fmt.Sprintf("%s.tmp.%d.%d", dstAbs, os.Getpid(), time.Now().UnixNano())
	cleanupTmp := func() {
		_ = removeSQLiteFiles(tmpPath)
	}

	dstURI := FileURI(tmpPath)
	if len(key) == KeySize {
		vfsName, err := RegisterKeyVFS(key)
		if err != nil {
			return fmt.Errorf("backup: register destination VFS: %w", err)
		}
		dstURI += "?vfs=" + vfsName + "&textkey=init"
	}

	if _, err := srcDB.ExecContext(ctx, `VACUUM INTO ?`, dstURI); err != nil {
		cleanupTmp()
		return fmt.Errorf("backup: vacuum into: %w", err)
	}

	// 出力したスナップショットの暗号化状態と整合性（quick_check）を検証する。
	if len(key) == KeySize {
		isPlain, err := IsPlainSQLiteFile(tmpPath)
		if err != nil {
			cleanupTmp()
			return fmt.Errorf("backup: inspect snapshot header: %w", err)
		}
		if isPlain {
			cleanupTmp()
			return fmt.Errorf("backup: snapshot unexpectedly written as plaintext")
		}
	}
	verifyDB, err := Open(tmpPath, Options{
		Key:        key,
		DisableWAL: true,
		ReadOnly:   true,
	})
	if err != nil {
		cleanupTmp()
		return fmt.Errorf("backup: open snapshot for verification: %w", err)
	}
	var qc string
	qcErr := verifyDB.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&qc)
	_ = verifyDB.Close()
	if qcErr != nil || qc != "ok" {
		cleanupTmp()
		return fmt.Errorf("backup: snapshot quick_check failed (result=%q, err=%v)", qc, qcErr)
	}

	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, dstAbs); err != nil {
		cleanupTmp()
		return fmt.Errorf("backup: finalize snapshot: %w", err)
	}
	return nil
}
